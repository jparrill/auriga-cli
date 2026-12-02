package profile

import (
	"context"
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

func TestBackendSlots(t *testing.T) {
	tests := []struct {
		name, backend string
		slot          int
		fail          bool
	}{
		{name: "When Strata has no slot, it should require one like other backends", backend: "strata", fail: true},
		{name: "When Strata is given slot 1, it should accept it", backend: "strata", slot: 1},
		{name: "When Strata is given slot 2, it should accept it", backend: "strata", slot: 2},
		{name: "When Strata is given a third slot, it should reject it", backend: "strata", slot: 3, fail: true},
		{name: "When llama-server has no slot, it should retain the slot requirement", fail: true},
		{name: "When llama-server has a slot, it should accept it", slot: 1},
		{name: "When vLLM has no slot, it should retain the slot requirement", backend: "vllm", fail: true},
		{name: "When vLLM has a slot, it should accept it", backend: "vllm", slot: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.Set("profiles.test.backend", tt.backend)
			err := validateSlot(tt.slot)
			if tt.fail {
				g.Expect(err).To(HaveOccurred())
			} else {
				g.Expect(err).NotTo(HaveOccurred())
			}
		})
	}
}

func TestStrataSwitchRollback(t *testing.T) {
	t.Run("When a replacement fails after defaults change, it should restore the saved launch and credentials", func(t *testing.T) {
		g := NewWithT(t)
		viper.Reset()
		t.Cleanup(viper.Reset)
		home := t.TempDir()
		t.Setenv("HOME", home)
		bin := t.TempDir()
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("FAIL_ONCE", filepath.Join(home, "fail"))
		g.Expect(os.WriteFile(filepath.Join(bin, "systemctl"), []byte(`#!/bin/sh
if [ "$2" = start ] && [ -f "$FAIL_ONCE" ]; then
  rm "$FAIL_ONCE"
  exit 1
fi
`), 0700)).To(Succeed())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer original-key" {
				w.WriteHeader(401)
				return
			}
			if r.URL.Path == "/health" {
				_, _ = fmt.Fprint(w, `{"loaded":true,"model":"original"}`)
			} else {
				_, _ = fmt.Fprint(w, `{"data":[{"id":"original","status":{"value":"loaded"}}]}`)
			}
		}))
		defer srv.Close()
		host, portString, err := net.SplitHostPort(srv.Listener.Addr().String())
		g.Expect(err).NotTo(HaveOccurred())
		port, err := strconv.Atoi(portString)
		g.Expect(err).NotTo(HaveOccurred())
		old := strata.Runtime{Name: "original", Port: port, Host: host, Python: "/original/python",
			Server: "/original/server.py", ModelDir: "/original/pack", Context: 65536,
			Config: map[string]any{"api_key": "original-key", "model_name": "original", "parallel": float64(1)}}
		g.Expect(strata.Start(t.Context(), old, true, func(context.Context) error { return nil })).To(Succeed())
		// The original profile is deliberately absent: rollback cannot resolve it again.
		pack := filepath.Join(home, "pack")
		g.Expect(os.MkdirAll(filepath.Join(pack, "tokenizer"), 0700)).To(Succeed())
		files := map[string]string{"model.json": `{"model_name":"replacement","context":131072}`,
			"dense.bin": "dense", "experts.bin": "experts", "index.txt": "index",
			"model-skeleton.gguf": "skeleton", "tokenizer/tokenizer.json": "{}"}
		inventory := strata.Inventory{Revision: "1111111111111111111111111111111111111111", Files: map[string]int64{}}
		for name, content := range files {
			g.Expect(os.WriteFile(filepath.Join(pack, name), []byte(content), 0600)).To(Succeed())
			inventory.Files[name] = int64(len(content))
		}
		data, err := json.Marshal(inventory)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(os.WriteFile(filepath.Join(home, "inventory.json"), data, 0600)).To(Succeed())
		for _, name := range []string{"python", "server.py", "engine", "key"} {
			g.Expect(os.WriteFile(filepath.Join(home, name), []byte("replacement"), 0600)).To(Succeed())
		}
		data, err = json.Marshal(map[string]any{"host": host, "model_name": "replacement", "cwd": pack,
			"exe": filepath.Join(home, "engine"), "args": []string{"--max-context", "131072"}})
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(os.WriteFile(filepath.Join(home, "runtime.json"), data, 0600)).To(Succeed())
		viper.Set("strata.python", filepath.Join(home, "python"))
		viper.Set("strata.server", filepath.Join(home, "server.py"))
		viper.Set("llama_server.slot_2_port", port)
		viper.Set("profiles.replacement", map[string]any{"backend": "strata", "port": port, "model_dir": pack,
			"runtime_config": filepath.Join(home, "runtime.json"), "api_key_file": filepath.Join(home, "key"),
			"inventory_file": filepath.Join(home, "inventory.json")})
		g.Expect(os.WriteFile(os.Getenv("FAIL_ONCE"), nil, 0600)).To(Succeed())
		g.Expect(runStrata("replacement", 0, 2, true, false, false, true, false)).To(MatchError(ContainSubstring("rollback to original: <nil>")))
		g.Expect(strata.ActiveProfile(port)).To(Equal("original"))
		restored, err := strata.Previous("original", port)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(restored).To(Equal(old))
	})
}

