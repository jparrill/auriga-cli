package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/ui"
	. "github.com/onsi/gomega"
)

func TestDaemonCancellationReapsCandidate(t *testing.T) {
	t.Run("When a daemon launch is cancelled before readiness, it should reap the candidate", func(t *testing.T) {
		g := NewWithT(t)
		dir := t.TempDir()
		t.Setenv("TMPDIR", dir)
		pidPath := filepath.Join(dir, "candidate.pid")
		executable := filepath.Join(dir, "candidate")
		g.Expect(os.WriteFile(executable, []byte(`#!/bin/sh
printf '%s\n' "$$" > "$1"
exec /bin/sleep 120
`), 0700)).To(Succeed())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		t.Cleanup(srv.Close)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		g.Expect(err).NotTo(HaveOccurred())
		port := listener.Addr().(*net.TCPAddr).Port
		g.Expect(listener.Close()).To(Succeed())
		launch := DirectLaunch{Binary: executable, Args: []string{pidPath}, Port: port,
			Endpoint: inference.Endpoint{URL: srv.URL, Backend: "llama-server"}, Timeout: 5 * time.Second}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- launch.Start(ctx) }()
		var pid int
		g.Eventually(func() error {
			data, err := os.ReadFile(pidPath)
			if err != nil {
				return err
			}
			pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
			return err
		}).Should(Succeed())
		cancel()
		g.Eventually(result).Should(Receive(MatchError(context.Canceled)))
		g.Expect(errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)).To(BeTrue())
	})
}

func TestPersistentLaunchFailureStages(t *testing.T) {
	tests := []struct {
		name, failure, wantError string
		wantCalls                string
		adapter, reported        string
	}{
		{name: "When unit installation fails, it should not start a service",
			failure: "daemon-reload", wantError: "install unit", wantCalls: "daemon-reload"},
		{name: "When systemd cannot start the unit, it should stop and disable the candidate",
			failure: "start", wantError: "start unit", wantCalls: "daemon-reload start stop disable"},
		{name: "When enablement fails after readiness, it should stop and disable the candidate",
			failure: "enable", wantError: "set unit enablement", wantCalls: "daemon-reload start enable stop disable"},
		{name: "When the server reports a different adapter with the same filename, it should stop and disable the candidate",
			adapter: "/models/adapted.gguf", reported: "/wrong/adapted.gguf", wantError: "expected LoRA adapter", wantCalls: "daemon-reload start stop disable"},
		{name: "When the server reports the requested adapter, it should enable the service",
			adapter: "/models/adapted.gguf", reported: "/models/adapted.gguf", wantCalls: "daemon-reload start enable"},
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
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/lora-adapters" {
					_, _ = fmt.Fprintf(w, `[{"path":%q,"scale":0}]`, tt.reported)
					return
				}
				_, _ = fmt.Fprint(w, `{"data":[{"id":"candidate"}]}`)
			}))
			t.Cleanup(srv.Close)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			port := listener.Addr().(*net.TCPAddr).Port
			g.Expect(listener.Close()).To(Succeed())
			launch := DirectLaunch{
				Profile: "candidate", Port: port, Binary: "/opt/vllm", Persistent: true, UnitEnabled: true,
				Endpoint: inference.Endpoint{URL: srv.URL, Backend: "llama-server", RequiredLoRA: tt.adapter}, Timeout: 2 * time.Second,
				MatchesModel: func(model string) bool { return model == "candidate" },
			}
			err = launch.Start(t.Context())
			if tt.wantError == "" {
				g.Expect(err).NotTo(HaveOccurred())
			} else {
				g.Expect(err).To(MatchError(ContainSubstring(tt.wantError)))
			}
			calls, err := os.ReadFile(log)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(strings.Join(strings.Fields(string(calls)), " ")).To(Equal(tt.wantCalls))
		})
	}
}
