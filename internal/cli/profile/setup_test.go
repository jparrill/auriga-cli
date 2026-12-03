package profile

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/ui"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

type setupTransport func(*http.Request) (*http.Response, error)

func (f setupTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestProfileSetupDryRun(t *testing.T) {
	tests := []struct {
		name        string
		modelExists bool
	}{
		{name: "When the model is missing, it should preview without downloading or writing the config"},
		{name: "When the model is already present, it should preview without registering the profile", modelExists: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			ui.InitLogger(false)
			dir := t.TempDir()
			configPath := filepath.Join(dir, "config.yaml")
			original := []byte("profiles: {}\n")
			g.Expect(os.WriteFile(configPath, original, 0600)).To(Succeed())
			weights := filepath.Join(dir, "weights")
			g.Expect(os.Mkdir(weights, 0700)).To(Succeed())
			if tt.modelExists {
				g.Expect(os.WriteFile(filepath.Join(weights, "fixture.gguf"), []byte("data"), 0600)).To(Succeed())
			}
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.SetConfigFile(configPath)
			g.Expect(viper.ReadInConfig()).To(Succeed())
			viper.Set("llama_server.gguf_dir", weights)
			t.Setenv("HF_TOKEN", "test-token")
			dryRun, yes, transport := config.DryRun, config.Yes, http.DefaultTransport
			t.Cleanup(func() {
				config.DryRun, config.Yes, http.DefaultTransport = dryRun, yes, transport
			})
			config.DryRun, config.Yes = true, tt.modelExists
			var paths []string
			http.DefaultTransport = setupTransport(func(req *http.Request) (*http.Response, error) {
				paths = append(paths, req.URL.Path)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
					`[{"path":"fixture.gguf","size":4}]`))}, nil
			})
			cmd := newProfileSetupCmd()
			cmd.SetArgs([]string{"preview", "--repo", "fixture/model"})
			g.Expect(cmd.ExecuteContext(t.Context())).To(Succeed())
			g.Expect(paths).To(Equal([]string{"/api/models/fixture/model/tree/main"}))
			data, err := os.ReadFile(configPath)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(data).To(Equal(original))
			entries, err := os.ReadDir(weights)
			g.Expect(err).NotTo(HaveOccurred())
			if tt.modelExists {
				g.Expect(entries).To(HaveLen(1))
			} else {
				g.Expect(entries).To(BeEmpty())
			}
		})
	}
}

func TestNewProfileSetupCmd(t *testing.T) {
	tests := []struct {
		name  string
		check func(t *testing.T)
	}{
		{
			name: "When building profile command, it should register the setup subcommand",
			check: func(t *testing.T) {
				cmd := NewProfileCmd()
				for _, sub := range cmd.Commands() {
					if sub.Name() == "setup" {
						return
					}
				}
				t.Error("setup subcommand not found")
			},
		},
		{
			name: "When creating setup command, it should require repo flag",
			check: func(t *testing.T) {
				cmd := newProfileSetupCmd()
				f := cmd.Flags().Lookup("repo")
				if f == nil {
					t.Fatal("--repo flag not found")
				}
			},
		},
		{
			name: "When creating setup command, it should have vision flag defaulting to false",
			check: func(t *testing.T) {
				cmd := newProfileSetupCmd()
				f := cmd.Flags().Lookup("vision")
				if f == nil {
					t.Fatal("--vision flag not found")
				}
				if f.DefValue != "false" {
					t.Errorf("got default %q, want %q", f.DefValue, "false")
				}
			},
		},
		{
			name: "When creating setup command, it should have quant flag defaulting to empty",
			check: func(t *testing.T) {
				cmd := newProfileSetupCmd()
				f := cmd.Flags().Lookup("quant")
				if f == nil {
					t.Fatal("--quant flag not found")
				}
				if f.DefValue != "" {
					t.Errorf("got default %q, want empty", f.DefValue)
				}
			},
		},
		{
			name: "When creating setup command, it should require exactly 1 argument",
			check: func(t *testing.T) {
				cmd := newProfileSetupCmd()
				if err := cmd.Args(cmd, []string{}); err == nil {
					t.Error("expected error with 0 args")
				}
				if err := cmd.Args(cmd, []string{"name"}); err != nil {
					t.Errorf("expected no error with 1 arg, got %v", err)
				}
				if err := cmd.Args(cmd, []string{"a", "b"}); err == nil {
					t.Error("expected error with 2 args")
				}
			},
		},
		{
			name: "When creating setup command, it should have dflash flag defaulting to false",
			check: func(t *testing.T) {
				cmd := newProfileSetupCmd()
				f := cmd.Flags().Lookup("dflash")
				if f == nil {
					t.Fatal("--dflash flag not found")
				}
				if f.DefValue != "false" {
					t.Errorf("got default %q, want %q", f.DefValue, "false")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, tt.check)
	}
}
