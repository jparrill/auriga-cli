package profile

import (
	"context"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/systemd"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type SwitchOpts struct {
	Persistent  bool
	CtxSize     int
	Slot        int
	AutoConfirm bool
	Quiet       bool
	Force       bool
}

func newProfileSwitchCmd() *cobra.Command {
	var (
		persistent bool
		ctxSize    int
		slot       int
		force      bool
	)

	cmd := &cobra.Command{
		Use:   "switch <profile-name>",
		Short: "Switch to a different inference profile",
		Long: `Stop the running server and start it with a new profile.
Files are verified before switching. Use --persistent to create a systemd
user service that survives reboots.
Use --force to replace an Auriga-managed backend occupying the selected slot,
including when switching between Strata, llama-server, and vLLM.
Unmanaged listeners are never killed by --force.

Context size resolves: --ctx-size flag > profile ctx_size > llama_server.ctx_size > 131072.

Examples:
  auriga profile switch qwen3.6-vision --slot 1
  auriga profile switch gemma4-26b --slot 2 --persistent --force
  auriga profile switch qwen3-coder --slot 1 --ctx-size 65536 --persistent`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateSlot(slot); err != nil {
				return err
			}
			if !cmd.Flags().Changed("ctx-size") && !strata.IsProfile(args[0]) {
				ctxSize = profileCtxSize(args[0])
			}
			return RunProfileSwitch(args[0], SwitchOpts{
				Persistent:  persistent,
				CtxSize:     ctxSize,
				Slot:        slot,
				AutoConfirm: config.Yes,
				Force:       force,
			})
		},
	}

	cmd.Flags().BoolVar(&persistent, "persistent", false, "Create systemd user service for reboot persistence")
	cmd.Flags().IntVar(&ctxSize, "ctx-size", 0, "Context window size (default from config)")
	cmd.Flags().IntVar(&slot, "slot", 0, "Slot to run on (1 or 2, required)")
	cmd.Flags().BoolVar(&force, "force", false, "Stop the Auriga-managed backend occupying the selected slot")

	return cmd
}

