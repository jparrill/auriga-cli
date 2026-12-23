package instances

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/systemd"
)

type process struct {
	pid       int
	args      []string
	exactArgs bool
}

func command(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return strings.TrimSpace(string(out)), err
}

func processes(ctx context.Context, name string, args ...string) []process {
	output, err := command(ctx, name, args...)
	if err != nil {
		return nil
	}
	return processRows(output)
}

func processRows(output string) []process {
	var result []process
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 {
			pid := positiveInt(fields[0])
			if pid > 0 {
				argv := fields[1:]
				// Process reports flatten argument boundaries. Linux procfs preserves them,
				// including paths with spaces and values that resemble flags.
				data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
				exact := err == nil && len(data) > 0
				if exact {
					argv = strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
				}
				result = append(result, process{pid: pid, args: argv, exactArgs: exact})
			}
		}
	}
	return result
}

func processStartTime(pid int) string {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	text := string(data)
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		return ""
	}
	fields := strings.Fields(text[end+1:])
	if len(fields) <= 19 {
		return ""
	}
	return fields[19]
}

func (o Owner) VerifyProcess() bool {
	return o.PID > 0 && o.StartTime != "" && processStartTime(o.PID) == o.StartTime
}

func (o Owner) ProcessArgs() ([]string, error) {
	if !o.VerifyProcess() {
		return nil, fmt.Errorf("process %d could not be verified", o.PID)
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", o.PID))
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(data), "\x00"), "\x00"), nil
}

func unitFields(ctx context.Context, unit string) map[string]string {
	out, err := command(ctx, "systemctl", "--user", "show", unit,
		"--property=MainPID,Description,ActiveState,ControlGroup")
	if err != nil {
		return nil
	}
	fields := make(map[string]string)
	for line := range strings.SplitSeq(out, "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			fields[name] = value
		}
	}
	return fields
}

func profileInUnit(description, prefix string) string {
	if name, ok := strings.CutPrefix(description, prefix); ok && strings.HasSuffix(name, ")") {
		return strings.TrimSuffix(name, ")")
	}
	return ""
}

func (s snapshot) identifyDirect(ctx context.Context, p *Instance, modelPath string) {
	served := ""
	p.Endpoint = observeEndpoint(ctx, p)
	served = p.Endpoint.Model
	unit := systemd.UnitNameForPort(p.Port)
	fields := unitFields(ctx, unit)
	name := ""
	managed := "process"
	if p.PID > 0 && fields["ActiveState"] == "active" && positiveInt(fields["MainPID"]) == p.PID {
		name = profileInUnit(fields["Description"], "Auriga llama-server (profile: ")
		managed = "systemd"
	} else if p.PID > 0 && recordedDaemon(ctx, p.Port, p.PID) {
		name = llamaserver.ReadActiveProfile(p.Port)
		managed = "pid-file"
	}
	p.Profile, p.Type = s.profileForLaunch(*p, name, modelPath, served)
	if p.Profile == "" && name != "" && managed == "pid-file" {
		p.Profile, p.Type = s.profileForLaunch(*p, "", modelPath, served)
		name = ""
	}
	p.Management = "process"
	if p.Profile != "" && name != "" && (managed == "systemd" || (served != "" && processStartTime(p.PID) != "")) {
		p.Management = managed
		p.Owner = &Owner{PID: p.PID, StartTime: processStartTime(p.PID)}
		if managed == "systemd" {
			p.Owner.Unit = unit
		}
	}
}

