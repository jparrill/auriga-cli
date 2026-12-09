package ps

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/mattn/go-runewidth"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestMain(m *testing.M) {
	ui.InitLogger(false)
	os.Exit(m.Run())
}

func TestResolveOllamaModelsDir_FromEnv(t *testing.T) {
	t.Setenv("OLLAMA_MODELS_DIR", "/tmp/test-ollama")
	NewWithT(t).Expect(resolveOllamaModelsDir()).To(Equal("/tmp/test-ollama"))
}

func TestResourceSizeFormat(t *testing.T) {
	tests := map[string]struct {
		bytes int64
		gb    string
	}{
		"When no storage is used, it should show zero":    {0, "0.0 GiB"},
		"When one unit is used, it should show 1.0 GiB":   {1073741824, "1.0 GiB"},
		"When a fraction is used, it should show 1.5 GiB": {1610612736, "1.5 GiB"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) { NewWithT(t).Expect(ui.FormatGiB(tt.bytes)).To(Equal(tt.gb)) })
	}
	NewWithT(t).Expect(formatBytesStr([]byte("1073741824\n"))).To(Equal("1.0 GiB"))
}

func TestPortToSlot(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("llama_server.slot_1_port", 8090)
	viper.Set("llama_server.slot_2_port", 8091)
	tests := map[string]struct{ port, want string }{
		"When observing the first port, it should show slot 1":         {"8090", "1"},
		"When observing the second port, it should show slot 2":        {"8091", "2"},
		"When observing a custom port, it should leave the slot blank": {"9999", "-"},
		"When the port is unknown, it should leave the slot blank":     {"", "-"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) { NewWithT(t).Expect(portToSlot(tt.port)).To(Equal(tt.want)) })
	}
}

func TestRuntimeStatus(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("llama_server.slot_1_port", 8090)
	viper.Set("llama_server.slot_2_port", 8091)
	const digest = "sha256:382e8296ff68fcd7deda7847a3bf4b55882d31041bec6bfb2dffe4ea9bb90de6"
	primary, secondary, disabled, scale := 0, 1, 0.0, 0.75
	procs := []processInfo{
		{Component: "ollama", Status: "active", PID: "1415", Port: "11434", Model: "(idle)"},
		{
			Component: "podman", Status: "active", Profile: "halogen-qwen3.8-27b", Model: "halogen-qwen3.8-27b",
			Port: "8090", PID: "2294507", Health: "healthy", ModelType: "dense", Managed: "quadlet",
			Context: 262144, KV: "bf16", Vision: "yes", Spec: "mtp", Container: "auriga-podman-8090-example-0",
			Publication: "0.0.0.0:8090:8731/tcp", Unit: "auriga-podman-8090-example-0.service",
			ImageRef: "ghcr.io/peonist-ai/halogen-flash-server:latest", Image: digest,
		},
		{
			Component: "llama-server", Status: "active", Profile: "qwen4-35b-abliterated-q4",
			Model: "Qwen4-35B-A3B-Uncensored-Q4_K_M.gguf", Port: "8091", PID: "2386672",
			Health: "healthy", ModelType: "moe", Managed: "systemd", Unit: "auriga-llama-server-8091.service",
			Context: 262144, KV: "f16/f16", Vision: "yes", Spec: "mtp",
			Adapters: instances.Adapters{
				Projector: "/models/projectors/vision.gguf", DraftFile: "/models/mtp.gguf", DraftTokens: 3,
				LoadedLoRAs: []inference.LoRAAdapter{
					{ID: &primary, Path: "/models/coder.gguf", Scale: &disabled},
					{ID: &secondary, Path: "/models/reviewer.gguf", Scale: &scale},
				},
			},
		},
	}
	for name, width := range map[string]int{
		"When the table fits, it should group details with their own instance":      120,
		"When the terminal is narrow, it should wrap without losing launch details": 64,
		"When the terminal is very narrow, it should keep the whole digest":         48,
	} {
		t.Run(name, func(t *testing.T) {
			g := NewWithT(t)
			var out bytes.Buffer
			disk := ui.NewTable("Disk usage", "STORE", "USED", "PATH")
			disk.AddRow("GGUF", "50.0 GiB", "/models")
			g.Expect(printReport(&out, width, procs, gpuMemory{gttUsed: "63.5 GiB", gttTotal: "105.5 GiB"}, disk)).To(Succeed())
			text := out.String()

			overview, details, found := strings.Cut(text, "╭─ Instance details")
			g.Expect(found).To(BeTrue())
			for _, title := range []string{"auriga ps", "Inference", "Services", "GPU memory", "Disk usage"} {
				g.Expect(overview).To(ContainSubstring("╭─ " + title))
			}
			g.Expect(overview).To(ContainSubstring("2/2 slots healthy"))
			g.Expect(overview).To(ContainSubstring("f16/f16"))
			g.Expect(details).To(ContainSubstring("Slot 1 · halogen-qwen3.8-27b"))
			halogen, qwen, found := strings.Cut(details, "Slot 2 · qwen4-35b-abliterated-q4")
			g.Expect(found).To(BeTrue())
			g.Expect(strings.Join(strings.Fields(strings.ReplaceAll(halogen, "│", "")), "")).To(ContainSubstring(digest))
			g.Expect(halogen).To(ContainSubstring("0.0.0.0:8090:8731/tcp"))
			g.Expect(halogen).To(ContainSubstring("auriga-podman-8090-example-0.service"))
			g.Expect(qwen).NotTo(ContainSubstring("Container"))
			g.Expect(overview).NotTo(ContainSubstring("coder.gguf"))
			g.Expect(halogen).NotTo(ContainSubstring("vision.gguf"))
			g.Expect(qwen).NotTo(ContainSubstring("/models/"))
			for _, detail := range []string{"vision.gguf (projector)", "mtp · mtp.gguf · max 3 tokens",
				"#0 coder.gguf · default scale 0", "#1 reviewer.gguf · default scale 0.75"} {
				g.Expect(qwen).To(ContainSubstring(detail))
			}
			for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
				g.Expect(runewidth.StringWidth(line)).To(Equal(width), "%q", line)
				g.Expect(line).To(MatchRegexp("[╮│╯]$"))
			}
		})
	}
}

