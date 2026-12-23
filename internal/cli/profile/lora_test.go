package profile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jparrill/auriga-cli/internal/lifecycle"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestPrepareLoRAProfile(t *testing.T) {
	for _, tt := range []struct {
		name        string
		configured  bool
		create      bool
		flags       []string
		wantErr     string
		wantManaged bool
	}{
		{
			name:       "When a configured adapter exists, it should launch with its absolute path",
			configured: true, create: true, flags: []string{"--lora-init-without-apply"}, wantManaged: true,
		},
		{
			name:       "When a required adapter is absent, it should refuse to prepare the slot change",
			configured: true, wantErr: "LoRA adapter",
		},
		{
			name:  "When only an existing raw adapter flag is configured, it should preserve it",
			flags: []string{"--lora-scaled", "manual.gguf:0.5"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			dir := t.TempDir()
			profile := map[string]any{"model": "base.gguf", "flags": tt.flags}
			adapter := filepath.Join(dir, "adapter.gguf")
			if tt.configured {
				profile["lora"] = "adapter.gguf"
			}
			if tt.create {
				g.Expect(os.WriteFile(adapter, []byte("GGUF"), 0600)).To(Succeed())
			}
			g.Expect(os.WriteFile(filepath.Join(dir, "base.gguf"), []byte("GGUF"), 0600)).To(Succeed())
			viper.Set("profiles.adapted", profile)
			viper.Set("llama_server.gguf_dir", dir)
			viper.Set("llama_server.bin", "/bin/sh")
			viper.Set("llama_server.slot_1_port", 8090)

			selected := profilecatalog.List(viper.GetViper())[0]
			g.Expect(selected.Diagnostics).To(BeEmpty())
			launch, err := (llamaLaunchProvider{}).prepare(launchRequest{
				ctx: t.Context(), profile: selected, slot: 1, context: 16384, verify: true,
			})
			if tt.wantErr != "" {
				g.Expect(err).To(MatchError(ContainSubstring(tt.wantErr)))
				g.Expect(launch).To(BeNil())
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			direct := launch.(lifecycle.DirectLaunch)
			if tt.wantManaged {
				paths, err := llamaserver.LoRAPaths(direct.Args)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(paths).To(Equal([]string{adapter}))
				g.Expect(direct.Endpoint.RequiredLoRA).To(Equal(adapter))
			} else {
				g.Expect(direct.Endpoint.RequiredLoRA).To(BeEmpty())
			}
			g.Expect(direct.Args[len(direct.Args)-len(tt.flags):]).To(Equal(tt.flags))
		})
	}
}
