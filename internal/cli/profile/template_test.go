package profile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jparrill/auriga-cli/internal/ui"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestProfileChatTemplateCheck(t *testing.T) {
	tests := []struct {
		name        string
		asset       string
		switchModel bool
		wantErr     string
	}{
		{
			name:  "When a relative template is a readable symlink, it should verify the existing file during sync",
			asset: "symlink",
		},
		{
			name:    "When a configured template was moved, it should report the missing path during sync",
			wantErr: "no such file or directory",
		},
		{
			name:    "When the configured template is empty, it should fail sync",
			asset:   "empty",
			wantErr: "must be a non-empty regular file",
		},
		{
			name:    "When the template flag is missing its value, it should fail sync",
			asset:   "no argument",
			wantErr: "--chat-template-file requires a local Jinja template path",
		},
		{
			name:        "When switching to a profile with no template file at its configured path, it should fail before announcing a switch",
			switchModel: true,
			wantErr:     "Jinja chat template",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			ui.InitLogger(false)
			viper.Reset()
			t.Cleanup(viper.Reset)
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("TMPDIR", dir)
			model := filepath.Join(dir, "model.gguf")
			template := filepath.Join(dir, "chat template.jinja")
			g.Expect(os.WriteFile(model, []byte("fixture"), 0600)).To(Succeed())
			flags := []string{"--jinja", "--chat-template-file", template}
			switch tt.asset {
			case "symlink":
				target := filepath.Join(dir, "qwen3.jinja")
				g.Expect(os.WriteFile(target, []byte("{{ messages }}"), 0600)).To(Succeed())
				g.Expect(os.Symlink(filepath.Base(target), template)).To(Succeed())
				flags[2] = filepath.Base(template)
			case "empty":
				g.Expect(os.WriteFile(template, nil, 0600)).To(Succeed())
			case "no argument":
				flags = flags[:2]
			}
			viper.Set("llama_server.gguf_dir", dir)
			viper.Set("profiles.fixture.model", filepath.Base(model))
			viper.Set("profiles.fixture.flags", flags)
			cmd := newProfileSyncCmd()
			cmd.SetArgs([]string{"fixture", "--force"})
			if tt.switchModel {
				cmd = newProfileSwitchCmd()
				cmd.SetArgs([]string{"fixture", "--persistent", "--slot", "1"})
			}
			var commandErr error
			output := captureValidateOutput(t, func() {
				commandErr = cmd.ExecuteContext(t.Context())
			})
			if tt.wantErr == "" {
				g.Expect(commandErr).NotTo(HaveOccurred())
				g.Expect(output).To(ContainSubstring("Jinja chat template verified: " + template))
				return
			}
			g.Expect(commandErr).To(MatchError(ContainSubstring(tt.wantErr)))
			if tt.asset != "no argument" {
				g.Expect(commandErr).To(MatchError(ContainSubstring(template)))
			}
			g.Expect(output).NotTo(ContainSubstring("Switch inference profile"))
		})
	}
}
