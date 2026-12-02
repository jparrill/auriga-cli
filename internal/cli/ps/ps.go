package ps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type processInfo struct {
	Component string
	Status    string
	PID       string
	Port      string
	Model     string
	Extra     string
	Profile   string
	ModelType string
	Managed   string
	Health    string
	SpecType  string
	Binary    string
}

func NewPsCmd() *cobra.Command {
	var watch int

	cmd := &cobra.Command{
		Use:   "ps",
		Short: "Show running auriga components",
		Long: `Show status of Ollama, llama-server, and system resources.

Examples:
  auriga ps              # One-shot status
  auriga ps --watch 5    # Refresh every 5 seconds`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if watch > 0 {
				return runWatch(watch)
			}
			printStatus()
			return nil
		},
	}

	cmd.Flags().IntVar(&watch, "watch", 0, "Refresh interval in seconds (0 = one-shot)")

	return cmd
}

func runWatch(interval int) error {
	for {
		fmt.Print("\033[2J\033[H") // Clear screen
		printStatus()
		fmt.Printf("\n  %s", ui.MutedStyle.Render(fmt.Sprintf("Refreshing every %ds — Ctrl+C to stop", interval)))
		time.Sleep(time.Duration(interval) * time.Second)
	}
}

func printStatus() {
	procs := gatherStatus()

	tbl := ui.NewTable("auriga ps", "COMPONENT", "STATUS", "PID", "PORT", "BINARY", "MODEL", "DETAILS")
	for _, p := range procs {
		status := ui.ErrorStyle.Render("stopped")
		if p.Status == "active" {
			status = ui.SuccessStyle.Render("active")
		}
		bin := p.Binary
		if bin == "" {
			bin = "-"
		}
		tbl.AddRow(p.Component, status, p.PID, p.Port, bin, p.Model, p.Extra)
	}
	tbl.Print()

	printLlamaServerDetail(procs)
	printDiskUsage()
	printGPUMemory()
}

func printLlamaServerDetail(procs []processInfo) {
	var servers []processInfo
	for _, p := range procs {
		if (p.Component == "llama-server" || p.Component == "vllm" || p.Component == "strata") && p.Status == "active" {
			servers = append(servers, p)
		}
	}
	if len(servers) == 0 {
		return
	}

	tbl := ui.NewTable("Inference instances", "PROFILE", "SLOT", "TYPE", "PORT", "BACKEND", "SPEC", "HEALTH", "MANAGED", "DETAILS")
	for _, s := range servers {
		health := ui.ErrorStyle.Render(s.Health)
		if s.Health == "healthy" {
			health = ui.SuccessStyle.Render(s.Health)
		}
		spec := "-"
		if s.SpecType != "" {
			spec = ui.SuccessStyle.Render(s.SpecType)
		}
		slot := portToSlot(s.Port)
		tbl.AddRow(s.Profile, slot, s.ModelType, s.Port, s.Component, spec, health, s.Managed, s.Extra)
	}
	tbl.Print()
}

func gatherStatus() []processInfo {
	var procs []processInfo
	procs = append(procs, checkOllama())
	procs = append(procs, checkLlamaServers()...)
	procs = append(procs, checkVLLM()...)
	procs = append(procs, checkStrata()...)
	return procs
}

