package profile

import (
	"context"
	"fmt"
	"net"
	"os/signal"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/ui"
)

func runStrata(name string, ctxSize, slot int, switchProfile, persistent, foreground, autoConfirm, force bool) error {
	if err := validateSlot(slot); err != nil {
		return err
	}
	r, err := strata.ResolveOnPort(name, ctxSize, llamaserver.SlotPort(slot))
	if err != nil {
		return err
	}
	e := inference.ForRuntime(r)
	params := []ui.OrderedParam{{Key: "Profile", Value: name}, {Key: "Backend", Value: "strata"},
		{Key: "Model", Value: r.Model()}, {Key: "Endpoint", Value: e.URL}, {Key: "Context", Value: fmt.Sprint(r.Context)}}
	confirmed, err := ui.ConfirmOperationOrdered("Start Strata", params, "", autoConfirm)
	if err != nil || !confirmed {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	oldName := strata.ActiveProfile(r.Port)
	var old strata.Runtime
	canRestore := false
	active := strata.Active(r.Port)
	oldPersistent := strata.Persistent(r.Port)
	if active {
		if !switchProfile {
			return fmt.Errorf("strata already running on port %d; use profile switch", r.Port)
		}
		if oldName == "" && !force {
			return fmt.Errorf("cannot switch Strata without a recorded rollback profile")
		}
		if oldName != "" {
			old, err = strata.Previous(oldName, r.Port)
			if err != nil && !force {
				return fmt.Errorf("rollback preflight: %w", err)
			}
			canRestore = err == nil
		}
		if !force {
			if err := strata.Stop(r.Port); err != nil {
				return err
			}
		}
	}
	if force {
		if err := stopForcedSlot(r.Port, r.Host); err != nil {
			return err
		}
	} else if !active && strataPortInUse(r.Host, r.Port) {
		return fmt.Errorf("port %d is occupied by another server; use profile switch --force for an Auriga-managed service, or stop it explicitly", r.Port)
	}
	if err := strata.Start(ctx, r, persistent, e.Wait); err != nil {
		if canRestore {
			previous := inference.ForRuntime(old)
			restoreErr := strata.Start(context.Background(), old, oldPersistent, previous.Wait)
			return fmt.Errorf("start failed: %w; rollback to %s: %v", err, oldName, restoreErr)
		}
		return err
	}
	ui.Ok(fmt.Sprintf("Strata %s ready at %s (spec=%s vision=%t)", r.Model(), e.URL, r.Spec(), r.Vision()))
	if foreground {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return strata.Stop(r.Port)
			case <-ticker.C:
				if !strata.Active(r.Port) {
					return fmt.Errorf("strata service exited; inspect journalctl --user -u %s", strata.Unit(r.Port))
				}
			}
		}
	}
	return nil
}

func stopStrataProfile(name string) error {
	port := strata.ProfilePort(name)
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid Strata port %d", port)
	}
	if !strata.Active(port) {
		return nil
	}
	if strata.ActiveProfile(port) != name {
		return fmt.Errorf("refusing to stop another profile on port %d", port)
	}
	r, err := strata.Previous(name, port)
	if err != nil {
		return fmt.Errorf("cannot verify managed Strata identity: %w", err)
	}
	e := inference.ForRuntime(r)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	model, err := e.RunningModel(ctx)
	if err == nil && model != e.Model {
		return fmt.Errorf("refusing to stop another profile on port %d", port)
	}
	return strata.Stop(port)
}

func strataPortInUse(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
