package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/systemd"
	"github.com/jparrill/auriga-cli/internal/ui"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestForceSwitch(t *testing.T) {
	ui.InitLogger(false)
	tests := []struct {
		name, source, target                            string
		stopFails, missing, missingBinary, binaryOnPath bool
	}{
		{name: "When forced from Strata to llama-server, it should stop the selected service before starting", source: "strata"},
		{name: "When forced from Strata to vLLM, it should stop the selected service before starting", source: "strata", target: "vllm"},
		{name: "When the vLLM launcher is on PATH, it should resolve it before stopping the selected service", source: "strata", target: "vllm", binaryOnPath: true},
		{name: "When forced from llama-server to vLLM, it should stop the selected service before starting", target: "vllm"},
		{name: "When forced from llama-server to Strata, it should stop the selected service before starting", target: "strata"},
		{name: "When forced from vLLM to Strata, it should stop the selected service before starting", source: "vllm", target: "strata"},
		{name: "When forced from Strata without rollback state, it should still replace its managed service", source: "strata", target: "strata"},
		{name: "When a forced service stop fails, it should not start the replacement", source: "strata", stopFails: true},
		{name: "When a llama-server service refuses to stop, it should not start Strata", target: "strata", stopFails: true},
		{name: "When forced with missing model files, it should leave the running service alone", source: "strata", missing: true},
		{name: "When forced with a missing vLLM binary, it should leave the running service alone", source: "strata", target: "vllm", missingBinary: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			port := listener.Addr().(*net.TCPAddr).Port
			g.Expect(listener.Close()).To(Succeed())
			unit := systemd.UnitNameForPort(port)
			if tt.source == "strata" {
				unit = strata.Unit(port)
			}
			t.Setenv("ACTIVE_UNIT", unit)
			t.Setenv("STOP_FAILS", strconv.FormatBool(tt.stopFails))
			t.Setenv("CALL_LOG", filepath.Join(home, "calls"))
			t.Setenv("STOPPED", filepath.Join(home, "stopped"))
			t.Setenv("STARTED", filepath.Join(home, "started"))
			t.Setenv("TARGET_UNIT", strata.Unit(port))
			t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
			g.Expect(os.WriteFile(filepath.Join(home, "systemctl"), []byte(`#!/bin/sh
printf '%s\n' "$*" >> "$CALL_LOG"
case "$2" in
is-active)
  for arg do last="$arg"; done
  if [ "$last" = "$TARGET_UNIT" ] && [ -f "$STARTED" ]; then echo active; exit 0; fi
  if [ "$last" = "$ACTIVE_UNIT" ] && [ ! -f "$STOPPED" ]; then echo active; exit 0; fi
  exit 3 ;;
stop)
  [ "$3" = "$ACTIVE_UNIT" ] || exit 1
  [ "$STOP_FAILS" = false ] || exit 1
  touch "$STOPPED" ;;
start) touch "$STARTED" ;;
esac
`), 0700)).To(Succeed())
			g.Expect(os.WriteFile(filepath.Join(home, "podman"), []byte("#!/bin/sh\nexit 1\n"), 0700)).To(Succeed())
			binary := filepath.Join(home, "llama-server")
			if !tt.missingBinary {
				g.Expect(os.WriteFile(binary, []byte("#!/bin/sh\nprintf 'replacement %s\\n' \"$*\" >> \"$CALL_LOG\"\ntouch \"$STARTED\"\n"), 0700)).To(Succeed())
			}
			startTestEndpoint(t, port, os.Getenv("STARTED"))
			model := filepath.Join(home, "model.gguf")
			if !tt.missing {
				g.Expect(os.WriteFile(model, []byte("model"), 0600)).To(Succeed())
			}
			viper.Set("llama_server.bin", binary)
			viper.Set("llama_server.host", "http://127.0.0.1:8090")
			viper.Set("llama_server.gguf_dir", home)
			viper.Set("llama_server.slot_1_port", port)
			viper.Set("llama_server.health_timeout", 3)
			viper.Set("profiles.replacement", map[string]any{"backend": tt.target, "model": "model.gguf"})
			if tt.target == "vllm" {
				viper.Set("profiles.replacement.model_dir", home)
				viper.Set("vllm.bin", binary)
				if tt.binaryOnPath {
					viper.Set("vllm.bin", filepath.Base(binary))
				}
			}
			if tt.target == "strata" {
				configureTestStrata(t, home, port)
			}
			g.Expect(os.Remove(pidFileForPort(port))).To(SatisfyAny(Succeed(), MatchError(os.ErrNotExist)))
			t.Cleanup(func() {
				_ = os.Remove(pidFileForPort(port))
				llamaserver.RemoveActiveProfile(port)
			})
			err = RunProfileSwitch("replacement", SwitchOpts{Slot: 1, Force: true, Quiet: true, AutoConfirm: true})
			calls, readErr := os.ReadFile(os.Getenv("CALL_LOG"))
			if tt.missing || tt.missingBinary {
				g.Expect(err).To(MatchError(ContainSubstring("not found")))
				g.Expect(string(calls)).NotTo(ContainSubstring("--user stop"))
				return
			}
			g.Expect(readErr).NotTo(HaveOccurred())
			g.Expect(string(calls)).To(ContainSubstring("--user stop " + unit))
			if tt.stopFails {
				g.Expect(err).To(HaveOccurred())
				g.Expect(string(calls)).NotTo(ContainSubstring("replacement "))
				g.Expect(string(calls)).NotTo(ContainSubstring("--user start "))
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(calls)).NotTo(ContainSubstring("--user stop " + systemd.UnitNameForPort(8091)))
			g.Expect(string(calls)).NotTo(ContainSubstring("--user stop " + strata.Unit(8091)))
			if tt.target == "strata" {
				g.Expect(string(calls)).To(ContainSubstring("--user start " + strata.Unit(port)))
				g.Expect(strata.ActiveProfile(port)).To(Equal("replacement"))
				g.Expect(strings.Index(string(calls), "--user stop")).To(BeNumerically("<", strings.Index(string(calls), "--user start")))
				return
			}
			g.Eventually(func() string {
				data, _ := os.ReadFile(os.Getenv("CALL_LOG"))
				return string(data)
			}).Should(ContainSubstring("replacement "))
			data, err := os.ReadFile(os.Getenv("CALL_LOG"))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(strings.Index(string(data), "--user stop")).To(BeNumerically("<", strings.Index(string(data), "replacement ")))
			g.Expect(string(data)).NotTo(ContainSubstring("--user stop " + systemd.UnitNameForPort(8091)))
		})
	}
}