func TestLoRADetail(t *testing.T) {
	tests := map[string]struct {
		adapters instances.Adapters
		want     string
	}{
		"When the runtime reports no adapters, it should override stale launch flags": {
			adapters: instances.Adapters{LoadedLoRAs: []inference.LoRAAdapter{}, LaunchLoRAs: []string{"stale.gguf"}},
			want:     "none",
		},
		"When only a launch flag is available, it should mark the adapter unverified": {
			adapters: instances.Adapters{LaunchLoRAs: []string{"/models/requested.gguf"}},
			want:     "requested.gguf (launch flag; unverified)",
		},
		"When the runtime does not expose adapters, it should leave the detail unknown": {want: "-"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) { NewWithT(t).Expect(loraDetail(tt.adapters)).To(Equal(tt.want)) })
	}
}

func TestRuntimeHealth(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("llama_server.slot_2_port", 8091)
	tests := []struct {
		name  string
		procs []processInfo
		want  string
	}{
		{
			name: "When a runtime does not respond, it should report it without counting it healthy",
			procs: []processInfo{{Component: "llama-server", Status: "active", Health: "unreachable",
				Port: "8091", Profile: "lite", KV: "unknown"}},
			want: "unreachable",
		},
		{
			name:  "When no inference runtime is observed, it should show an empty inference panel",
			procs: []processInfo{{Component: "llama-server", Status: "stopped", Port: "-"}},
			want:  "No inference instances observed.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			g := NewWithT(t)
			g.Expect(printReport(&out, 80, tt.procs, gpuMemory{}, ui.NewTable("Disk usage", "STORE", "USED", "PATH"))).To(Succeed())
			g.Expect(out.String()).To(ContainSubstring("0/2 slots healthy"))
			g.Expect(out.String()).To(ContainSubstring(tt.want))
		})
	}
}

func TestDiskUsage(t *testing.T) {
	tests := []struct {
		name        string
		linkInfra   bool
		expectedUse string
	}{
		{"When infra is a symlink, it should show the target filesystem usage", true, `^\d+\.\d GiB$`},
		{"When infra is missing, it should leave its usage unknown", false, "^unknown$"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("OLLAMA_MODELS_DIR", "")
			if tt.linkInfra {
				g.Expect(os.Symlink(t.TempDir(), filepath.Join(home, "infra"))).To(Succeed())
			}
			tbl := diskUsage()
			g.Expect(tbl.Rows).To(HaveLen(5))
			g.Expect(tbl.Rows[3]).To(HaveExactElements("/infra", MatchRegexp(tt.expectedUse), "~/infra"))
			g.Expect(tbl.Rows[4]).To(HaveExactElements("root", MatchRegexp(`^\d+\.\d GiB$`), "/"))
		})
	}
}
