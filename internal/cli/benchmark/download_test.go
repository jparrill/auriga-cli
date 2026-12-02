package benchmark

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jparrill/auriga-cli/internal/benchmark"
	"github.com/jparrill/auriga-cli/internal/config"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestBenchmarkDownloadPublishesWholeSuite(t *testing.T) {
	tests := []struct {
		name        string
		dryRun      bool
		empty       bool
		wantInstall bool
	}{
		{name: "When a dataset downloads, it should install a parseable suite and register it", wantInstall: true},
		{name: "When the server returns no dataset, it should leave no installed or registered suite", empty: true},
		{name: "When dry running, it should leave no installed or registered suite", dryRun: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			beforeDryRun, beforeYes := config.DryRun, config.Yes
			config.DryRun, config.Yes = tt.dryRun, true
			t.Cleanup(func() { config.DryRun, config.Yes = beforeDryRun, beforeYes })
			dir := t.TempDir()
			suites := filepath.Join(dir, "suites")
			registry := filepath.Join(dir, "registry.yaml")
			viper.Set("benchmark.suites_dir", suites)
			viper.Set("benchmark.registry", registry)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if !tt.empty {
					_, _ = fmt.Fprintln(w, `{"task_id":"addition","prompt":"1 + 1","test":"#### 2"}`)
				}
			}))
			t.Cleanup(server.Close)
			cmd := newBenchmarkDownloadCmd()
			cmd.SetArgs([]string{"addition", "--url", server.URL, "--format", "gsm8k", "--description", "Addition: first example"})
			err := cmd.Execute()
			if tt.empty {
				g.Expect(err).To(MatchError(ContainSubstring("empty dataset")))
			} else {
				g.Expect(err).NotTo(HaveOccurred())
			}
			if !tt.wantInstall {
				_, err := os.Stat(filepath.Join(suites, "addition"))
				g.Expect(err).To(MatchError(os.ErrNotExist))
				_, err = os.Stat(registry)
				g.Expect(err).To(MatchError(os.ErrNotExist))
				return
			}
			suite, err := benchmark.LoadSuite("addition")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(suite.Description).To(Equal("Addition: first example"))
			registered, err := benchmark.LoadRegistry()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(registered).To(HaveKey("addition"))
		})
	}
}