func RunProfileSwitch(name string, opts SwitchOpts) error {
	if err := validateSlot(opts.Slot); err != nil {
		return err
	}
	if strata.IsProfile(name) {
		return runStrata(name, opts.CtxSize, opts.Slot, true, opts.Persistent, false, opts.AutoConfirm, opts.Force)
	}
	if port := llamaserver.SlotPort(opts.Slot); !opts.Force && strata.Active(port) {
		return fmt.Errorf("slot %d is occupied by Strata; use --force or stop it explicitly with auriga profile stop %s before changing backends", opts.Slot, strata.ActiveProfile(port))
	}
	profileKey := fmt.Sprintf("profiles.%s", name)

	if profileBackend(name) == "vllm" {
		return runVLLMSwitch(name, profileKey, opts)
	}

	preflight, err := resolveProfilePreflight(name, opts.CtxSize, opts.Slot, "auriga profile sync")
	if err != nil {
		return err
	}
	modelFile := preflight.ModelFile
	mmprojFile := preflight.MMProjFile
	dflashFile := preflight.DFlashFile
	mtpDrafterFile := preflight.MTPDrafterFile
	modelPath := preflight.ModelPath
	mmprojPath := preflight.MMProjPath
	ggufDir := preflight.GGUFDir

	if !opts.Quiet {
		repo := viper.GetString(profileKey + ".repo")
		if repo != "" {
			if !verifyFile(name, modelFile, modelPath, repo, modelFile) {
				return fmt.Errorf("model verification failed — run: auriga profile sync --name %s", name)
			}
			if mmprojFile != "" {
				originalName := repoFilename(mmprojFile, repo)
				if !verifyFile(name, mmprojFile, mmprojPath, repo, originalName) {
					return fmt.Errorf("mmproj verification failed — run: auriga profile sync --name %s", name)
				}
			}
			if dflashFile != "" {
				dflashPath := filepath.Join(ggufDir, dflashFile)
				dflashRepo := viper.GetString(profileKey + ".dflash_repo")
				if dflashRepo == "" {
					dflashRepo = repo
				}
				if !verifyFile(name, dflashFile, dflashPath, dflashRepo, dflashFile) {
					return fmt.Errorf("dflash drafter verification failed — run: auriga profile sync --name %s", name)
				}
			}
			if mtpDrafterFile != "" {
				mtpPath := filepath.Join(ggufDir, mtpDrafterFile)
				mtpRepo := viper.GetString(profileKey + ".mtp_drafter_repo")
				if mtpRepo == "" {
					mtpRepo = repo
				}
				if !verifyFile(name, mtpDrafterFile, mtpPath, mtpRepo, mtpDrafterFile) {
					return fmt.Errorf("mtp_drafter verification failed — run: auriga profile sync --name %s", name)
				}
			}
		}
	}
	if err := validateProfileBinary(preflight); err != nil {
		return err
	}

	port := preflight.Port
	bin := preflight.Binary

	configuredType := viper.GetString(profileKey + ".type")
	if !opts.Quiet {
		warnTypeMismatch(name, configuredType, modelFile)
	}

	if !opts.Quiet {
		mode := "daemon"
		if opts.Persistent {
			mode = "persistent (systemd)"
		}
		pType := profileType(name)
		params := []ui.OrderedParam{
			{Key: "Profile", Value: name},
			{Key: "Model", Value: modelFile},
			{Key: "Type", Value: pType},
			{Key: "Mode", Value: mode},
		}
		if viper.GetString(fmt.Sprintf("profiles.%s.bin", name)) != "" {
			params = append(params, ui.OrderedParam{Key: "Binary", Value: bin})
		}
		if mmprojFile != "" {
			params = append(params, ui.OrderedParam{Key: "Vision", Value: mmprojFile})
		}
		if dflashFile != "" {
			params = append(params, ui.OrderedParam{Key: "DFlash", Value: dflashFile})
		}
		if mtpDrafterFile != "" {
			params = append(params, ui.OrderedParam{Key: "MTP Drafter", Value: mtpDrafterFile})
		}
		params = append(params, ui.OrderedParam{Key: "Port", Value: fmt.Sprintf("%d", port)})
		params = append(params, ui.OrderedParam{Key: "Context", Value: fmt.Sprintf("%d", opts.CtxSize)})
		if profileFlags := viper.GetStringSlice(profileKey + ".flags"); len(profileFlags) > 0 {
			params = append(params, ui.OrderedParam{Key: "Flags", Value: formatFlagPairs(profileFlags)})
		}

		confirmed, err := ui.ConfirmOperationOrdered("Switch llama-server profile", params, "", opts.AutoConfirm)
		if err != nil || !confirmed {
			return err
		}
	}

	if opts.Force {
		if err := stopForcedSlot(port, ""); err != nil {
			return err
		}
	} else {
		stopRunningServer(port, opts.Quiet)
	}

	extraFlags := profileFlagsWithVision(preflight.Flags, mmprojFile)
	extraFlags = injectDrafterFlags(name, ggufDir, extraFlags)

	if opts.Persistent {
		return switchPersistent(name, bin, modelPath, mmprojPath, extraFlags, opts.CtxSize, port, opts.Quiet)
	}
	return switchDaemon(name, bin, modelPath, mmprojPath, extraFlags, opts.CtxSize, port, opts.Quiet)
}

func switchDaemon(name, bin, modelPath, mmprojPath string, extraFlags []string, ctxSize, port int, quiet bool) error {
	ctx := context.Background()
	proc, err := llamaserver.StartWithCtx(ctx, "llama-server", bin, modelPath, mmprojPath, extraFlags, ctxSize, port)
	if err != nil {
		return err
	}

	os.WriteFile(pidFileForPort(port), fmt.Appendf(nil, "%d", proc.Pid), 0644)
	llamaserver.WriteActiveProfile(port, name)
	proc.Release()

	if !quiet {
		ui.Ok(fmt.Sprintf("Switched to %s (PID %d) on port %d", name, proc.Pid, port))
		ui.Info("Stop with: auriga profile stop")
	}
	return nil
}