func recordedDaemon(ctx context.Context, port, pid int) bool {
	path := fmt.Sprintf("/tmp/auriga-llama-server-%d.pid", port)
	record, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = record.Close() }()
	info, err := record.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32 {
		return false
	}
	var recordedPID int
	if _, err := fmt.Fscan(record, &recordedPID); err != nil || recordedPID != pid {
		return false
	}
	boot, err := os.ReadFile("/proc/stat")
	if err != nil {
		return false
	}
	var bootTime int64
	for line := range strings.SplitSeq(string(boot), "\n") {
		if value, ok := strings.CutPrefix(line, "btime "); ok {
			bootTime, _ = strconv.ParseInt(value, 10, 64)
			break
		}
	}
	rate, _ := command(ctx, "getconf", "CLK_TCK")
	ticksPerSecond, _ := strconv.ParseInt(rate, 10, 64)
	startTicks, _ := strconv.ParseInt(processStartTime(pid), 10, 64)
	if bootTime <= 0 || ticksPerSecond <= 0 || startTicks <= 0 {
		return false
	}
	start := time.Unix(bootTime, (startTicks/ticksPerSecond)*int64(time.Second)+(startTicks%ticksPerSecond)*int64(time.Second)/ticksPerSecond)
	return !info.ModTime().Before(start)
}

func observeEndpoint(ctx context.Context, p *Instance) inference.Endpoint {
	p.Health = "unknown"
	if p.Port < 1 || p.Port > 65535 {
		return inference.Endpoint{}
	}
	e, err := inference.ForProfile("", p.Port)
	if err != nil {
		p.Health = "unreachable"
		return inference.Endpoint{}
	}
	e.Backend = p.Backend
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := e.Ready(ctx); err != nil {
		p.Health = "unreachable"
		return e
	}
	model, err := e.RunningModel(ctx)
	if err != nil {
		p.Health = "unverified"
		return e
	}
	e.Model, p.Health = model, "healthy"
	return e
}

type llamaObserver struct{}

func (p process) environment() []byte {
	if p.exactArgs {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", p.pid))
		if err == nil {
			return data
		}
	}
	return nil
}

func (p process) llamaKV(environment []byte) string {
	defaultType := "unknown"
	// llama-server defaults both sides to f16 (llama.cpp common_params).
	// A custom executable or an unreadable environment may have other defaults.
	if environment != nil && strings.HasPrefix(filepath.Base(p.args[0]), "llama-server") {
		defaultType = "f16"
	}
	return llamaKVTypes(p.args, string(environment), defaultType)
}

func llamaKVTypes(args []string, environment, defaultType string) string {
	k, v := defaultType, defaultType
	for entry := range strings.SplitSeq(environment, "\x00") {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || value == "" {
			continue
		}
		switch key {
		case "LLAMA_ARG_CACHE_TYPE_K":
			k = value
		case "LLAMA_ARG_CACHE_TYPE_V":
			v = value
		}
	}
	if value := Flag(args, "-ctk", "--cache-type-k"); value != "" {
		k = value
	}
	if value := Flag(args, "-ctv", "--cache-type-v"); value != "" {
		v = value
	}
	if k == "unknown" && v == "unknown" {
		return "unknown"
	}
	return k + "/" + v
}

func llamaProcesses(ctx context.Context) ([]process, error) {
	knownBins := llamaserver.AllBinPaths()
	patterns := []string{"llama-server"}
	// With a custom executable the process name need not contain llama-server.
	for _, binary := range knownBins {
		base := filepath.Base(binary)
		if binary != "" && !strings.Contains(base, "llama-server") {
			if runtime.GOOS == "linux" && len(base) > 15 {
				base = base[:15]
			}
			patterns = append(patterns, regexp.QuoteMeta(base))
		}
	}
	var candidates []process
	for _, pattern := range patterns {
		option := "-a"
		if runtime.GOOS == "darwin" {
			option = "-fl"
		}
		out, err := command(ctx, "pgrep", option, "--", pattern)
		if err != nil {
			exit, ok := err.(*exec.ExitError)
			if ok && exit.ExitCode() == 1 {
				continue
			}
			return nil, fmt.Errorf("cannot inspect llama-server processes: %w", err)
		}
		rows := processRows(out)
		if len(rows) != len(strings.Split(out, "\n")) {
			return nil, fmt.Errorf("cannot inspect arguments of llama-server processes")
		}
		candidates = append(candidates, rows...)
	}
	return candidates, nil
}

// ActiveGGUFs discovers live assets without relying on servers answering HTTP.
func ActiveGGUFs(ctx context.Context) ([]string, error) {
	byPID, err := ActiveGGUFsByPID(ctx)
	if err != nil {
		return nil, err
	}
	var assets []string
	for _, paths := range byPID {
		assets = append(assets, paths...)
	}
	return assets, nil
}

