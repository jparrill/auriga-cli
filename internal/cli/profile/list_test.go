package profile

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/jparrill/auriga-cli/internal/ui"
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
		{name: "When Strata is configured, it should list features and show engine and repository in the detail view", repo: "Edge0/Edge0-120B-q3k"},
		{name: "When backends are mixed, it should show each binary only in its profile's details", mixed: true, repo: "Edge0/Edge0-120B-q3k"},
		{name: "When the qualified engine is pack-relative, it should show its resolved path in the detail view", relative: true},
		{name: "When Strata has no repository, it should show an explicit placeholder in the detail view"},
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
			cmd := NewProfileCmd()
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs([]string{"list"})
			g.Expect(cmd.Execute()).To(Succeed())
			output := stdout.String()
			features := "mtp, vision"
			if tt.unavailable {
				features = "-"
			}
			g.Expect(output).To(MatchRegexp(`edge0-120b-strata +strata +8091 +moe +` + features))
			g.Expect(output).NotTo(ContainSubstring(engine))
			g.Expect(output).NotTo(ContainSubstring("edge0-120b-q3k"))
			g.Expect(output).NotTo(ContainSubstring("/opt/llama-server"))
			g.Expect(output).NotTo(ContainSubstring("private"))
			g.Expect(stderr.String()).NotTo(ContainSubstring("private"))

			stdout.Reset()
			cmd.SetArgs([]string{"show", "edge0-120b-strata"})
			g.Expect(cmd.Execute()).To(Succeed())
			details := stdout.String()
			g.Expect(details).To(MatchRegexp(`Profile +edge0-120b-strata`))
			g.Expect(details).To(MatchRegexp(`Model +edge0-120b-q3k`))
			g.Expect(details).To(MatchRegexp(`Repo +` + regexp.QuoteMeta(ui.ValueOrDash(tt.repo))))
			if tt.unavailable {
				g.Expect(details).To(MatchRegexp(`Binary +-`))
				g.Expect(stderr.String()).To(ContainSubstring("unable to read Strata runtime metadata"))
			} else {
				unwrapped := strings.Join(strings.Fields(strings.ReplaceAll(details, "│", "")), "")
				g.Expect(unwrapped).To(ContainSubstring(engine))
				g.Expect(details).To(MatchRegexp(`Vision +yes`))
			}
			g.Expect(details).NotTo(ContainSubstring("private"))
			if tt.mixed {
				stdout.Reset()
				cmd.SetArgs([]string{"show", "llama"})
				g.Expect(cmd.Execute()).To(Succeed())
				g.Expect(stdout.String()).To(ContainSubstring("/opt/llama-server"))
			}
		})
	}
}

func TestProfileListLayout(t *testing.T) {
	vision := true
	profiles := []profilecatalog.Profile{
		{Name: "edge0-120b-strata", Backend: "strata", Port: 8090, Type: "moe",
			Metadata: profilecatalog.Metadata{Spec: "mtp", Vision: &vision}},
		{Name: "qwen4-35b-abliterated-q4", Backend: "llama-server", Port: 8091, Type: "moe",
			Metadata: profilecatalog.Metadata{Spec: "mtp", Vision: &vision}},
	}
	for _, tt := range []struct {
		name  string
		width int
		row   string
	}{
		{"When columns fit, it should use a single row per profile", 80, `qwen4-35b-abliterated-q4 +llama-server +8091 +moe +mtp, vision`},
		{"When columns do not fit, it should use a name and a single feature line", 56, `qwen4-35b-abliterated-q4 +│\n│ +llama-server · :8091 · moe · mtp, vision`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			var out bytes.Buffer
			g.Expect(printProfiles(&out, tt.width, profiles)).To(Succeed())
			g.Expect(out.String()).To(MatchRegexp(tt.row))
			for line := range strings.SplitSeq(strings.TrimSuffix(out.String(), "\n"), "\n") {
				g.Expect(ui.VisibleWidth(line)).To(Equal(tt.width))
				g.Expect(line).To(MatchRegexp(`[│╮╯]$`))
			}
		})
	}
}
