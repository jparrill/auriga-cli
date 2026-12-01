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
	t.Run("When two Strata packs share a private port, it should show only the authenticated live identity", func(t *testing.T) {
		g := NewWithT(t)
		viper.Reset()
		t.Cleanup(viper.Reset)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		}
		procs := checkStrata()
		g.Expect(procs).To(HaveLen(1))
		g.Expect(procs[0].Profile).To(Equal("live"))
		g.Expect(procs[0].Model).To(Equal("live-model"))
		g.Expect(procs[0].Health).To(Equal("healthy"))
		g.Expect(procs[0].Component).To(Equal("strata"))
	})
}
