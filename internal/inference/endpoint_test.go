package inference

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
	"time"

	"github.com/jparrill/auriga-cli/internal/strata"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestLoadedLoRAs(t *testing.T) {
	tests := []struct {
		name, body string
		status     int
		wantErr    string
	}{
		{
			name: "When the server lists adapters, it should keep their IDs and default scales",
			body: `[{"id":0,"path":"/models/coder.gguf","scale":0},{"id":1,"path":"/models/review.gguf","scale":0.75}]`,
		},
		{
			name: "When the server confirms the list is empty, it should report no adapters",
			body: `[]`,
		},
		{
			name:   "When a runtime does not expose adapters, it should report the probe failure",
			status: http.StatusNotFound, wantErr: "HTTP 404",
		},
		{
			name: "When a runtime responds without a list, it should not report an empty list",
			body: `null`, wantErr: "expected a list",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/lora-adapters" {
					http.NotFound(w, r)
					return
				}
				if tt.status != 0 {
					w.WriteHeader(tt.status)
				}
				_, _ = fmt.Fprint(w, tt.body)
			}))
			defer server.Close()
			got, err := (Endpoint{URL: server.URL}).LoadedLoRAs(t.Context())
			if tt.wantErr != "" {
				g.Expect(err).To(MatchError(ContainSubstring(tt.wantErr)))
				g.Expect(got).To(BeNil())
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			if tt.body == "[]" {
				g.Expect(got).NotTo(BeNil())
				g.Expect(got).To(BeEmpty())
				return
			}
			zeroID, oneID, zeroScale, reviewScale := 0, 1, 0.0, 0.75
			g.Expect(got).To(Equal([]LoRAAdapter{
				{ID: &zeroID, Path: "/models/coder.gguf", Scale: &zeroScale},
				{ID: &oneID, Path: "/models/review.gguf", Scale: &reviewScale},
			}))
		})
	}
}

