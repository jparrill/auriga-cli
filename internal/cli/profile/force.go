package profile

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/systemd"
)

// stopForcedSlot only targets Auriga's per-port units, recorded daemon, and
// named vLLM container. In particular, it never falls back to a broad pkill.
func stopForcedSlot(port int, host string) error {
	managed := false
	hosts := []string{"127.0.0.1", host}
	if u, err := url.Parse(llamaserver.HostForPort(port)); err == nil {
		hosts = append(hosts, u.Hostname())
	}
	if strata.Active(port) {
		managed = true
		if previous, err := strata.Previous(strata.ActiveProfile(port), port); err == nil {
			hosts = append(hosts, previous.Host)
		}
		if err := strata.Stop(port); err != nil {
			return fmt.Errorf("stop Strata on port %d: %w", port, err)
		}
	}
	if systemd.IsActiveOnPort(port) {
		managed = true
		if err := systemd.Stop(port); err != nil {
			return fmt.Errorf("stop Auriga service on port %d: %w", port, err)
		}
	}
	ctx := context.Background()
	container := llamaserver.VLLMContainerName(port)
	running, err := exec.RunCapture(ctx, "podman", []string{"inspect", "--format", "{{.State.Running}}", container}, exec.RunOpts{})
	if err == nil && strings.TrimSpace(running) == "true" {
		managed = true
		if _, err := exec.RunCapture(ctx, "podman", []string{"stop", container}, exec.RunOpts{}); err != nil {
			return fmt.Errorf("stop %s: %w", container, err)
		}
	} else if pid := readPIDForPort(port); pid > 0 && processExists(pid) {
		managed = true
		if err := stopRecordedDaemon(pid, port); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		occupied := false
		for _, h := range hosts {
			if h != "" && strataPortInUse(h, port) {
				occupied = true
				break
			}
		}
		if !occupied {
			break
		}
		if !managed || time.Now().After(deadline) {
			return fmt.Errorf("port %d is still occupied; refusing to replace an unmanaged or unresponsive server", port)
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = os.Remove(pidFileForPort(port))
	llamaserver.RemoveActiveProfile(port)
	return nil
}

func stopRecordedDaemon(pid, port int) error {
	ctx := context.Background()
	command, err := exec.RunCapture(ctx, "ps", []string{"-p", strconv.Itoa(pid), "-o", "args="}, exec.RunOpts{})
	if err != nil {
		return fmt.Errorf("verify recorded Auriga PID %d: %w", pid, err)
	}
	// A stale PID file must not turn --force into a way to kill unrelated
	// processes. Require both a known binary and the exact selected port.
	args := strings.Fields(command)
	bin := llamaserver.BinForProfile(llamaserver.ReadActiveProfile(port))
	owned, selected := false, false
	for i, arg := range args {
		base := filepath.Base(arg)
		// Native vLLM console scripts may follow a Python interpreter.
		interpreter := filepath.Base(args[0])
		executable := i == 0 || i == 1 && (strings.HasPrefix(interpreter, "python") || interpreter == "sh" || interpreter == "bash")
		if executable && (arg == bin || strings.HasPrefix(base, "llama-server") || base == "vllm" || base == "vllm-serve") {
			owned = true
		}
		if arg == "--port" && i+1 < len(args) && args[i+1] == strconv.Itoa(port) || arg == "--port="+strconv.Itoa(port) {
			selected = true
		}
	}
	if !owned || !selected {
		return fmt.Errorf("refusing to stop unmanaged PID %d from stale Auriga state on port %d", pid, port)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer func() { _ = proc.Release() }()
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		return fmt.Errorf("stop Auriga PID %d: %w", pid, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for processExists(pid) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if processExists(pid) {
		if err := proc.Kill(); err != nil {
			return fmt.Errorf("kill Auriga PID %d: %w", pid, err)
		}
	}
	return nil
}