func checkStrata() []processInfo {
	var procs []processInfo
	seen := map[int]bool{}
	for name := range viper.GetStringMap("profiles") {
		if !strata.IsProfile(name) {
			continue
		}
		port := strata.ProfilePort(name)
		if seen[port] {
			continue
		}
		e, err := inference.ForPort(port)
		if err != nil || e.Backend != "strata" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		model, err := e.RunningModel(ctx)
		cancel()
		if err != nil {
			continue
		}
		seen[port] = true
		matched := "-"
		if strata.Active(port) {
			matched = strata.ActiveProfile(port)
		}
		for candidate := range viper.GetStringMap("profiles") {
			if matched != "-" {
				break
			}
			if !strata.IsProfile(candidate) || strata.ProfilePort(candidate) != port {
				continue
			}
			if ce, err := inference.ForProfile(candidate, port); err == nil && ce.Model == model {
				matched = candidate
				break
			}
		}
		p := processInfo{Component: "strata", Status: "active", Port: fmt.Sprint(port),
			PID: "-", Model: model, Profile: matched, ModelType: "moe", Managed: "external",
			Health: "unloaded", Binary: "strata", SpecType: "-", Extra: "-"}
		if strata.Active(port) {
			p.Managed = "systemd"
			out, _ := exec.RunCapture(context.Background(), "systemctl", []string{"--user", "show", strata.Unit(port), "-p", "MainPID", "--value"}, exec.RunOpts{})
			p.PID = strings.TrimSpace(out)
		}
		e.Model = model
		ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		if e.Ready(ctx) == nil {
			p.Health = "healthy"
		}
		cancel()
		r, runtimeErr := strata.Previous(matched, port)
		if p.Managed != "systemd" {
			r, runtimeErr = strata.Resolve(matched, 0)
		}
		if runtimeErr == nil {
			p.SpecType = r.Spec()
			rawArgs, _ := r.Config["args"].([]any)
			args := make([]string, len(rawArgs))
			for i, arg := range rawArgs {
				args[i], _ = arg.(string)
			}
			line := strings.Join(args, " ")
			p.Extra = inferenceDetails(strconv.Itoa(r.Context), extractFlag(line, "--kv"),
				strconv.FormatBool(r.Vision()), p.SpecType, extractFlag(line, "--mtp"))
		}
		procs = append(procs, p)
	}
	return procs
}

// checkVLLM reports vLLM instances from both the podman adapter and native
// processes, de-duplicating by port.
func checkVLLM() []processInfo {
	procs := checkVLLMContainers()
	seen := map[string]bool{}
	for _, p := range procs {
		seen[p.Port] = true
	}
	for _, p := range checkVLLMNative() {
		if !seen[p.Port] {
			procs = append(procs, p)
		}
	}
	return procs
}

// checkVLLMNative finds `vllm serve <model_dir> --port N` processes started
// from the venv (bin: ~/infra/bin/vllm) instead of a container.
func checkVLLMNative() []processInfo {
	ctx := context.Background()
	out, err := exec.RunCapture(ctx, "ps", []string{"-eo", "pid,args"}, exec.RunOpts{})
	if err != nil {
		return nil
	}

	var procs []processInfo
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "vllm serve ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		port := extractFlag(line, "--port")
		if port == "" {
			continue
		}

		modelArg := modelArgAfterServe(line)
		profile, modelType := resolveVLLMProfile(modelArg)

		p := processInfo{
			Component: "vllm",
			Status:    "active",
			PID:       fields[0],
			Port:      port,
			Model:     filepath.Base(modelArg),
			Profile:   profile,
			ModelType: modelType,
			Managed:   detectManagement(port),
			Health:    checkHealth(port),
			Binary:    "vllm (native)",
			Extra:     "-",
		}
		// Prefer the context actually running over the profile's configured one.
		ctxLen := extractFlag(line, "--max-model-len")
		if ctxLen == "" && profile != "-" {
			if cs := viper.GetInt(fmt.Sprintf("profiles.%s.ctx_size", profile)); cs > 0 {
				ctxLen = strconv.Itoa(cs)
			}
		}
		p.Extra = inferenceDetails(ctxLen, extractFlag(line, "--kv-cache-dtype"), "", "", "")
		procs = append(procs, p)
	}
	return procs
}

