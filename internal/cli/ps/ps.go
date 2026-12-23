package ps

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"golang.org/x/sys/unix"
)

type processInfo struct {
	Component                              string
	Status                                 string
	PID                                    string
	Port                                   string
	Model                                  string
	Context                                int
	KV, Vision, Spec                       string
	Adapters                               instances.Adapters
	Profile                                string
	ModelType                              string
	Managed                                string
	Health                                 string
	Binary                                 string
	Image                                  string
	ImageRef, Publication, Container, Unit string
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
			out := cmd.OutOrStdout()
			if watch > 0 {
				return runWatch(cmd.Context(), out, watch)
			}
			return printStatus(cmd.Context(), out)
		},
	}

	cmd.Flags().IntVar(&watch, "watch", 0, "Refresh interval in seconds (0 = one-shot)")

	return cmd
}

func runWatch(ctx context.Context, out io.Writer, interval int) error {
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()
	interactive := ui.IsTerminal(out) && os.Getenv("TERM") != "dumb"
	for {
		procs, memory, disk := gatherStatus(ctx), readGPUMemory(ctx), diskUsage()
		if interactive {
			if _, err := io.WriteString(out, "\033[2J\033[H"); err != nil {
				return err
			}
		}
		if err := printReport(out, ui.TerminalWidth(out), procs, memory, disk); err != nil {
			return err
		}
		if interactive {
			if _, err := fmt.Fprintf(out, "Refreshing every %ds; Ctrl+C to stop.\n", interval); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func printStatus(ctx context.Context, out io.Writer) error {
	procs, memory, disk := gatherStatus(ctx), readGPUMemory(ctx), diskUsage()
	return printReport(out, ui.TerminalWidth(out), procs, memory, disk)
}

func printReport(out io.Writer, width int, procs []processInfo, memory gpuMemory, disk *ui.Table) error {
	var servers []processInfo
	services := ui.NewTable("Services", "RUNTIME", "PORT", "PID", "STATUS", "MODEL")
	healthySlots := make(map[string]bool)
	ollama := "stopped"
	for _, p := range procs {
		if p.Component != "ollama" && p.Port != "-" && p.Port != "" {
			servers = append(servers, p)
			if slot := portToSlot(p.Port); slot != "-" && p.Health == "healthy" && p.Status == "active" {
				healthySlots[slot] = true
			}
			continue
		}
		services.AddRow(p.Component, p.Port, ui.ValueOrDash(p.PID), ui.StatusText(p.Status), p.Model)
		if p.Component == "ollama" {
			ollama = p.Status
			if p.Model == "(idle)" {
				ollama = "idle"
			}
		}
	}
	summary := fmt.Sprintf("%d/2 slots healthy · Ollama %s", len(healthySlots), ollama)
	if memory.gttTotal != "" {
		gtt := fmt.Sprintf("GTT %s / %s", memory.gttUsed, memory.gttTotal)
		summary = joinStatusParts(ui.PanelBodyWidth(width), "", summary, gtt)
	}
	if err := ui.PrintPanel(out, width, "auriga ps", summary); err != nil {
		return err
	}
	if err := printInference(out, width, servers); err != nil {
		return err
	}
	if err := services.PrintWidth(out, width); err != nil {
		return err
	}
	if err := memory.print(out, width); err != nil {
		return err
	}
	if err := disk.PrintWidth(out, width); err != nil {
		return err
	}
	return printInstanceDetails(out, width, servers)
}

func printInference(out io.Writer, width int, servers []processInfo) error {
	if len(servers) == 0 {
		return ui.PrintPanel(out, width, "Inference", "No inference instances observed.")
	}
	table := ui.NewTable("Inference", "SLOT", "MODEL", "PORT", "RUNTIME", "HEALTH", "CTX", "KV", "SPEC", "VISION")
	for _, p := range servers {
		ctx, kv, spec, vision := inferenceSettings(p)
		table.AddRow(portToSlot(p.Port), instanceName(p), p.Port, p.Component, ui.StatusText(p.Health), ctx, kv, spec, vision)
	}
	if table.Fits(ui.PanelBodyWidth(width)) {
		return table.PrintWidth(out, width)
	}

	var rows []string
	for _, p := range servers {
		slot := ""
		if n := portToSlot(p.Port); n != "-" {
			slot = n + "  "
		}
		ctx, kv, spec, vision := inferenceSettings(p)
		switch vision {
		case "yes":
			vision = "vision"
		case "no":
			vision = "no vision"
		default:
			vision = "vision: -"
		}
		if spec == "-" {
			spec = "spec: -"
		}
		first := slot + ui.ModelStyle.Render(instanceName(p))
		address := ":" + ui.PortStyle.Render(p.Port) + "  " + ui.StatusText(p.Health)
		if ui.VisibleWidth(first+"  "+address) <= ui.PanelBodyWidth(width) {
			first += "  " + address
		} else {
			first += "\n   " + address
		}
		settings := joinStatusParts(ui.PanelBodyWidth(width), "   ", ui.RuntimeStyle.Render(p.Component), ctx+" ctx", "KV "+kv, spec, vision)
		rows = append(rows, first+"\n"+settings)
	}
	return ui.PrintPanel(out, width, "Inference", strings.Join(rows, "\n\n"))
}

func joinStatusParts(width int, indent string, parts ...string) string {
	line := indent + parts[0]
	var lines []string
	for _, part := range parts[1:] {
		if next := line + " · " + part; ui.VisibleWidth(next) <= width {
			line = next
		} else {
			lines = append(lines, line)
			line = indent + part
		}
	}
	return strings.Join(append(lines, line), "\n")
}

func instanceName(p processInfo) string {
	if p.Profile != "" && p.Profile != "-" {
		return p.Profile
	}
	return p.Model
}

func inferenceSettings(p processInfo) (ctx, kv, spec, vision string) {
	types := strings.Split(ui.ValueOrDash(p.KV), "/")
	for i, value := range types {
		types[i] = ui.StatusText(value)
	}
	return ui.FormatContext(p.Context), strings.Join(types, "/"), ui.ValueOrDash(p.Spec), ui.ValueOrDash(p.Vision)
}

func printInstanceDetails(out io.Writer, width int, servers []processInfo) error {
	if len(servers) == 0 {
		return nil
	}
	var blocks []string
	for _, s := range servers {
		location := "Port " + ui.PortStyle.Render(s.Port)
		if slot := portToSlot(s.Port); slot != "-" {
			location = "Slot " + slot
		}
		name := instanceName(s)
		fields := []ui.OrderedParam{
			{Key: "Process", Value: "PID " + s.PID + " · " + s.ModelType + " · " + s.Managed},
		}
		if s.Model != name && s.Model != "-" {
			fields = append(fields, ui.OrderedParam{Key: "Model", Value: ui.ModelStyle.Render(s.Model)})
		}
		if s.Binary != "" && s.Binary != s.Component {
			fields = append(fields, ui.OrderedParam{Key: "Binary", Value: s.Binary})
		}
		fields = append(fields,
			ui.OrderedParam{Key: "Vision", Value: visionDetail(s)},
			ui.OrderedParam{Key: "SD", Value: speculativeDetail(s)},
			ui.OrderedParam{Key: "LoRA", Value: loraDetail(s.Adapters)},
			ui.OrderedParam{Key: "Container", Value: s.Container},
			ui.OrderedParam{Key: "Published", Value: ui.FormatPublication(s.Publication)},
			ui.OrderedParam{Key: "Unit", Value: s.Unit},
			ui.OrderedParam{Key: "Image", Value: s.ImageRef},
		)
		if s.Image != "" && !strings.HasSuffix(s.ImageRef, "@"+s.Image) {
			label := "Image ID"
			if strings.HasPrefix(s.Image, "sha256:") {
				label = "Digest"
			}
			fields = append(fields, ui.OrderedParam{Key: label, Value: s.Image})
		}
		fields = slices.DeleteFunc(fields, func(field ui.OrderedParam) bool { return field.Value == "" })
		blocks = append(blocks, location+" · "+ui.ModelStyle.Render(name)+"\n"+
			ui.FieldLines(ui.PanelBodyWidth(width), fields...))
	}
	return ui.PrintPanel(out, width, "Instance details", strings.Join(blocks, "\n\n"))
}

func visionDetail(s processInfo) string {
	if s.Adapters.Projector != "" {
		return filepath.Base(s.Adapters.Projector) + " (projector)"
	}
	switch s.Vision {
	case "yes":
		return "enabled"
	case "no":
		return "disabled"
	default:
		return "-"
	}
}

func speculativeDetail(s processInfo) string {
	if s.Spec == "" || s.Spec == "-" {
		return "-"
	}
	if s.Spec == "none" {
		return "disabled"
	}
	parts := []string{s.Spec}
	switch {
	case s.Adapters.DraftFile != "":
		parts = append(parts, filepath.Base(s.Adapters.DraftFile))
	case s.Adapters.DraftRepo != "":
		parts = append(parts, s.Adapters.DraftRepo)
	case s.Adapters.BuiltInDraft:
		parts = append(parts, "built-in")
	}
	if s.Adapters.DraftTokens > 0 {
		parts = append(parts, fmt.Sprintf("max %d tokens", s.Adapters.DraftTokens))
	}
	return strings.Join(parts, " · ")
}

func loraDetail(adapters instances.Adapters) string {
	var lines []string
	if adapters.LoadedLoRAs != nil {
		for _, adapter := range adapters.LoadedLoRAs {
			line := filepath.Base(adapter.Path)
			if adapter.ID != nil {
				line = fmt.Sprintf("#%d %s", *adapter.ID, line)
			}
			if adapter.Scale != nil {
				line += fmt.Sprintf(" · default scale %g", *adapter.Scale)
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			return "none"
		}
		return strings.Join(lines, "\n")
	}
	for _, path := range adapters.LaunchLoRAs {
		lines = append(lines, filepath.Base(path)+" (launch flag; unverified)")
	}
	return ui.ValueOrDash(strings.Join(lines, "\n"))
}

func gatherStatus(ctx context.Context) []processInfo {
	procs := []processInfo{checkOllama()}
	foundLlama := false
	for _, instance := range instances.ObserveWithAdapters(ctx).Instances {
		foundLlama = foundLlama || instance.Backend == "llama-server"
		procs = append(procs, statusRow(instance))
	}
	if !foundLlama {
		procs = append(procs, processInfo{Component: "llama-server", Status: "stopped", PID: "-", Port: "-", Model: "-"})
	}
	return procs
}

func statusRow(instance instances.Instance) processInfo {
	status := "active"
	if instance.Health == "inactive" {
		status = "stopped"
	}
	unit := ""
	if instance.Owner != nil {
		unit = instance.Owner.Unit
	}
	return processInfo{
		Component: instance.Backend, Status: status, PID: ui.FormatPort(instance.PID),
		Port: ui.FormatPort(instance.Port), Model: ui.ValueOrDash(instance.Model), Binary: instance.Binary, Image: instance.Image,
		ImageRef: instance.ImageRef, Publication: instance.Publication, Container: instance.ContainerName, Unit: unit,
		Profile: ui.ValueOrDash(instance.Profile), ModelType: ui.ValueOrDash(instance.Type),
		Managed: ui.ValueOrDash(instance.Management), Health: ui.ValueOrDash(instance.Health),
		Context: instance.Context, KV: instance.KV, Vision: ui.FormatVision(instance.Vision), Spec: instance.Spec,
		Adapters: instance.Adapters,
	}
}

func checkOllama() processInfo {
	p := processInfo{Component: "ollama", Status: "stopped", PID: "-", Port: "-", Model: "-"}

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

func diskUsage() *ui.Table {
	ggufDir := config.ExpandHome(viper.GetString("llama_server.gguf_dir"))
	mmprojDir := config.ExpandHome(viper.GetString("llama_server.mmproj_dir"))
	ollamaDir := resolveOllamaModelsDir()
	infraDir := config.ExpandHome("~/infra")

	tbl := ui.NewTable("Disk usage", "STORE", "USED", "PATH")
	tbl.AddRow("Ollama models", ui.FormatGiB(dirSize(ollamaDir)), shortenPath(ollamaDir))
	tbl.AddRow("GGUF models", ui.FormatGiB(dirSize(ggufDir)), shortenPath(ggufDir))
	tbl.AddRow("MM Projectors", ui.FormatGiB(dirSize(mmprojDir)), shortenPath(mmprojDir))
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
	}
	var paths []string
	for path := range seenPacks {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		tbl.AddRow("Strata pack", ui.FormatGiB(dirSize(path)), shortenPath(path))
	}
	tbl.AddRow("/infra", filesystemUsed(infraDir), "~/infra")
	tbl.AddRow("root", filesystemUsed("/"), "/")
	return tbl
}

func filesystemUsed(path string) string {
	var stats unix.Statfs_t
	if err := unix.Statfs(path, &stats); err != nil {
		return ui.StatusText("unknown")
	}
	return ui.FormatGiB(int64(stats.Blocks-stats.Bfree) * int64(stats.Bsize))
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

type gpuMemory struct {
	vramUsed, vramTotal, gttUsed, gttTotal string
	fallback                               []string
}

func readGPUMemory(ctx context.Context) gpuMemory {
	cardDevice := findAMDCard()
	if cardDevice != "" {
		vramUsed, err := os.ReadFile(filepath.Join(cardDevice, "mem_info_vram_used"))
		vramTotal, err2 := os.ReadFile(filepath.Join(cardDevice, "mem_info_vram_total"))
		gttUsed, err3 := os.ReadFile(filepath.Join(cardDevice, "mem_info_gtt_used"))
		gttTotal, err4 := os.ReadFile(filepath.Join(cardDevice, "mem_info_gtt_total"))

		if err == nil && err2 == nil && err3 == nil && err4 == nil {
			return gpuMemory{vramUsed: formatBytesStr(vramUsed), vramTotal: formatBytesStr(vramTotal),
				gttUsed: formatBytesStr(gttUsed), gttTotal: formatBytesStr(gttTotal)}
		}
	}

	// Fallback: try rocm-smi
	info, err := exec.RunCapture(ctx, "rocm-smi", []string{"--showmeminfo", "vram"}, exec.RunOpts{})
	var memory gpuMemory
	if err == nil {
		for _, line := range strings.Split(info, "\n") {
			if strings.Contains(line, "Used") || strings.Contains(line, "Total") {
				memory.fallback = append(memory.fallback, strings.TrimSpace(line))
			}
		}
	}
	return memory
}

func (m gpuMemory) print(out io.Writer, width int) error {
	if m.gttTotal != "" {
		tbl := ui.NewTable("GPU memory", "POOL", "USED", "TOTAL")
		tbl.AddRow("VRAM", m.vramUsed, m.vramTotal)
		tbl.AddRow("GTT", m.gttUsed, m.gttTotal)
		return tbl.PrintWidth(out, width)
	}
	body := strings.Join(m.fallback, "\n")
	if body == "" {
		body = "GPU memory metrics unavailable."
	}
	return ui.PrintPanel(out, width, "GPU memory", body)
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
