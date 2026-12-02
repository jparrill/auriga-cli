package lifecycle

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/ui"
	. "github.com/onsi/gomega"
)

func TestPersistentLaunchFailureStages(t *testing.T) {
	tests := []struct {
		name, failure, wantError string
		wantCalls                string
	}{
		{"When unit installation fails, it should not start a service", "daemon-reload", "install unit", "daemon-reload"},
		{"When systemd cannot start the unit, it should stop and disable the candidate", "start", "start unit", "daemon-reload start stop disable"},
		{"When enablement fails after readiness, it should stop and disable the candidate", "enable", "set unit enablement", "daemon-reload start enable stop disable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			ui.InitLogger(false)
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("PATH", dir)
			t.Setenv("STAGE_FAILURE", tt.failure)
			log := filepath.Join(dir, "calls")
			t.Setenv("CALL_LOG", log)
			g.Expect(os.WriteFile(filepath.Join(dir, "systemctl"), []byte(`#!/bin/sh
printf '%s\n' "$2" >> "$CALL_LOG"
test "$2" != "$STAGE_FAILURE"
`), 0700)).To(Succeed())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"data":[{"id":"candidate"}]}`)
			}))
			t.Cleanup(srv.Close)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			port := listener.Addr().(*net.TCPAddr).Port
			g.Expect(listener.Close()).To(Succeed())
			launch := DirectLaunch{
				Profile: "candidate", Port: port, Binary: "/opt/vllm", Persistent: true, UnitEnabled: true,
				Endpoint: inference.Endpoint{URL: srv.URL, Backend: "vllm"}, Timeout: 2 * time.Second,
				MatchesModel: func(model string) bool { return model == "candidate" },
			}
			g.Expect(launch.Start(t.Context())).To(MatchError(ContainSubstring(tt.wantError)))
			calls, err := os.ReadFile(log)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(strings.Join(strings.Fields(string(calls)), " ")).To(Equal(tt.wantCalls))
		})
	}
}