func modelArgAfterServe(line string) string {
	fields := strings.Fields(line)
	for i, f := range fields {
		if f == "serve" && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	return ""
}

// resolveVLLMProfile matches a running vLLM model directory against the
// model_dir of the configured vLLM profiles.
func resolveVLLMProfile(modelArg string) (profile, modelType string) {
	if modelArg == "" {
		return "-", "-"
	}
	want := filepath.Base(modelArg)
	profiles := viper.GetStringMap("profiles")
	for name := range profiles {
		md := config.ExpandHome(viper.GetString(fmt.Sprintf("profiles.%s.model_dir", name)))
		if md == "" {
			continue
		}
		if filepath.Base(md) == want {
			t := viper.GetString(fmt.Sprintf("profiles.%s.type", name))
			if t == "" {
				t = "-"
			}
			return name, t
		}
	}
	return "-", "-"
}

func checkOllama() processInfo {
	p := processInfo{Component: "ollama", Status: "stopped", PID: "-", Port: "-", Model: "-", Extra: "-"}

	ctx := context.Background()
	out, err := exec.RunCapture(ctx, "systemctl", []string{"is-active", "ollama"}, exec.RunOpts{})
	if err == nil && strings.TrimSpace(out) == "active" {
		p.Status = "active"
		p.Port = "11434"

		// Get PID
		pidOut, _ := exec.RunCapture(ctx, "pgrep", []string{"-f", "ollama serve"}, exec.RunOpts{})
		p.PID = strings.TrimSpace(strings.Split(pidOut, "\n")[0])

		// Get loaded model
		p.Model = getOllamaRunningModel()
	}

	return p
}

func getOllamaRunningModel() string {
	host := viper.GetString("ollama.host")
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(host + "/api/ps")
	if err != nil {
		return "-"
	}
	defer resp.Body.Close()

	var data struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil || len(data.Models) == 0 {
		return "(idle)"
	}

	var names []string
	for _, m := range data.Models {
		names = append(names, m.Name)
	}
	return strings.Join(names, ", ")
}

func checkLlamaServers() []processInfo {
	knownBins := llamaserver.AllBinPaths()

	ctx := context.Background()
	out, err := exec.RunCapture(ctx, "pgrep", []string{"-a", "llama-server"}, exec.RunOpts{})
	if err != nil || strings.TrimSpace(out) == "" {
		return []processInfo{{Component: "llama-server", Status: "stopped", PID: "-", Port: "-", Model: "-", Extra: "-"}}
	}

	var procs []processInfo
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		procBin := filepath.Base(fields[1])

		var matchedBin string
		for _, bin := range knownBins {
			if filepath.Base(bin) == procBin {
				matchedBin = bin
				break
			}
		}
		if matchedBin == "" {
			continue
		}

		p := processInfo{
			Component: "llama-server",
			Status:    "active",
			PID:       "-",
			Port:      "-",
			Model:     "-",
			Profile:   "-",
			ModelType: "-",
			Managed:   "process",
			Health:    "unknown",
			Extra:     "-",
			Binary:    filepath.Base(matchedBin),
		}
		parts := strings.SplitN(line, " ", 2)
		p.PID = parts[0]

		if len(parts) > 1 {
			args := parts[1]
			p.Model = extractFlag(args, "-m")
			if p.Model != "" {
				p.Model = filepath.Base(p.Model)
			}

			port := extractFlag(args, "--port")
			if port != "" {
				p.Port = port
			}

			p.Profile, p.ModelType = resolveProfile(p.Model)
			if port != "" {
				var portNum int
				fmt.Sscanf(port, "%d", &portNum)
				if active := llamaserver.ReadActiveProfile(portNum); active != "" {
					p.Profile = active
					if t := viper.GetString(fmt.Sprintf("profiles.%s.type", active)); t != "" {
						p.ModelType = t
					}
				}
			}

			p.Managed = detectManagement(p.Port)

			mmproj := extractFlag(args, "--mmproj")
			ctxSize := extractFlag(args, "--ctx-size")
			cacheK := extractFlag(args, "--cache-type-k")
			specType := extractFlag(args, "--spec-type")
			drafter := extractFlag(args, "--model-draft")
			if label := llamaserver.SpecLabel(specType); label != "" {
				p.SpecType = label
			} else if drafter != "" {
				p.SpecType = "draft"
			}
			p.Extra = inferenceDetails(ctxSize, cacheK, strconv.FormatBool(mmproj != ""), p.SpecType, drafter)

			if port != "" {
				p.Health = checkHealth(port)
			}
		}
		procs = append(procs, p)
	}

	if len(procs) == 0 {
		return []processInfo{{Component: "llama-server", Status: "stopped", PID: "-", Port: "-", Model: "-", Extra: "-"}}
	}
	return procs
}