func TestStrataEndpoint(t *testing.T) {
	tests := []struct {
		name, health, models string
		status               int
		want                 string
	}{
		{name: "When Strata is loaded with the expected identity, it should authenticate discovery and generation", health: `{"loaded":true,"model":"edge0"}`, models: `{"data":[{"id":"edge0","status":{"value":"loaded"}}]}`},
		{name: "When health is HTTP 200 but unloaded, it should reject readiness", health: `{"loaded":false,"model":"edge0"}`, want: "not loaded"},
		{name: "When another pack is running, it should reject readiness", health: `{"loaded":true,"model":"other"}`, want: "expected"},
		{name: "When the API advertises another model, it should reject readiness", health: `{"loaded":true,"model":"edge0"}`, models: `{"data":[{"id":"other","status":{"value":"loaded"}}]}`, want: "mismatch"},
		{name: "When the API model is still loading, it should reject readiness", health: `{"loaded":true,"model":"edge0"}`, models: `{"data":[{"id":"edge0","status":{"value":"loading"}}]}`, want: "not loaded"},
		{name: "When authentication fails, it should report HTTP failure without leaking the key", status: 401, want: "401"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-secret" {
					w.WriteHeader(401)
					return
				}
				if tt.status != 0 {
					w.WriteHeader(tt.status)
					return
				}
				switch r.URL.Path {
				case "/health":
					_, _ = fmt.Fprint(w, tt.health)
				case "/v1/models":
					_, _ = fmt.Fprint(w, tt.models)
				case "/v1/chat/completions":
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					g.Expect(payload).To(HaveKeyWithValue("model", "edge0"))
					g.Expect(payload).To(HaveKeyWithValue("reasoning_effort", "none"))
					g.Expect(payload).NotTo(HaveKey("chat_template_kwargs"))
					_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"42"}}]}`)
				}
			}))
			defer srv.Close()
			host, portString, err := net.SplitHostPort(srv.Listener.Addr().String())
			g.Expect(err).NotTo(HaveOccurred())
			port, err := strconv.Atoi(portString)
			g.Expect(err).NotTo(HaveOccurred())
			dir := t.TempDir()
			runtime := filepath.Join(dir, "runtime.json")
			key := filepath.Join(dir, "key")
			data, err := json.Marshal(map[string]string{"host": host, "model_name": "edge0"})
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(os.WriteFile(runtime, data, 0600)).To(Succeed())
			g.Expect(os.WriteFile(key, []byte("test-secret\n"), 0600)).To(Succeed())
			viper.Set("llama_server.host", "http://wrong-host:8090")
			viper.Set("profiles.edge", map[string]any{"backend": "strata", "port": port, "runtime_config": runtime, "api_key_file": key})
			e, err := ForProfile("edge", 0)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(e.URL).To(Equal(srv.URL))
			err = e.Ready(t.Context())
			if tt.want != "" {
				g.Expect(err).To(MatchError(ContainSubstring(tt.want)))
				g.Expect(err.Error()).NotTo(ContainSubstring("test-secret"))
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			resp, err := e.Request(t.Context(), "POST", "/v1/chat/completions", e.ChatPayload("6*7?", 32, 0, false))
			g.Expect(err).NotTo(HaveOccurred())
			_ = resp.Body.Close()
			g.Expect(e.ChatPayload("think", 32, 0, true)).To(HaveKeyWithValue("reasoning_effort", "high"))
		})
	}
}

func TestExistingBackends(t *testing.T) {
	for _, backend := range []string{"llama-server", "vllm"} {
		t.Run("When "+backend+" is selected, it should preserve host port and request format", func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.Set("llama_server.host", "http://127.0.0.1:8090")
			viper.Set("profiles.test.backend", backend)
			e, err := ForProfile("test", 8091)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(e.URL).To(Equal("http://127.0.0.1:8091"))
			g.Expect(e.key).To(BeEmpty())
			e.Model = "served-model"
			payload := e.ChatPayload("hello", 64, 0, false)
			g.Expect(payload).To(HaveKeyWithValue("model", "served-model"))
			g.Expect(payload).NotTo(HaveKey("reasoning_effort"))
			g.Expect(payload).To(HaveKeyWithValue("chat_template_kwargs", map[string]bool{"enable_thinking": false}))
		})
	}
}

func TestWaitCancellation(t *testing.T) {
	t.Run("When readiness never succeeds, it should obey cancellation", func(t *testing.T) {
		g := NewWithT(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
		defer srv.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		g.Expect((Endpoint{URL: srv.URL}).Wait(ctx)).To(MatchError(ContainSubstring("deadline")))
	})
}

func TestInferenceErrors(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{name: "When the engine reports a failure, it should include a useful error without exposing credentials",
			body: `{"error":{"message":"load failed for private-key"}}`, want: "load failed for [redacted]"},
		{name: "When the error body is not JSON, it should report HTTP status without echoing raw data",
			body: "private-key and internal diagnostics", want: "HTTP 500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(500)
				_, _ = fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()
			e := Endpoint{URL: srv.URL, key: "private-key"}
			_, err := e.Request(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
			g.Expect(err).To(MatchError(ContainSubstring(tt.want)))
			g.Expect(err.Error()).NotTo(ContainSubstring("private-key"))
		})
	}
}

func TestSavedEndpoint(t *testing.T) {
	t.Run("When profile defaults change during a managed launch, it should keep the running identity and credentials", func(t *testing.T) {
		g := NewWithT(t)
		viper.Reset()
		t.Cleanup(viper.Reset)
		home := t.TempDir()
		t.Setenv("HOME", home)
		bin := t.TempDir()
		g.Expect(os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0700)).To(Succeed())
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		r := strata.Runtime{Name: "edge", Host: "100.77.65.108", Port: 8090, ModelDir: "/pack",
			Config: map[string]any{"api_key": "original-key", "model_name": "original"}}
		g.Expect(strata.Start(t.Context(), r, false, func(context.Context) error { return nil })).To(Succeed())
		viper.Set("profiles.edge", map[string]any{"backend": "strata", "type": "moe",
			"runtime_config": "/missing/runtime.json", "api_key_file": "/missing/key"})
		e, err := ForProfile("edge", 0)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(e.Model).To(Equal("original"))
		g.Expect(e.key).To(Equal("original-key"))
		g.Expect(e.URL).To(Equal("http://100.77.65.108:8090"))
		discovered, err := ForPort(8090)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(discovered).To(Equal(e))
	})
}

func TestSharedSlotDiscovery(t *testing.T) {
	tests := []struct {
		name, model string
		protected   bool
		wantBackend string
	}{
		{name: "When Strata occupies slot 2, it should discover it with authentication", model: "edge0", protected: true, wantBackend: "strata"},
		{name: "When llama-server occupies the Strata default slot, it should still discover the active backend", model: "gemma", wantBackend: "llama-server"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Setenv("HOME", t.TempDir())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.protected && r.Header.Get("Authorization") != "Bearer private" {
					w.WriteHeader(401)
					return
				}
				_, _ = fmt.Fprintf(w, `{"data":[{"id":%q,"status":{"value":"loaded"}}]}`, tt.model)
			}))
			defer srv.Close()
			host, portString, err := net.SplitHostPort(srv.Listener.Addr().String())
			g.Expect(err).NotTo(HaveOccurred())
			port, err := strconv.Atoi(portString)
			g.Expect(err).NotTo(HaveOccurred())
			dir := t.TempDir()
			runtime := filepath.Join(dir, "runtime.json")
			key := filepath.Join(dir, "key")
			data, err := json.Marshal(map[string]string{"host": host, "model_name": "edge0"})
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(os.WriteFile(runtime, data, 0600)).To(Succeed())
			g.Expect(os.WriteFile(key, []byte("private"), 0600)).To(Succeed())
			viper.Set("llama_server.host", srv.URL)
			viper.Set("llama_server.slot_2_port", port)
			viper.Set("profiles.edge", map[string]any{"backend": "strata", "type": "moe", "runtime_config": runtime, "api_key_file": key})
			profile, err := ForProfile("edge", 0)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(profile.URL).To(Equal(srv.URL))
			e, err := ForPort(port)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(e.Backend).To(Equal(tt.wantBackend))
			model, err := e.RunningModel(t.Context())
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(model).To(Equal(tt.model))
		})
	}
}
