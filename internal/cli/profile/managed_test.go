package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/lifecycle"
	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestRecoveryKeepsAdequateReadinessBudget(t *testing.T) {
	tests := []struct {
		name       string
		configured int
		want       time.Duration
	}{
		{"When the replacement timeout is short, it should still allow the old model to load", 3, 120 * time.Second},
		{"When the configured timeout is longer, it should preserve that budget", 300, 300 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PATH", home)
			dir := filepath.Join(home, ".config", "systemd", "user")
			g.Expect(os.MkdirAll(dir, 0700)).To(Succeed())
			g.Expect(os.WriteFile(filepath.Join(dir, "auriga-llama-server-8090.service"),
				fmt.Appendf(nil, "Description=Auriga llama-server (profile: previous)\n"), 0600)).To(Succeed())
			viper.Set("llama_server.health_timeout", tt.configured)
			env := managedEnvironment{profiles: []profilecatalog.Profile{{Name: "previous", Backend: "llama-server"}}}
			launch, err := env.Recovery(t.Context(), instances.Instance{
				Profile: "previous", Backend: "llama-server", Port: 8090, Owner: &instances.Owner{Unit: "auriga-llama-server-8090.service"},
			})
			g.Expect(err).NotTo(HaveOccurred())
			direct, ok := launch.(lifecycle.DirectLaunch)
			g.Expect(ok).To(BeTrue())
			g.Expect(direct.Timeout).To(Equal(tt.want))
		})
	}
}