func checkVLLMContainers() []processInfo {
	prefix := llamaserver.VLLMContainerPrefix()
	ctx := context.Background()
	out, err := exec.RunCapture(ctx, "podman", []string{"ps", "--filter", "name=" + prefix, "--format", "{{.Names}}"}, exec.RunOpts{})
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}

	var procs []processInfo
	for _, name := range strings.Split(strings.TrimSpace(out), "\n") {
		port := strings.TrimPrefix(name, prefix+"-")
		var portNum int
		fmt.Sscanf(port, "%d", &portNum)

		profile := "-"
		modelType := "-"
		model := "-"
		if active := llamaserver.ReadActiveProfile(portNum); active != "" {
			profile = active
			if t := viper.GetString(fmt.Sprintf("profiles.%s.type", active)); t != "" {
				modelType = t
			}
			if md := viper.GetString(fmt.Sprintf("profiles.%s.model_dir", active)); md != "" {
				model = filepath.Base(md)
			}
		}

		pid := "-"
		pidOut, pidErr := exec.RunCapture(ctx, "podman", []string{"inspect", "--format", "{{.State.Pid}}", name}, exec.RunOpts{})
		if pidErr == nil && strings.TrimSpace(pidOut) != "0" {
			pid = strings.TrimSpace(pidOut)
		}

		p := processInfo{
			Component: "vllm",
			Status:    "active",
			PID:       pid,
			Port:      port,
			Model:     model,
			Profile:   profile,
			ModelType: modelType,
			Managed:   detectManagement(port),
			Health:    checkHealth(port),
			Binary:    "container",
			Extra:     "-",
		}

		ctxSize := ""
		if profile != "-" {
			if cs := viper.GetInt(fmt.Sprintf("profiles.%s.ctx_size", profile)); cs > 0 {
				ctxSize = strconv.Itoa(cs)
			}
		}
		p.Extra = inferenceDetails(ctxSize, "", "", "", "")

		procs = append(procs, p)
	}
	return procs
}

func resolveProfile(modelFilename string) (profile, modelType string) {
	if modelFilename == "" || modelFilename == "-" {
		return "-", "-"
	}
	profiles := viper.GetStringMap("profiles")
	for name := range profiles {
		m := viper.GetString(fmt.Sprintf("profiles.%s.model", name))
		if filepath.Base(m) == modelFilename {
			t := viper.GetString(fmt.Sprintf("profiles.%s.type", name))
			if t == "" {
				t = detectType(modelFilename)
			}
			return name, t
		}
	}
	return "-", detectType(modelFilename)
}

func detectType(modelName string) string {
	return llamaserver.ModelTypeFromName(modelName)
}

func detectManagement(port string) string {
	if port == "" || port == "-" {
		return "process"
	}
	unitName := fmt.Sprintf("auriga-llama-server-%s.service", port)
	ctx := context.Background()
	out, err := exec.RunCapture(ctx, "systemctl", []string{"--user", "is-active", unitName}, exec.RunOpts{})
	if err == nil && strings.TrimSpace(out) == "active" {
		return "systemd"
	}

	pidFile := fmt.Sprintf("/tmp/auriga-llama-server-%s.pid", port)
	if _, err := os.Stat(pidFile); err == nil {
		return "pid-file"
	}
	return "process"
}

func checkHealth(port string) string {
	host := viper.GetString("llama_server.host")
	parts := strings.Split(host, ":")
	var url string
	if len(parts) >= 3 {
		parts[len(parts)-1] = port
		url = strings.Join(parts, ":") + "/health"
	} else {
		url = fmt.Sprintf("http://localhost:%s/health", port)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return "unreachable"
	}
	resp.Body.Close()
	if resp.StatusCode == 200 {
		return "healthy"
	}
	return fmt.Sprintf("http-%d", resp.StatusCode)
}

// Keep both status tables consistent, without treating unknown settings as disabled.
func inferenceDetails(ctxSize, kv, vision, spec, drafter string) string {
	if drafter != "" {
		drafter = filepath.Base(drafter)
	}
	values := []string{ctxSize, kv, vision, spec, drafter}
	keys := []string{"ctx", "kv", "vision", "spec", "draft"}
	for i, value := range values {
		if value == "" {
			value = "-"
		}
		values[i] = keys[i] + ":" + value
	}
	return strings.Join(values, " ")
}

func extractFlag(args, flag string) string {
	fields := strings.Fields(args)
	for i, f := range fields {
		if f == flag && i+1 < len(fields) {
			return fields[i+1]
		}
		if value, ok := strings.CutPrefix(f, flag+"="); ok {
			return value
		}
	}
	return ""
}