// Keep the inference port free until the fake launcher is actually invoked.
// This exercises both the free-port gate and the real readiness checks.
func startTestEndpoint(t *testing.T, port int, marker string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = fmt.Fprint(w, `{"loaded":true,"model":"replacement","status":"ok"}`)
		} else {
			_, _ = fmt.Fprint(w, `{"data":[{"id":"replacement","status":{"value":"loaded"}}]}`)
		}
	}))
	_ = srv.Listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				done <- nil
				return
			case <-ticker.C:
				if _, err := os.Stat(marker); err != nil {
					continue
				}
				listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
				if err == nil {
					srv.Listener = listener
					srv.Start()
				}
				done <- err
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		srv.Close()
	})
}

func configureTestStrata(t *testing.T, home string, port int) {
	t.Helper()
	g := NewWithT(t)
	pack := filepath.Join(home, "pack")
	g.Expect(os.MkdirAll(filepath.Join(pack, "tokenizer"), 0700)).To(Succeed())
	files := map[string]string{
		"model.json": `{"model_name":"replacement","context":131072}`,
		"dense.bin":  "dense", "experts.bin": "experts", "index.txt": "index",
		"model-skeleton.gguf": "skeleton", "tokenizer/tokenizer.json": "{}",
	}
	inventory := strata.Inventory{Revision: strings.Repeat("1", 40), Files: map[string]int64{}}
	for name, content := range files {
		g.Expect(os.WriteFile(filepath.Join(pack, name), []byte(content), 0600)).To(Succeed())
		inventory.Files[name] = int64(len(content))
	}
	data, err := json.Marshal(inventory)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(os.WriteFile(filepath.Join(home, "inventory.json"), data, 0600)).To(Succeed())
	for _, file := range []string{"python", "server.py", "engine", "key"} {
		g.Expect(os.WriteFile(filepath.Join(home, file), []byte("replacement"), 0600)).To(Succeed())
	}
	data, err = json.Marshal(map[string]any{
		"host": "127.0.0.1", "model_name": "replacement", "cwd": pack,
		"exe": filepath.Join(home, "engine"), "args": []string{"--max-context", "131072"},
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(os.WriteFile(filepath.Join(home, "runtime.json"), data, 0600)).To(Succeed())
	viper.Set("strata.python", filepath.Join(home, "python"))
	viper.Set("strata.server", filepath.Join(home, "server.py"))
	viper.Set("profiles.replacement", map[string]any{
		"backend": "strata", "port": port, "model_dir": pack,
		"runtime_config": filepath.Join(home, "runtime.json"), "api_key_file": filepath.Join(home, "key"),
		"inventory_file": filepath.Join(home, "inventory.json"),
	})
}

func TestForceUnmanagedSlot(t *testing.T) {
	ui.InitLogger(false)
	t.Run("When an unmanaged listener occupies the port, it should refuse to kill it", func(t *testing.T) {
		g := NewWithT(t)
		viper.Reset()
		t.Cleanup(viper.Reset)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		g.Expect(err).NotTo(HaveOccurred())
		defer func() { _ = listener.Close() }()
		port := listener.Addr().(*net.TCPAddr).Port
		dir := t.TempDir()
		t.Setenv("PATH", dir)
		t.Setenv("HOME", dir)
		g.Expect(os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\nexit 3\n"), 0700)).To(Succeed())
		viper.Set("llama_server.host", "http://127.0.0.1:8090")
		g.Expect(stopForcedSlot(port, "")).To(MatchError(ContainSubstring("unmanaged")))
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(conn.Close()).To(Succeed())
	})
}

func TestForceRecordedDaemon(t *testing.T) {
	ui.InitLogger(false)
	tests := []struct {
		name  string
		stale bool
	}{
		{name: "When a recorded daemon owns the selected port, it should terminate it and clear its state"},
		{name: "When a PID file points to the other port, it should leave that daemon running", stale: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
			for _, tool := range []string{"systemctl", "podman"} {
				g.Expect(os.WriteFile(filepath.Join(home, tool), []byte("#!/bin/sh\nexit 3\n"), 0700)).To(Succeed())
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			port := listener.Addr().(*net.TCPAddr).Port
			g.Expect(listener.Close()).To(Succeed())
			bin, err := os.Executable()
			g.Expect(err).NotTo(HaveOccurred())
			cmd := osexec.Command(bin, "-test.run=^TestForceDaemonHelper$", "--", "--port", strconv.Itoa(port))
			cmd.Env = append(os.Environ(), "AURIGA_FORCE_TEST_DAEMON=1")
			g.Expect(cmd.Start()).To(Succeed())
			finished := make(chan error, 1)
			go func() { finished <- cmd.Wait() }()
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				<-finished
			})
			g.Eventually(func() bool { return strataPortInUse("127.0.0.1", port) }).Should(BeTrue())
			selected := port
			if tt.stale {
				selected++
			}
			viper.Set("llama_server.host", "http://127.0.0.1:8090")
			viper.Set("profiles.original.bin", bin)
			llamaserver.WriteActiveProfile(selected, "original")
			g.Expect(os.WriteFile(pidFileForPort(selected), []byte(strconv.Itoa(cmd.Process.Pid)), 0600)).To(Succeed())
			t.Cleanup(func() {
				_ = os.Remove(pidFileForPort(selected))
				llamaserver.RemoveActiveProfile(selected)
			})
			err = stopForcedSlot(selected, "")
			if tt.stale {
				g.Expect(err).To(MatchError(ContainSubstring("refusing")))
				g.Expect(strataPortInUse("127.0.0.1", port)).To(BeTrue())
			} else {
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(strataPortInUse("127.0.0.1", port)).To(BeFalse())
				g.Expect(readPIDForPort(selected)).To(BeZero())
				g.Expect(llamaserver.ReadActiveProfile(selected)).To(BeEmpty())
			}
		})
	}
}

func TestForceDaemonHelper(t *testing.T) {
	if os.Getenv("AURIGA_FORCE_TEST_DAEMON") != "1" {
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+os.Args[len(os.Args)-1])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	_ = http.Serve(listener, http.NotFoundHandler())
}

func TestForceVLLMContainer(t *testing.T) {
	ui.InitLogger(false)
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprintf("When stopping an Auriga vLLM container fails=%t, it should preserve the stop result", fails), func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PATH", home)
			t.Setenv("CALL_LOG", filepath.Join(home, "calls"))
			t.Setenv("STOP_FAILS", strconv.FormatBool(fails))
			g.Expect(os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\nexit 3\n"), 0700)).To(Succeed())
			g.Expect(os.WriteFile(filepath.Join(home, "podman"), []byte(`#!/bin/sh
printf '%s\n' "$*" >> "$CALL_LOG"
if [ "$1" = inspect ]; then echo true; exit 0; fi
[ "$STOP_FAILS" = false ]
`), 0700)).To(Succeed())
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			port := listener.Addr().(*net.TCPAddr).Port
			g.Expect(listener.Close()).To(Succeed())
			viper.Set("llama_server.host", "http://127.0.0.1:8090")
			err = stopForcedSlot(port, "")
			if fails {
				g.Expect(err).To(HaveOccurred())
			} else {
				g.Expect(err).NotTo(HaveOccurred())
			}
			calls, err := os.ReadFile(os.Getenv("CALL_LOG"))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(calls)).To(ContainSubstring("stop " + llamaserver.VLLMContainerName(port)))
			g.Expect(strings.Count(string(calls), "\n")).To(Equal(2))
		})
	}
}
