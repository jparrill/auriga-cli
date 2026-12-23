package profile

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/lifecycle"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/modelassets"
	"github.com/jparrill/auriga-cli/internal/podman"
	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/systemd"
	"github.com/spf13/viper"
)

type launchRequest struct {
	ctx                context.Context
	podman             *podman.Spec
	profile            profilecatalog.Profile
	slot, context      int
	persistent, verify bool
	overrideFlags      []string
	overrideBinary     string
}

type launchProvider interface {
	prepare(launchRequest) (lifecycle.Launch, error)
}

var launchProviders = map[string]launchProvider{
	"llama-server": llamaLaunchProvider{}, "vllm": vllmLaunchProvider{}, "strata": strataLaunchProvider{},
	podman.Backend: podmanLaunchProvider{},
}

type podmanLaunchProvider struct{}

func (podmanLaunchProvider) prepare(r launchRequest) (lifecycle.Launch, error) {
	if r.podman == nil {
		return nil, errors.Join(r.profile.Diagnostics...)
	}
	port := config.SlotPort(r.slot)
	if !r.verify {
		return nil, r.podman.CheckFiles()
	}
	return podman.Prepare(r.ctx, *r.podman, r.profile.Name, port, r.persistent)
}

type llamaLaunchProvider struct{}

func (llamaLaunchProvider) prepare(r launchRequest) (lifecycle.Launch, error) {
	p, err := resolveProfilePreflight(r.profile.Name, r.context, r.slot, "auriga profile sync")
	if err != nil {
		return nil, err
	}
	flags := p.Flags
	if r.overrideFlags != nil {
		flags = r.overrideFlags
	}
	workingDir := os.TempDir()
	if r.persistent {
		workingDir, _ = os.UserHomeDir()
	}
	if _, err := llamaserver.VerifyChatTemplates(flags, workingDir); err != nil {
		return nil, fmt.Errorf("profile %q: %w", r.profile.Name, err)
	}
	adapter := r.profile.LoRA
	if adapter.Path != "" {
		if r.verify {
			err = modelassets.VerifyLoRA(adapter)
		} else {
			_, err = modelassets.LoRAFileSize(adapter)
		}
		if err != nil {
			return nil, fmt.Errorf("%w — run: auriga profile sync --name %s", err, p.Name)
		}
	}
	if r.verify {
		key := "profiles." + p.Name + "."
		repo := r.profile.Repo
		files := []struct{ file, path, source, upstream string }{}
		for _, file := range []string{p.ModelFile, p.MTPDrafterFile, p.DFlashFile} {
			if file == "" {
				continue
			}
			source := repo
			switch file {
			case p.MTPDrafterFile:
				if other := viper.GetString(key + "mtp_drafter_repo"); other != "" {
					source = other
				}
			case p.DFlashFile:
				if other := viper.GetString(key + "dflash_repo"); other != "" {
					source = other
				}
			}
			parts := modelassets.SplitFiles(file)
			if len(parts) == 0 {
				parts = []string{file}
			}
			for _, part := range parts {
				files = append(files, struct{ file, path, source, upstream string }{part, filepath.Join(p.GGUFDir, part), source, part})
			}
		}
		if p.MMProjFile != "" {
			files = append(files, struct{ file, path, source, upstream string }{p.MMProjFile, p.MMProjPath, repo, modelassets.RepoFilename(p.MMProjFile, repo)})
		}
		for _, file := range files {
			if !modelassets.FileExists(file.path) || (file.source != "" && !modelassets.VerifyFile(p.Name, file.file, file.path, file.source, file.upstream)) {
				return nil, fmt.Errorf("asset verification failed for %s — run: auriga profile sync --name %s", file.file, p.Name)
			}
		}
	}
	if err := adapter.CheckFlags(flags); err != nil {
		return nil, err
	}
	flags = profileFlagsWithVision(flags, p.MMProjFile)
	flags = injectDrafterFlags(p.Name, p.GGUFDir, flags)
	args := []string{"-m", p.ModelPath, "--host", "0.0.0.0", "--port", strconv.Itoa(p.Port), "--ctx-size", strconv.Itoa(r.context)}
	if p.MMProjPath != "" {
		args = append(args, "--mmproj", p.MMProjPath)
	}
	if adapter.Path != "" {
		args = append(args, "--lora", llamaserver.LoRAArgument(adapter.Path))
	}
	env := []string{"AMD_VULKAN_ICD=RADV"}
	binary := p.Binary
	if r.overrideBinary != "" {
		binary = config.ExpandHome(r.overrideBinary)
	}
	return prepareDirect(r, binary, p.Port, args, flags, env)
}