func switchPersistent(name, bin, modelPath, mmprojPath string, extraFlags []string, ctxSize, port int, quiet bool) error {
	execStart := buildExecStart(bin, modelPath, mmprojPath, extraFlags, ctxSize, port)

	cfg := systemd.ServiceConfig{
		ProfileName: name,
		ExecStart:   execStart,
		Environment: []string{"AMD_VULKAN_ICD=RADV"},
	}

	content := systemd.GenerateUnit(cfg)
	unitName := systemd.UnitNameForPort(port)

	if err := systemd.Install(port, content); err != nil {
		return fmt.Errorf("failed to install service: %w", err)
	}

	if err := systemd.Enable(port); err != nil {
		return fmt.Errorf("failed to enable service: %w", err)
	}

	if err := systemd.Start(port); err != nil {
		return fmt.Errorf("failed to start service: %w", err)
	}
	llamaserver.WriteActiveProfile(port, name)

	if err := systemd.EnableLinger(); err != nil {
		if !quiet {
			ui.Warn(fmt.Sprintf("Could not enable linger: %v", err))
			ui.Info("Service may not survive logout — run: loginctl enable-linger")
		}
	}

	healthTimeout := time.Duration(viper.GetInt("llama_server.health_timeout")) * time.Second
	if healthTimeout <= 0 {
		healthTimeout = 90 * time.Second
	}
	if err := llamaserver.WaitForHealthOnPort(port, healthTimeout); err != nil {
		return fmt.Errorf("service started but health check failed: %w", err)
	}

	if !quiet {
		path, _ := systemd.UnitPathForPort(port)
		ui.Ok(fmt.Sprintf("Switched to %s (systemd persistent) on port %d", name, port))
		ui.Info(fmt.Sprintf("Service: %s", path))
		ui.Info(fmt.Sprintf("Stop with: systemctl --user stop %s", unitName))
		ui.Info(fmt.Sprintf("Logs with: journalctl --user -u %s -f", unitName))
	}
	return nil
}

func buildExecStart(bin, modelPath, mmprojPath string, extraFlags []string, ctxSize, port int) string {
	args := []string{
		bin,
		"-m", modelPath,
		"--host", "0.0.0.0",
		"--port", fmt.Sprintf("%d", port),
		"--ctx-size", fmt.Sprintf("%d", ctxSize),
	}

	if mmprojPath != "" {
		args = append(args, "--mmproj", mmprojPath)
	}
	args = append(args, extraFlags...)

	return strings.Join(args, " ")
}

func stopRunningServer(port int, quiet bool) {
	if systemd.IsActiveOnPort(port) {
		if !quiet {
			ui.Info(fmt.Sprintf("Stopping systemd-managed llama-server on port %d...", port))
		}
		systemd.Stop(port)
		llamaserver.RemoveActiveProfile(port)
		time.Sleep(2 * time.Second)
		return
	}

	pf := pidFileForPort(port)
	if pid := readPIDForPort(port); pid > 0 {
		if processExists(pid) {
			if !quiet {
				ui.Info(fmt.Sprintf("Stopping llama-server (PID %d) on port %d...", pid, port))
			}
			proc, err := os.FindProcess(pid)
			if err == nil {
				proc.Signal(syscall.SIGTERM)
				time.Sleep(2 * time.Second)
				proc.Kill()
			}
		}
		os.Remove(pf)
		llamaserver.RemoveActiveProfile(port)
		return
	}

	ctx := context.Background()
	exec.RunCapture(ctx, "pkill", []string{"-f", fmt.Sprintf("llama-server.*--port %d", port)}, exec.RunOpts{})
	exec.RunCapture(ctx, "podman", []string{"stop", fmt.Sprintf("%s-%d", llamaserver.VLLMContainerPrefix(), port)}, exec.RunOpts{})
	time.Sleep(1 * time.Second)
}

func runVLLMSwitch(name, profileKey string, opts SwitchOpts) error {
	vp, err := resolveVLLMPreflight(name, opts.CtxSize, opts.Slot)
	if err != nil {
		return err
	}
	if opts.Force {
		binary, err := osexec.LookPath(vp.Binary)
		if err != nil {
			return fmt.Errorf("vLLM binary not found or not executable: %s: %w", vp.Binary, err)
		}
		vp.Binary = binary
	}

	mode := "daemon"
	if opts.Persistent {
		mode = "persistent (systemd)"
	}

	if !opts.Quiet {
		params := []ui.OrderedParam{
			{Key: "Profile", Value: name},
			{Key: "Backend", Value: "vllm"},
			{Key: "Model", Value: filepath.Base(vp.ModelDir)},
			{Key: "Type", Value: profileType(name)},
			{Key: "Mode", Value: mode},
			{Key: "Port", Value: fmt.Sprintf("%d", vp.Port)},
			{Key: "Context", Value: fmt.Sprintf("%d", opts.CtxSize)},
		}
		if len(vp.Flags) > 0 {
			params = append(params, ui.OrderedParam{Key: "Flags", Value: formatFlagPairs(vp.Flags)})
		}
		confirmed, err := ui.ConfirmOperationOrdered("Switch vLLM profile", params, "", opts.AutoConfirm)
		if err != nil || !confirmed {
			return err
		}
	}

	if opts.Force {
		if err := stopForcedSlot(vp.Port, ""); err != nil {
			return err
		}
	} else {
		stopRunningServer(vp.Port, opts.Quiet)
	}

	if opts.Persistent {
		return switchVLLMPersistent(name, vp, opts)
	}

	ctx := context.Background()
	proc, err := llamaserver.StartWithCtx(ctx, "vllm", vp.Binary, vp.ModelDir, "", vp.Flags, opts.CtxSize, vp.Port)
	if err != nil {
		return err
	}

	os.WriteFile(pidFileForPort(vp.Port), fmt.Appendf(nil, "%d", proc.Pid), 0644)
	llamaserver.WriteActiveProfile(vp.Port, name)
	proc.Release()

	if !opts.Quiet {
		ui.Ok(fmt.Sprintf("Switched to %s (PID %d) on port %d", name, proc.Pid, vp.Port))
		ui.Info("Stop with: auriga profile stop")
	}
	return nil
}

