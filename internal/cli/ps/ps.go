package ps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/podman"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type processInfo struct {
	Component                              string
	Status                                 string
	PID                                    string
	Port                                   string
	Model                                  string
	Extra                                  string
	Profile                                string
	ModelType                              string
	Managed                                string
	Health                                 string
	SpecType                               string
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
			if watch > 0 {
				return runWatch(cmd.Context(), watch)
			}
			printStatus(cmd.Context())
			return nil
		},
	}

	cmd.Flags().IntVar(&watch, "watch", 0, "Refresh interval in seconds (0 = one-shot)")

	return cmd
}

func runWatch(ctx context.Context, interval int) error {
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()
	for {
		fmt.Print("\033[2J\033[H") // Clear screen
		printStatus(ctx)
		fmt.Printf("\n  %s", ui.MutedStyle.Render(fmt.Sprintf("Refreshing every %ds — Ctrl+C to stop", interval)))
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func printStatus(ctx context.Context) {
	procs := gatherStatus(ctx)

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
		if (p.Component == "llama-server" || p.Component == "vllm" || p.Component == "strata" || p.Component == podman.Backend) && p.Status == "active" {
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
	for _, s := range servers {
		if s.Component != podman.Backend || s.Container == "" {
			continue
		}
		fmt.Printf("  %s: container=%s", s.Profile, s.Container)
		if s.Publication != "" {
			fmt.Printf("  publish=%s", s.Publication)
		}
		if s.Unit != "" {
			fmt.Printf("  systemd --user: %s", s.Unit)
		}
		fmt.Println()
		if s.ImageRef != "" {
			fmt.Printf("    image: %s\n", s.ImageRef)
		}
		if s.Image != "" && !strings.HasSuffix(s.ImageRef, "@"+s.Image) {
			fmt.Printf("    running image: %s\n", s.Image)
		}
	}
}

func gatherStatus(ctx context.Context) []processInfo {
	procs := []processInfo{checkOllama()}
	foundLlama := false
	for _, instance := range instances.Observe(ctx).Instances {
		foundLlama = foundLlama || instance.Backend == "llama-server"
		procs = append(procs, statusRow(instance))
	}
	if !foundLlama {
		procs = append(procs, processInfo{Component: "llama-server", Status: "stopped", PID: "-", Port: "-", Model: "-", Extra: "-"})
	}
	return procs
}

func statusRow(instance instances.Instance) processInfo {
	vision := "-"
	if instance.Vision != nil {
		vision = strconv.FormatBool(*instance.Vision)
	}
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
		SpecType: instance.Spec, Extra: inferenceDetails(ui.FormatPort(instance.Context), instance.KV, vision, instance.Spec),
	}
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

// Keep both status tables consistent, without treating unknown settings as disabled.
func inferenceDetails(ctxSize, kv, vision, spec string) string {
	values := []string{ctxSize, kv, vision, spec}
	keys := []string{"ctx", "kv", "vision", "spec"}
	for i, value := range values {
		if value == "" {
			value = "-"
		}
		values[i] = keys[i] + ":" + value
	}
	return strings.Join(values, " ")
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