type vllmLaunchProvider struct{}

func (vllmLaunchProvider) prepare(r launchRequest) (lifecycle.Launch, error) {
	p, err := resolveVLLMPreflight(r.profile.Name, r.context, r.slot)
	if err != nil {
		return nil, err
	}
	args := []string{"serve", p.ModelDir, "--host", "0.0.0.0", "--port", strconv.Itoa(p.Port), "--max-model-len", strconv.Itoa(r.context)}
	env := []string{"VLLM_IMAGE=" + llamaserver.VLLMImage(), "VLLM_CONTAINER_PREFIX=" + llamaserver.VLLMContainerPrefix()}
	return prepareDirect(r, p.Binary, p.Port, args, p.Flags, env)
}

func prepareDirect(r launchRequest, binary string, port int, args, flags, env []string) (lifecycle.Launch, error) {
	for _, arg := range flags {
		flag, _, _ := strings.Cut(arg, "=")
		if flag == "--port" || flag == "--host" || flag == "--uds" || flag == "-p" {
			return nil, fmt.Errorf("profile %q cannot override slot binding with %s", r.profile.Name, flag)
		}
	}
	bin, err := exec.LookPath(binary)
	if err != nil {
		return nil, fmt.Errorf("executable for profile %q: %w", r.profile.Name, err)
	}
	if !filepath.IsAbs(bin) {
		bin, err = filepath.Abs(bin)
		if err != nil {
			return nil, err
		}
	}
	endpoint, err := inference.ForConfiguredProfile(r.profile.Name, port)
	if err != nil {
		return nil, err
	}
	endpoint.RequiredLoRA = r.profile.LoRA.Path
	return lifecycle.DirectLaunch{
		Profile: r.profile.Name, Binary: bin, Port: port, Args: append(args, flags...), Env: env,
		Endpoint: endpoint, MatchesModel: r.profile.MatchesServed, Timeout: directTimeout(),
		Persistent: r.persistent, UnitEnabled: r.persistent,
	}, nil
}

type strataLaunchProvider struct{}

func (strataLaunchProvider) prepare(r launchRequest) (lifecycle.Launch, error) {
	runtime, err := strata.ResolveOnPort(r.profile.Name, r.context, config.SlotPort(r.slot))
	if err != nil {
		return nil, err
	}
	return strataLaunch{runtime, r.persistent}, nil
}

type strataLaunch struct {
	runtime    strata.Runtime
	persistent bool
}

func (l strataLaunch) Start(ctx context.Context) error {
	endpoint := inference.ForRuntime(l.runtime)
	return strata.Start(ctx, l.runtime, l.persistent, endpoint.Wait)
}

type managedEnvironment struct {
	profiles []profilecatalog.Profile
}

func (managedEnvironment) Inspect(ctx context.Context, port int) ([]instances.Instance, error) {
	inventory := instances.Observe(ctx)
	return inventory.OnPort(port), ctx.Err()
}

