package ps

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/jparrill/auriga-cli/internal/strata"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestStrataDiscovery(t *testing.T) {
	tests := []struct {
		name        string
		defaultPort bool
		llama       bool
		managed     bool
	}{
		{name: "When two Strata packs share a private port, it should show only the authenticated live identity"},
		{name: "When Strata uses its type-derived slot, it should discover the authenticated live identity", defaultPort: true},
		{name: "When llama-server occupies a shared slot, it should not report it as Strata", llama: true},
		{name: "When managed Strata runs MTP and vision, it should use the same detail order and format as llama-server", managed: true},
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
			if tt.managed {
				home := os.Getenv("HOME")
				t.Setenv("PATH", home)
				g.Expect(os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0700)).To(Succeed())
				state := filepath.Join(home, ".local", "state", "auriga", "strata")
				g.Expect(os.MkdirAll(state, 0700)).To(Succeed())
				g.Expect(os.WriteFile(filepath.Join(state, portString+".profile"), []byte("live"), 0600)).To(Succeed())
				saved, err := json.Marshal(strata.Runtime{
					Name: "live", Host: host, Port: port, Context: 131072,
					Config: map[string]any{
						"model_name": "live-model", "api_key": "private",
						"args":   []string{"--kv", "q4_0", "--spec", "4"},
						"vision": map[string]any{},
					},
				})
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(os.WriteFile(filepath.Join(state, portString+"-live.runtime.json"), saved, 0600)).To(Succeed())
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
			if tt.managed {
				g.Expect(procs[0].SpecType).To(Equal("mtp"))
				g.Expect(procs[0].Extra).To(Equal("ctx:131072 kv:q4_0 vision:true spec:mtp draft:-"))
			}
		})
	}
}