func printDiskUsage() {
	ggufDir := config.ExpandHome(viper.GetString("llama_server.gguf_dir"))
	mmprojDir := config.ExpandHome(viper.GetString("llama_server.mmproj_dir"))
	resultsDir := config.ExpandHome(viper.GetString("benchmark.results_dir"))
	ollamaDir := resolveOllamaModelsDir()

	ggufSize := dirSize(ggufDir)
	mmprojSize := dirSize(mmprojDir)
	resultsSize := dirSize(resultsDir)
	ollamaSize := dirSize(ollamaDir)
	total := ggufSize + mmprojSize + resultsSize + ollamaSize

	tbl := ui.NewTable("Disk Usage", "COMPONENT", "PATH", "SIZE")
	tbl.AddRow("Ollama models", shortenPath(ollamaDir), formatGB(ollamaSize))
	tbl.AddRow("GGUF models", shortenPath(ggufDir), formatGB(ggufSize))
	tbl.AddRow("MM Projectors", shortenPath(mmprojDir), formatGB(mmprojSize))
	tbl.AddRow("Bench results", shortenPath(resultsDir), formatGB(resultsSize))
	seenPacks := map[string]bool{}
	for name := range viper.GetStringMap("profiles") {
		if !strata.IsProfile(name) {
			continue
		}
		dir := config.ExpandHome(viper.GetString("profiles." + name + ".model_dir"))
		if seenPacks[dir] {
			continue
		}
		seenPacks[dir] = true
		size := dirSize(dir)
		total += size
		tbl.AddRow("Strata pack", shortenPath(dir), formatGB(size))
	}
	tbl.AddRow("TOTAL", "", formatGB(total))
	tbl.Print()
}

func shortenPath(path string) string {
	home, _ := os.UserHomeDir()
	if strings.HasPrefix(path, home) {
		return "~" + path[len(home):]
	}
	return path
}

func resolveOllamaModelsDir() string {
	if v := os.Getenv("OLLAMA_MODELS_DIR"); v != "" {
		return v
	}
	dir := viper.GetString("ollama.models_dir")
	if dir != "" {
		return config.ExpandHome(dir)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ollama", "models")
}

func findAMDCard() string {
	entries, err := filepath.Glob("/sys/class/drm/card*/device/vendor")
	if err != nil {
		return ""
	}
	for _, vendorPath := range entries {
		data, err := os.ReadFile(vendorPath)
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(data)) == "0x1002" {
			return filepath.Dir(vendorPath)
		}
	}
	return ""
}

func printGPUMemory() {
	ctx := context.Background()

	cardDevice := findAMDCard()
	if cardDevice != "" {
		vramUsed, err := os.ReadFile(filepath.Join(cardDevice, "mem_info_vram_used"))
		vramTotal, err2 := os.ReadFile(filepath.Join(cardDevice, "mem_info_vram_total"))
		gttUsed, err3 := os.ReadFile(filepath.Join(cardDevice, "mem_info_gtt_used"))
		gttTotal, err4 := os.ReadFile(filepath.Join(cardDevice, "mem_info_gtt_total"))

		if err == nil && err2 == nil && err3 == nil && err4 == nil {
			tbl := ui.NewTable("GPU Memory", "TYPE", "USED", "TOTAL")
			tbl.AddRow("VRAM", formatBytesStr(vramUsed), formatBytesStr(vramTotal))
			tbl.AddRow("GTT", formatBytesStr(gttUsed), formatBytesStr(gttTotal))
			tbl.Print()
			return
		}
	}

	// Fallback: try rocm-smi
	out, err := exec.RunCapture(ctx, "rocm-smi", []string{"--showmeminfo", "vram"}, exec.RunOpts{})
	if err == nil {
		fmt.Printf("  %s\n", ui.BoldStyle.Render("GPU Memory"))
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "Used") || strings.Contains(line, "Total") {
				fmt.Printf("  %s\n", strings.TrimSpace(line))
			}
		}
		fmt.Println()
	}
}

func dirSize(path string) int64 {
	var size int64
	filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			size += info.Size()
		}
		return nil
	})
	return size
}

func formatGB(bytes int64) string {
	gb := float64(bytes) / (1024 * 1024 * 1024)
	return fmt.Sprintf("%.1f GB", gb)
}

func formatBytesStr(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	var n int64
	fmt.Sscanf(s, "%d", &n)
	return ui.FormatGiB(n)
}

func portToSlot(portStr string) string {
	slot1 := fmt.Sprintf("%d", llamaserver.Slot1Port())
	slot2 := fmt.Sprintf("%d", llamaserver.Slot2Port())
	switch portStr {
	case slot1:
		return "1"
	case slot2:
		return "2"
	default:
		return "-"
	}
}