func (m managedEnvironment) Recovery(ctx context.Context, p instances.Instance) (lifecycle.Launch, error) {
	if p.Backend == podman.Backend {
		return podman.Recovery(ctx, p.Owner.Launch, p.Owner.Container)
	}
	var configured profilecatalog.Profile
	for _, profile := range m.profiles {
		if profile.Name == p.Profile && profile.Backend == p.Backend {
			configured = profile
			break
		}
	}
	if p.Backend == "strata" {
		runtime, err := strata.Previous(p.Profile, p.Port)
		if err != nil && configured.Name != "" {
			runtime, err = strata.ResolveOnPort(p.Profile, p.Context, p.Port)
		}
		if err != nil {
			return nil, err
		}
		return strataLaunch{runtime, strata.Persistent(p.Port)}, nil
	}
	if configured.Name == "" {
		return nil, fmt.Errorf("profile %q is no longer configured", p.Profile)
	}
	old := lifecycle.DirectLaunch{
		Profile: p.Profile, Port: p.Port, Endpoint: p.Endpoint, Timeout: max(directTimeout(), 120*time.Second),
		MatchesModel: configured.MatchesServed,
	}
	if p.Endpoint.Model != "" {
		old.MatchesModel = func(model string) bool { return model == p.Endpoint.Model }
	}
	if p.Owner.Unit != "" {
		path, err := systemd.UnitPathForPort(p.Port)
		if err != nil {
			return nil, err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(string(content), "Description=Auriga llama-server (profile: "+p.Profile+")\n") {
			return nil, fmt.Errorf("stored unit does not identify profile %q", p.Profile)
		}
		old.UnitContent, old.Persistent = string(content), true
		old.UnitEnabled = unitEnabled(ctx, p.Owner.Unit)
		return old, nil
	}
	args, err := p.Owner.ProcessArgs()
	if err != nil {
		return nil, fmt.Errorf("cannot reconstruct daemon arguments: %w", err)
	}
	if len(args) == 0 || args[0] == "" {
		return nil, fmt.Errorf("daemon %d has no recorded executable", p.PID)
	}
	old.Binary, old.Args = args[0], args[1:]
	if !filepath.IsAbs(old.Binary) {
		old.Binary, err = os.Readlink(fmt.Sprintf("/proc/%d/exe", p.PID))
		if err != nil {
			return nil, err
		}
	}
	if p.Backend == "vllm" {
		old.Env = []string{"VLLM_IMAGE=" + llamaserver.VLLMImage(), "VLLM_CONTAINER_PREFIX=" + llamaserver.VLLMContainerPrefix()}
	}
	return old, nil
}

func unitEnabled(ctx context.Context, unit string) bool {
	return exec.CommandContext(ctx, "systemctl", "--user", "is-enabled", "--quiet", unit).Run() == nil
}

func (managedEnvironment) Stop(ctx context.Context, p instances.Instance) error {
	if p.Owner == nil {
		return fmt.Errorf("instance on port %d is not managed", p.Port)
	}
	if p.Backend == podman.Backend {
		return podman.Stop(ctx, p.Owner.Launch, p.Owner.Container)
	}
	if p.Owner.Unit != "" {
		if err := exec.CommandContext(ctx, "systemctl", "--user", "stop", p.Owner.Unit).Run(); err != nil {
			return err
		}
		if unitEnabled(ctx, p.Owner.Unit) {
			if err := exec.CommandContext(ctx, "systemctl", "--user", "disable", p.Owner.Unit).Run(); err != nil {
				return err
			}
		}
	} else {
		if !p.Owner.VerifyProcess() {
			return fmt.Errorf("process %d has changed", p.PID)
		}
		if err := syscall.Kill(p.PID, syscall.SIGTERM); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		listener, err := net.Listen("tcp", fmt.Sprintf(":%d", p.Port))
		if err == nil {
			if closeErr := listener.Close(); closeErr != nil {
				return closeErr
			}
			if !p.Owner.VerifyProcess() {
				llamaserver.RemoveActiveProfile(p.Port)
				if err := os.Remove(pidFileForPort(p.Port)); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("port %d did not release its previous process: %w", p.Port, ctx.Err())
		case <-ticker.C:
		}
	}
}

func directTimeout() time.Duration {
	if timeout := viper.GetInt("llama_server.health_timeout"); timeout > 0 {
		return time.Duration(timeout) * time.Second
	}
	return 120 * time.Second
}
