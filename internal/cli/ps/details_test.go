package ps

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestLlamaDetails(t *testing.T) {
	tests := []struct {
		name, flags, spec, details string
	}{
		{
			name:  "When MTP runs with vision, it should show ordered explicit details",
			flags: "--ctx-size 131072 --cache-type-k q4_0 --mmproj /models/vision.gguf --spec-type draft-mtp",
			spec:  "mtp", details: "ctx:131072 kv:q4_0 vision:true spec:mtp draft:-",
		},
		{
			name:  "When DSpark uses an external drafter, it should show its type and filename",
			flags: "--ctx-size 65536 --cache-type-k q8_0 --spec-type draft-dspark --model-draft /models/dspark-Inkling.gguf",
			spec:  "dspark", details: "ctx:65536 kv:q8_0 vision:false spec:dspark draft:dspark-Inkling.gguf",
		},
		{
			name:  "When DFlash uses equals-form flags, it should preserve its type and filename",
			flags: "--ctx-size=65536 --cache-type-k=q8_0 --spec-type=draft-dflash --model-draft=/models/DFlash.gguf",
			spec:  "dflash", details: "ctx:65536 kv:q8_0 vision:false spec:dflash draft:DFlash.gguf",
		},
		{
			name:  "When no speculative decoding runs, it should not report an inactive configured adapter",
			flags: "--ctx-size 65536", details: "ctx:65536 kv:- vision:false spec:- draft:-",
		},
		{
			name:  "When an untyped external drafter runs, it should not invent a DFlash adapter",
			flags: "--model-draft /models/small.gguf",
			spec:  "draft", details: "ctx:- kv:- vision:false spec:draft draft:small.gguf",
		},
		{
			name:  "When MTP uses an external drafter, it should show the adapter rather than just MTP",
			flags: "--spec-type draft-mtp --model-draft /models/mtp-gemma.gguf",
			spec:  "mtp", details: "ctx:- kv:- vision:false spec:mtp draft:mtp-gemma.gguf",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PATH", home)
			g.Expect(os.WriteFile(filepath.Join(home, "pgrep"), []byte("#!/bin/sh\nprintf '%s\\n' \"$PROCESS_LINE\"\n"), 0700)).To(Succeed())
			g.Expect(os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\nexit 3\n"), 0700)).To(Succeed())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
			g.Expect(err).NotTo(HaveOccurred())
			t.Setenv("PROCESS_LINE", fmt.Sprintf("123 /bin/llama-server -m /models/model.gguf --port %s %s", port, tt.flags))
			viper.Set("llama_server.bin", "/bin/llama-server")
			viper.Set("llama_server.host", srv.URL)
			viper.Set("profiles.original.model", "model.gguf")
			viper.Set("profiles.original.dflash", "inactive.gguf")

			procs := checkLlamaServers()
			g.Expect(procs).To(HaveLen(1))
			g.Expect(procs[0].SpecType).To(Equal(tt.spec))
			g.Expect(procs[0].Extra).To(Equal(tt.details))
		})
	}
}

func TestVLLMDetails(t *testing.T) {
	tests := []struct {
		name, details string
		container     bool
	}{
		{
			name:    "When native vLLM exposes context and KV flags, it should use the shared detail order without guessing vision or speculation",
			details: "ctx:65536 kv:fp8 vision:- spec:- draft:-",
		},
		{
			name:      "When container settings are unknown, it should preserve their positions without inventing values",
			container: true, details: "ctx:- kv:- vision:- spec:- draft:-",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PATH", home)
			g.Expect(os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\nexit 3\n"), 0700)).To(Succeed())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
			g.Expect(err).NotTo(HaveOccurred())
			viper.Set("llama_server.host", srv.URL)
			t.Setenv("PROCESS_LINE", fmt.Sprintf("123 /bin/vllm serve /models/live --port %s --max-model-len=65536 --kv-cache-dtype fp8", port))
			g.Expect(os.WriteFile(filepath.Join(home, "ps"), []byte("#!/bin/sh\nprintf '%s\\n' \"$PROCESS_LINE\"\n"), 0700)).To(Succeed())
			var procs []processInfo
			if tt.container {
				viper.Set("vllm.container_prefix", "test-vllm")
				t.Setenv("CONTAINER_NAME", "test-vllm-"+port)
				g.Expect(os.WriteFile(filepath.Join(home, "podman"), []byte("#!/bin/sh\ncase \"$1\" in\nps) printf '%s\\n' \"$CONTAINER_NAME\" ;;\ninspect) printf '123\\n' ;;\nesac\n"), 0700)).To(Succeed())
				procs = checkVLLMContainers()
			} else {
				viper.Set("profiles.live.model_dir", "/models/live")
				viper.Set("profiles.live.ctx_size", 131072)
				procs = checkVLLMNative()
			}
			g.Expect(procs).To(HaveLen(1))
			g.Expect(procs[0].Extra).To(Equal(tt.details))
		})
	}
}
