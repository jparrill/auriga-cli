package ps

import (
	"os"
	"testing"

	"github.com/jparrill/auriga-cli/internal/ui"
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
		"When no storage is used, it should show zero":   {0, "0.0 GB"},
		"When one unit is used, it should show 1.0 GB":   {1073741824, "1.0 GB"},
		"When a fraction is used, it should show 1.5 GB": {1610612736, "1.5 GB"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) { NewWithT(t).Expect(formatGB(tt.bytes)).To(Equal(tt.gb)) })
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