// ActiveGGUFsByPID ties live paths to their consumers even before readiness.
func ActiveGGUFsByPID(ctx context.Context) (map[int][]string, error) {
	candidates, err := llamaProcesses(ctx)
	if err != nil {
		return nil, err
	}
	assets := make(map[int][]string)
	for _, proc := range candidates {
		if _, seen := assets[proc.pid]; seen {
			continue
		}
		if runtime.GOOS != "linux" || !proc.exactArgs {
			return nil, fmt.Errorf("cannot inspect exact arguments of llama-server process %d", proc.pid)
		}
		environment := proc.environment()
		if environment == nil {
			return nil, fmt.Errorf("cannot inspect environment of llama-server process %d", proc.pid)
		}
		model := llamaArg(proc.args, string(environment), "LLAMA_ARG_MODEL", "-m", "--model")
		if model == "" {
			return nil, fmt.Errorf("cannot determine model path of llama-server process %d", proc.pid)
		}
		paths, err := llamaserver.LoRAPaths(proc.args)
		if err != nil {
			return nil, fmt.Errorf("process %d: %w", proc.pid, err)
		}
		paths = append(paths, model,
			llamaArg(proc.args, string(environment), "LLAMA_ARG_MMPROJ", "-mm", "--mmproj"),
			llamaArg(proc.args, string(environment), "LLAMA_ARG_SPEC_DRAFT_MODEL", "-md", "--model-draft", "--spec-draft-model"))
		for _, asset := range paths {
			if asset == "" {
				continue
			}
			if !filepath.IsAbs(asset) {
				cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", proc.pid))
				if err != nil {
					return nil, fmt.Errorf("cannot resolve relative asset for process %d: %w", proc.pid, err)
				}
				asset = filepath.Join(cwd, asset)
			}
			assets[proc.pid] = append(assets[proc.pid], asset)
		}
	}
	return assets, nil
}

func (llamaObserver) observe(ctx context.Context, s snapshot) []Instance {
	var result []Instance
	knownBins := llamaserver.AllBinPaths()
	candidates, _ := llamaProcesses(ctx)
	seen := map[int]bool{}
	for _, proc := range candidates {
		if seen[proc.pid] {
			continue
		}
		bin, model := proc.args[0], Flag(proc.args, "-m", "--model")
		recognized := strings.HasPrefix(filepath.Base(bin), "llama-server")
		for _, known := range knownBins {
			recognized = recognized || (known != "" && filepath.Base(bin) == filepath.Base(known))
		}
		if !recognized || model == "" {
			continue
		}
		seen[proc.pid] = true
		environment := proc.environment()
		p := Instance{
			Backend: "llama-server", PID: proc.pid, Port: positiveInt(Flag(proc.args, "--port")),
			Model: filepath.Base(model), Binary: filepath.Base(bin),
			Context: positiveInt(Flag(proc.args, "--ctx-size")), KV: proc.llamaKV(environment),
		}
		readLlamaAdapterFlags(proc, string(environment), &p)
		s.identifyDirect(ctx, &p, model)
		if s.adapters && p.Health == "healthy" {
			probe, cancel := context.WithTimeout(ctx, probeTimeout)
			p.Adapters.LoadedLoRAs, _ = p.Endpoint.LoadedLoRAs(probe)
			cancel()
		}
		result = append(result, p)
	}
	return result
}

