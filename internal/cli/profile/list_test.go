package profile

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestProfileListStrata(t *testing.T) {
	tests := []struct {
		name        string
		mixed       bool
		unavailable bool
		relative    bool
		repo        string
	}{
		{name: "When only Strata is configured, it should show its qualified engine and repository", repo: "Edge0/Edge0-120B-q3k"},
		{name: "When backends are mixed, it should show each backend's binary", mixed: true, repo: "Edge0/Edge0-120B-q3k"},
		{name: "When the qualified engine is pack-relative, it should show its resolved path", relative: true},
		{name: "When Strata has no repository, it should show an explicit placeholder"},
		{name: "When the runtime is unavailable, it should still list the configured pack without inventing an engine", unavailable: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			dir := t.TempDir()
			pack := filepath.Join(dir, "edge0-120b-q3k")
			engine := filepath.Join(dir, "strata")
			exe := engine
			if tt.relative {
				engine = filepath.Join(pack, "strata")
				exe = "./strata"
			}
			data, err := json.Marshal(map[string]any{
				"cwd": pack, "host": "127.0.0.1", "model_name": "edge0-120b-q3k",
				"exe": exe, "args": []string{"--spec", "4"},
				"vision":  map[string]string{"exe": engine, "model": "model-skeleton.gguf", "mmproj": "model-skeleton.gguf"},
				"api_key": "private",
			})
			g.Expect(err).NotTo(HaveOccurred())
			if !tt.unavailable {
				g.Expect(os.WriteFile(filepath.Join(dir, "runtime.json"), data, 0600)).To(Succeed())
			}
			viper.Set("profiles.edge0-120b-strata", map[string]any{
				"backend": "strata", "type": "moe", "repo": tt.repo, "model_dir": pack,
				"runtime_config": filepath.Join(dir, "runtime.json"),
				"api_key_file":   filepath.Join(dir, "api-key"), "inventory_file": filepath.Join(dir, "inventory.json"),
			})
			if tt.mixed {
				viper.Set("profiles.llama", map[string]any{"model": "model.gguf", "bin": "/opt/llama-server"})
			}
			var stdout, stderr bytes.Buffer
			cmd := newProfileListCmd()
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs([]string{})
			g.Expect(cmd.Execute()).To(Succeed())
			output := stdout.String()
			g.Expect(output).To(ContainSubstring("BIN"))
			for line := range strings.SplitSeq(output, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "edge0-120b-strata ") {
					repo := tt.repo
					if repo == "" {
						repo = "-"
					}
					fields := strings.Fields(line)
					g.Expect(fields).To(HaveLen(9))
					g.Expect(fields[:4]).To(Equal([]string{"edge0-120b-strata", "strata", "moe", "8091"}))
					g.Expect(fields[5:7]).To(Equal([]string{repo, "edge0-120b-q3k"}))
					if tt.unavailable {
						g.Expect(fields[8]).To(Equal("-"))
					} else {
						g.Expect(fields[4]).To(Equal("mtp"))
						g.Expect(fields[7]).To(Equal("yes"))
						g.Expect(fields[8]).To(Equal(engine))
					}
				}
			}
			g.Expect(output).To(ContainSubstring("edge0-120b-strata"))
			g.Expect(output).NotTo(ContainSubstring("private"))
			g.Expect(stderr.String()).NotTo(ContainSubstring("private"))
			if tt.mixed {
				g.Expect(output).To(ContainSubstring("/opt/llama-server"))
			}
		})
	}
}
