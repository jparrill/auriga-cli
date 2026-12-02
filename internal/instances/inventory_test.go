package instances

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestObservedProfileIdentity(t *testing.T) {
	tests := []struct {
		name                string
		unitName, unitPID   string
		served, wantProfile string
		duplicate, owned    bool
	}{
		{
			name:     "When a verified unit serves a shared model off its default slot, it should identify the owned profile",
			unitName: "selected", unitPID: "912345", served: "selected-alias", wantProfile: "selected", duplicate: true, owned: true,
		},
		{
			name:   "When two profiles share the observed asset, it should not pick a profile from map order",
			served: "/models/model.gguf", duplicate: true,
		},
		{
			name:     "When the unit reports another PID, it should identify the model without granting ownership",
			unitName: "selected", unitPID: "912346", served: "selected-alias", wantProfile: "selected",
		},
		{
			name:     "When only the port matches, it should not attribute another served model to the profile",
			unitName: "selected", unitPID: "912345", served: "unrelated",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			t.Setenv("HOME", dir)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					_, _ = fmt.Fprintf(w, `{"data":[{"id":%q}]}`, tt.served)
				}
			}))
			t.Cleanup(srv.Close)
			base, err := url.Parse(srv.URL)
			g.Expect(err).NotTo(HaveOccurred())
			port, err := strconv.Atoi(base.Port())
			g.Expect(err).NotTo(HaveOccurred())
			viper.Set("llama_server.host", srv.URL)
			viper.Set("llama_server.gguf_dir", "/models")
			viper.Set("llama_server.slot_2_port", port)
			viper.Set("profiles.selected.model", "model.gguf")
			viper.Set("profiles.selected.flags", []string{"--alias=selected-alias"})
			if tt.duplicate {
				viper.Set("profiles.other.model", "model.gguf")
			}
			g.Expect(os.WriteFile(filepath.Join(dir, "pgrep"), []byte(fmt.Sprintf(
				"#!/bin/sh\nprintf '912345 /bin/llama-server -m /models/model.gguf --port %d\\n'\n", port)), 0700)).To(Succeed())
			if tt.unitName != "" {
				g.Expect(os.WriteFile(filepath.Join(dir, "systemctl"), []byte(fmt.Sprintf(
					"#!/bin/sh\n[ \"$3\" = auriga-llama-server-%d.service ] || exit 1\nprintf 'ActiveState=active\\nDescription=Auriga llama-server (profile: %s)\\nMainPID=%s\\n'\n",
					port, tt.unitName, tt.unitPID)), 0700)).To(Succeed())
			}

			inventory := Observe(t.Context())
			instance, err := inventory.ForSlot(2)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(instance.Profile).To(Equal(tt.wantProfile))
			g.Expect(instance.Owner != nil).To(Equal(tt.owned))
			endpoint, err := instance.ReadyEndpoint()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(endpoint.Model).To(Equal(tt.served))
			if tt.wantProfile == "" {
				_, err = inventory.ForProfile("selected")
				g.Expect(err).To(MatchError(ContainSubstring("no identified inference instance")))
			}
		})
	}
}
