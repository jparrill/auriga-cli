package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/systemd"
)

type DirectLaunch struct {
	Profile, Binary string
	Port            int
	Args, Env       []string
	Endpoint        inference.Endpoint
	MatchesModel    func(string) bool
	Timeout         time.Duration
	Persistent      bool
	UnitContent     string
	UnitEnabled     bool
}

func (l DirectLaunch) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ensureAvailable(l.Port); err != nil {
		return err
	}
	if l.Persistent {
		return l.startUnit(ctx)
	}
	log, err := os.CreateTemp("", "auriga-"+l.Endpoint.Backend+"-*.log")
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	cmd := exec.Command(l.Binary, l.Args...)
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), l.Env...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	cleanup := func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		<-done
		return nil
	}
	readyCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-done:
			cancel()
		case <-readyCtx.Done():
		}
	}()
	if err := l.wait(readyCtx); err != nil {
		return errors.Join(fmt.Errorf("launch failed (log: %s): %w", log.Name(), err), cleanup())
	}
	if err := writeDaemonRecord(l.Port, cmd.Process.Pid, l.Profile); err != nil {
		return errors.Join(err, cleanup())
	}
	return nil
}

func (l DirectLaunch) startUnit(ctx context.Context) error {
	content := l.UnitContent
	if content == "" {
		args := make([]string, 0, len(l.Args)+1)
		for _, arg := range append([]string{l.Binary}, l.Args...) {
			args = append(args, systemd.QuoteExecArg(arg))
		}
		content = systemd.GenerateUnit(systemd.ServiceConfig{
			ProfileName: l.Profile, ExecStart: strings.Join(args, " "), Environment: l.Env,
		})
	}
	if err := systemd.Install(ctx, l.Port, content); err != nil {
		return fmt.Errorf("install unit: %w", err)
	}
	cleanup := func(err error) error {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cancel()
		return errors.Join(err, systemd.Stop(stopCtx, l.Port), systemd.Disable(stopCtx, l.Port))
	}
	if err := systemd.Start(ctx, l.Port); err != nil {
		return cleanup(fmt.Errorf("start unit: %w", err))
	}
	if err := l.wait(ctx); err != nil {
		return cleanup(err)
	}
	var err error
	if l.UnitEnabled {
		err = systemd.Enable(ctx, l.Port)
	} else {
		err = systemd.Disable(ctx, l.Port)
	}
	if err != nil {
		return cleanup(fmt.Errorf("set unit enablement: %w", err))
	}
	return nil
}

func (l DirectLaunch) wait(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		probe, stop := context.WithTimeout(ctx, 2*time.Second)
		last = l.Endpoint.Ready(probe)
		if last == nil {
			model, err := l.Endpoint.RunningModel(probe)
			last = err
			if last == nil && !l.MatchesModel(model) {
				last = fmt.Errorf("served model %q does not match profile %q", model, l.Profile)
			}
		}
		if last == nil {
			err := l.Endpoint.CheckLoadedLoRA(probe)
			stop()
			return err
		}
		stop()
		select {
		case <-ctx.Done():
			return fmt.Errorf("readiness on port %d: %w: %v", l.Port, ctx.Err(), last)
		case <-ticker.C:
		}
	}
}

func writeDaemonRecord(port, pid int, profile string) error {
	path := filepath.Join("/tmp", fmt.Sprintf("auriga-llama-server-%d.pid", port))
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)), 0600); err != nil {
		return err
	}
	llamaserver.WriteActiveProfile(port, profile)
	if llamaserver.ReadActiveProfile(port) != profile {
		_ = os.Remove(path)
		return fmt.Errorf("cannot record active profile on port %d", port)
	}
	return nil
}
