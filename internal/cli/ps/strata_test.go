package ps

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestStrataDiscovery(t *testing.T) {
	tests := []struct {
		name        string
		defaultPort bool
		llama       bool
	}{
		{name: "When two Strata packs share a private port, it should show only the authenticated live identity"},
		{name: "When Strata uses its type-derived slot, it should discover the authenticated live identity", defaultPort: true},
		{name: "When llama-server occupies a shared slot, it should not report it as Strata", llama: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Setenv("HOME", t.TempDir())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.llama {
					_, _ = fmt.Fprint(w, `{"data":[{"id":"gemma"}]}`)
					return
				}
				if r.Header.Get("Authorization") != "Bearer private" {
					w.WriteHeader(401)
					return
				}
				if r.URL.Path == "/health" {
					_, _ = fmt.Fprint(w, `{"loaded":true,"model":"live-model"}`)
					return
				}
				_, _ = fmt.Fprint(w, `{"data":[{"id":"live-model","status":{"value":"loaded"}}]}`)
			}))
			defer srv.Close()
			host, portString, err := net.SplitHostPort(srv.Listener.Addr().String())
			g.Expect(err).NotTo(HaveOccurred())
			port, err := strconv.Atoi(portString)
			g.Expect(err).NotTo(HaveOccurred())
			viper.Set("llama_server.host", srv.URL)
			viper.Set("llama_server.slot_2_port", port)
			dir := t.TempDir()
			key := filepath.Join(dir, "key")
			g.Expect(os.WriteFile(key, []byte("private"), 0600)).To(Succeed())
			for _, name := range []string{"live", "idle"} {
				model := "idle-model"
				if name == "live" {
					model = "live-model"
				}
				runtime := filepath.Join(dir, name+".json")
				profileKey := key
				if name == "idle" {
					profileKey = filepath.Join(dir, "idle-key")
					g.Expect(os.WriteFile(profileKey, []byte("wrong-key"), 0600)).To(Succeed())
				}
				g.Expect(os.WriteFile(runtime, []byte(fmt.Sprintf(`{"host":%q,"model_name":%q}`, host, model)), 0600)).To(Succeed())
				viper.Set("profiles."+name, map[string]any{"backend": "strata", "port": port, "runtime_config": runtime, "api_key_file": profileKey})
				if tt.defaultPort {
					viper.Set("profiles."+name+".port", 0)
					viper.Set("profiles."+name+".type", "moe")
				}
			}
			procs := checkStrata()
			if tt.llama {
				g.Expect(procs).To(BeEmpty())
				return
			}
			g.Expect(procs).To(HaveLen(1))
			g.Expect(procs[0].Profile).To(Equal("live"))
			g.Expect(procs[0].Model).To(Equal("live-model"))
			g.Expect(procs[0].Health).To(Equal("healthy"))
			g.Expect(procs[0].Component).To(Equal("strata"))
		})
	}
}