func switchVLLMPersistent(name string, vp vllmPreflight, opts SwitchOpts) error {
	execStart := buildVLLMExecStart(vp.Binary, vp.ModelDir, vp.Flags, opts.CtxSize, vp.Port)

	cfg := systemd.ServiceConfig{
		ProfileName: name,
		ExecStart:   execStart,
		Environment: []string{
			"VLLM_IMAGE=" + llamaserver.VLLMImage(),
			"VLLM_CONTAINER_PREFIX=" + llamaserver.VLLMContainerPrefix(),
		},
	}

	content := systemd.GenerateUnit(cfg)
	unitName := systemd.UnitNameForPort(vp.Port)

	if err := systemd.Install(vp.Port, content); err != nil {
		return fmt.Errorf("failed to install service: %w", err)
	}
	if err := systemd.Enable(vp.Port); err != nil {
		return fmt.Errorf("failed to enable service: %w", err)
	}
	if err := systemd.Start(vp.Port); err != nil {
		return fmt.Errorf("failed to start service: %w", err)
	}
	llamaserver.WriteActiveProfile(vp.Port, name)

	if err := systemd.EnableLinger(); err != nil {
		if !opts.Quiet {
			ui.Warn(fmt.Sprintf("Could not enable linger: %v", err))
			ui.Info("Service may not survive logout — run: loginctl enable-linger")
		}
	}

	healthTimeout := time.Duration(viper.GetInt("llama_server.health_timeout")) * time.Second
	if healthTimeout <= 0 {
		healthTimeout = 120 * time.Second
	}
	if err := llamaserver.WaitForHealthOnPort(vp.Port, healthTimeout); err != nil {
		return fmt.Errorf("service started but health check failed: %w", err)
	}

	if !opts.Quiet {
		path, _ := systemd.UnitPathForPort(vp.Port)
		ui.Ok(fmt.Sprintf("Switched to %s (systemd persistent) on port %d", name, vp.Port))
		ui.Info(fmt.Sprintf("Service: %s", path))
		ui.Info(fmt.Sprintf("Stop with: systemctl --user stop %s", unitName))
		ui.Info(fmt.Sprintf("Logs with: journalctl --user -u %s -f", unitName))
	}
	return nil
}

func buildVLLMExecStart(bin, modelDir string, extraFlags []string, ctxSize, port int) string {
	args := []string{
		bin,
		"serve", modelDir,
		"--host", "0.0.0.0",
		"--port", fmt.Sprintf("%d", port),
		"--max-model-len", fmt.Sprintf("%d", ctxSize),
	}
	args = append(args, extraFlags...)
	return strings.Join(args, " ")
}

func formatFlagPairs(flags []string) string {
	const maxWidth = 70
	var lines []string
	var line strings.Builder
	for i := 0; i < len(flags); i++ {
		token := flags[i]
		if i+1 < len(flags) && !strings.HasPrefix(flags[i+1], "-") {
			token = flags[i] + " " + flags[i+1]
			i++
		}
		if line.Len() > 0 && line.Len()+1+len(token) > maxWidth {
			lines = append(lines, line.String())
			line.Reset()
		}
		if line.Len() > 0 {
			line.WriteString(" ")
		}
		line.WriteString(token)
	}
	if line.Len() > 0 {
		lines = append(lines, line.String())
	}
	return strings.Join(lines, "\n         ")
}