func TestStopStrataOwnership(t *testing.T) {
	t.Run("When two packs share a port, it should refuse to stop the other active profile", func(t *testing.T) {
		g := NewWithT(t)
		viper.Reset()
		t.Cleanup(viper.Reset)
		home := t.TempDir()
		t.Setenv("HOME", home)
		bin := t.TempDir()
		log := filepath.Join(home, "calls")
		t.Setenv("CALL_LOG", log)
		g.Expect(os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CALL_LOG\"\n"), 0700)).To(Succeed())
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, `{"data":[{"id":"other-model","status":{"value":"loaded"}}]}`)
		}))
		defer srv.Close()
		host, portString, err := net.SplitHostPort(srv.Listener.Addr().String())
		g.Expect(err).NotTo(HaveOccurred())
		port, err := strconv.Atoi(portString)
		g.Expect(err).NotTo(HaveOccurred())
		runtime := filepath.Join(home, "runtime.json")
		key := filepath.Join(home, "key")
		g.Expect(os.WriteFile(runtime, []byte(fmt.Sprintf(`{"host":%q,"model_name":"expected"}`, host)), 0600)).To(Succeed())
		g.Expect(os.WriteFile(key, []byte("private"), 0600)).To(Succeed())
		viper.Set("profiles.test", map[string]any{"backend": "strata", "port": port, "runtime_config": runtime, "api_key_file": key})
		g.Expect(stopStrataProfile("test")).To(MatchError(ContainSubstring("refusing")))
		calls, err := os.ReadFile(log)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(string(calls)).NotTo(ContainSubstring("--user stop"))
	})
}

func TestStopSavedStrata(t *testing.T) {
	tests := []struct {
		name   string
		status int
		model  string
		refuse bool
	}{
		{name: "When a managed engine is unhealthy and defaults are gone, it should still stop its cgroup", status: 503},
		{name: "When a managed endpoint serves a different model, it should refuse to stop it", model: "other", refuse: true},
		{name: "When a managed endpoint matches its saved identity, it should stop its cgroup", model: "expected"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			bin := t.TempDir()
			log := filepath.Join(home, "calls")
			t.Setenv("CALL_LOG", log)
			g.Expect(os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CALL_LOG\"\n"), 0700)).To(Succeed())
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer saved-key" {
					t.Error("stop did not use the saved credentials")
				}
				if tt.status != 0 {
					w.WriteHeader(tt.status)
					return
				}
				_, _ = fmt.Fprintf(w, `{"data":[{"id":%q,"status":{"value":"loaded"}}]}`, tt.model)
			}))
			defer srv.Close()
			host, portString, err := net.SplitHostPort(srv.Listener.Addr().String())
			g.Expect(err).NotTo(HaveOccurred())
			port, err := strconv.Atoi(portString)
			g.Expect(err).NotTo(HaveOccurred())
			r := strata.Runtime{Name: "test", Host: host, Port: port, ModelDir: "/pack",
				Config: map[string]any{"api_key": "saved-key", "model_name": "expected"}}
			g.Expect(strata.Start(t.Context(), r, false, func(context.Context) error { return nil })).To(Succeed())
			// A MoE profile started on slot 1 must still stop by name.
			viper.Set("llama_server.slot_1_port", port)
			viper.Set("llama_server.slot_2_port", 9101)
			viper.Set("profiles.test", map[string]any{"backend": "strata", "type": "moe"})
			g.Expect(strata.ProfilePort("test")).To(Equal(port))
			g.Expect(RunProfileSwitch("llama", SwitchOpts{Slot: 1, Quiet: true})).To(MatchError(ContainSubstring("stop it explicitly")))
			before, readErr := os.ReadFile(log)
			g.Expect(readErr).NotTo(HaveOccurred())
			g.Expect(string(before)).NotTo(ContainSubstring("--user stop"))
			err = stopStrataProfile("test")
			calls, readErr := os.ReadFile(log)
			g.Expect(readErr).NotTo(HaveOccurred())
			if tt.refuse {
				g.Expect(err).To(MatchError(ContainSubstring("refusing")))
				g.Expect(string(calls)).NotTo(ContainSubstring("--user stop"))
			} else {
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(calls)).To(ContainSubstring("--user stop"))
			}
		})
	}
}