func readLlamaAdapterFlags(proc process, environment string, p *Instance) {
	value := func(env string, flags ...string) string {
		return llamaArg(proc.args, environment, env, flags...)
	}
	projector := value("LLAMA_ARG_MMPROJ", "-mm", "--mmproj")
	draft := value("LLAMA_ARG_SPEC_DRAFT_MODEL", "-md", "--model-draft", "--spec-draft-model")
	draftRepo := value("LLAMA_ARG_SPEC_DRAFT_HF_REPO", "--spec-draft-hf", "-hfd")
	vision := projector != "" || value("LLAMA_ARG_MMPROJ_URL", "--mmproj-url", "-mmu") != ""
	p.Vision = &vision
	p.Spec = llamaserver.SpecLabel(value("LLAMA_ARG_SPEC_TYPE", "--spec-type"))
	if p.Spec == "" && (draft != "" || draftRepo != "") {
		p.Spec = "draft"
	}
	if !proc.exactArgs {
		return
	}
	p.Adapters.Projector = projector
	p.Adapters.DraftFile = draft
	p.Adapters.DraftRepo = draftRepo
	p.Adapters.DraftTokens = positiveInt(value("LLAMA_ARG_SPEC_DRAFT_N_MAX", "--spec-draft-n-max", "--draft-max", "--draft", "--draft-n"))
	p.Adapters.BuiltInDraft = p.Spec == "mtp" && environment != "" && draft == "" && draftRepo == ""
	p.Adapters.LaunchLoRAs, _ = llamaserver.LoRAPaths(proc.args)
}

func llamaArg(args []string, environment, key string, flags ...string) string {
	if override := Flag(args, flags...); override != "" {
		return override
	}
	for entry := range strings.SplitSeq(environment, "\x00") {
		if setting, ok := strings.CutPrefix(entry, key+"="); ok {
			return setting
		}
	}
	return ""
}

func portSuffix(name, prefix string) int {
	if suffix, ok := strings.CutPrefix(name, prefix+"-"); ok {
		return positiveInt(suffix)
	}
	return 0
}

type vllmObserver struct{}

func (vllmObserver) observe(ctx context.Context, s snapshot) []Instance {
	var result []Instance
	prefix := llamaserver.VLLMContainerPrefix()
	names, _ := command(ctx, "podman", "ps", "--filter", "name="+prefix, "--format", "{{.Names}}")
	for name := range strings.FieldsSeq(names) {
		port := portSuffix(name, prefix)
		if port == 0 {
			continue
		}
		rawPID, _ := command(ctx, "podman", "inspect", "--format", "{{.State.Pid}}", name)
		p := Instance{Backend: "vllm", Port: port, PID: positiveInt(rawPID), Binary: "container", Management: "container"}
		p.Endpoint = observeEndpoint(ctx, &p)
		p.Profile, p.Type = s.profileForLaunch(p, "", "", p.Endpoint.Model)
		p.Model = p.Endpoint.Model
		unit := systemd.UnitNameForPort(port)
		fields := unitFields(ctx, unit)
		cgroup, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", p.PID))
		group := fields["ControlGroup"]
		nameInUnit := profileInUnit(fields["Description"], "Auriga llama-server (profile: ")
		if p.Profile != "" && p.Profile == nameInUnit && fields["ActiveState"] == "active" &&
			p.PID > 0 && group != "" && strings.Contains(string(cgroup), ":"+group+"/") {
			p.Owner = &Owner{Unit: unit, Container: name, PID: p.PID, StartTime: processStartTime(p.PID)}
			p.Management = "systemd"
		}
		result = append(result, p)
	}
	for _, proc := range processes(ctx, "ps", "-eo", "pid,args") {
		var model string
		for index := 0; index+2 < len(proc.args) && index < 2; index++ {
			bin := filepath.Base(proc.args[index])
			if bin == "vllm" && proc.args[index+1] == "serve" {
				model = proc.args[index+2]
				break
			}
		}
		if model == "" {
			continue
		}
		port := positiveInt(Flag(proc.args, "--port"))
		if port == 0 {
			continue
		}
		p := Instance{Backend: "vllm", PID: proc.pid, Port: port, Model: filepath.Base(model), Binary: "vllm (native)",
			Context: positiveInt(Flag(proc.args, "--max-model-len")), KV: Flag(proc.args, "--kv-cache-dtype")}
		s.identifyDirect(ctx, &p, model)
		if p.Owner == nil && len(result) > 0 {
			duplicate := false
			for _, existing := range result {
				if existing.Port == port && existing.PID == p.PID {
					duplicate = true
					break
				}
			}
			if duplicate {
				continue
			}
		}
		result = append(result, p)
	}
	return result
}
