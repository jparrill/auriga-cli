package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestLoRACommands(t *testing.T) {
	tests := []struct {
		name, profile, wantErr string
		args                   []string
	}{
		{
			name:    "When a configured adapter is missing, it should fail profile validation",
			profile: "lora: missing.gguf\n    repo: test/base", args: []string{"profile", "validate"},
			wantErr: "validation found errors",
		},
		{
			name:    "When a configured adapter is missing, it should refuse to switch the slot",
			profile: "lora: missing.gguf", args: []string{"profile", "switch", "adapted", "--slot", "1", "--yes"},
			wantErr: "LoRA adapter \"missing.gguf\"",
		},
		{
			name:    "When only the adapter repo is specified, it should refuse to sync",
			profile: "lora_repo: test/adapters", args: []string{"profile", "sync", "--name", "adapted"},
			wantErr: "lora must name one GGUF",
		},
		{
			name:    "When managed and raw adapter inputs conflict, it should refuse to serve the profile",
			profile: "lora: adapter.gguf\n    flags: [--lora=legacy.gguf]",
			args:    []string{"profile", "serve", "adapted", "--slot", "1", "--yes"},
			wantErr: "lora and --lora cannot be configured together",
		},
		{
			name:    "When a local adapter is missing, it should fail model ensure",
			profile: "lora: missing.gguf", args: []string{"model", "ensure", "--profile", "adapted"},
			wantErr: "LoRA adapter \"missing.gguf\"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			g.Expect(os.WriteFile(path, fmt.Appendf(nil, `llama_server:
  gguf_dir: %q
  bin: /bin/sh
profiles:
  adapted:
    model: base.gguf
    %s
`, dir, tt.profile), 0600)).To(Succeed())
			g.Expect(os.WriteFile(filepath.Join(dir, "base.gguf"), []byte("fixture"), 0600)).To(Succeed())

			// No network metadata is needed for base weights in the fixture.
			cmd := NewRootCmd()
			cmd.SetArgs(append([]string{"--config", path}, tt.args...))
			g.Expect(cmd.ExecuteContext(t.Context())).To(MatchError(ContainSubstring(tt.wantErr)))
		})
	}
}
