// Package lifecycle coordinates replacement of an owned inference slot.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/jparrill/auriga-cli/internal/instances"
	"golang.org/x/sys/unix"
)

type Launch interface {
	Start(context.Context) error
}

type Environment interface {
	Inspect(context.Context, int) ([]instances.Instance, error)
	Recovery(context.Context, instances.Instance) (Launch, error)
	Stop(context.Context, instances.Instance) error
}

type Slot struct {
	Port int
	Env  Environment
}

func (s Slot) Apply(ctx context.Context, approved *instances.Instance, launch Launch) error {
	_, err := s.apply(ctx, approved, func(ctx context.Context, _ Launch) (Launch, error) {
		if staged, ok := launch.(interface{ Stage(context.Context) error }); ok {
			if err := staged.Stage(ctx); err != nil {
				return nil, err
			}
		}
		return launch, nil
	})
	return err
}

// Refresh checks for a replacement under the slot lock. A nil launch leaves
// the approved occupant running. A replacement must already be staged.
func (s Slot) Refresh(ctx context.Context, approved instances.Instance, prepare func(context.Context, Launch) (Launch, error)) (bool, error) {
	return s.apply(ctx, &approved, prepare)
}

func (s Slot) apply(ctx context.Context, approved *instances.Instance, prepare func(context.Context, Launch) (Launch, error)) (bool, error) {
	changed := false
	err := withLock(ctx, s.Port, func() error {
		current, err := s.occupant(ctx)
		if err != nil {
			return err
		}
		if !sameLaunch(approved, current) {
			return fmt.Errorf("occupant of port %d changed; repeat the operation to review the new state", s.Port)
		}
		var recovery Launch
		if current != nil {
			recovery, err = s.Env.Recovery(ctx, *current)
			if err != nil {
				return fmt.Errorf("cannot prepare recovery on port %d: %w", s.Port, err)
			}
		}
		launch, err := prepare(ctx, recovery)
		if err != nil {
			return err
		}
		currentAfterStage, err := s.occupant(ctx)
		if err != nil {
			return err
		}
		if !sameLaunch(current, currentAfterStage) {
			return fmt.Errorf("occupant of port %d changed while staging the replacement", s.Port)
		}
		if launch == nil {
			return nil
		}
		if current != nil {
			if err := s.Env.Stop(ctx, *current); err != nil {
				return s.restoreIfVacant(ctx, current, recovery, fmt.Errorf("stop %s on port %d: %w", current.Profile, s.Port, err))
			}
		}
		if err := launch.Start(ctx); err != nil {
			return s.restoreIfVacant(ctx, current, recovery, err)
		}
		changed = true
		return nil
	})
	return changed, err
}

func (s Slot) restoreIfVacant(ctx context.Context, previous *instances.Instance, recovery Launch, cause error) error {
	if recovery == nil {
		return cause
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	current, err := s.occupant(ctx)
	if err != nil {
		return errors.Join(cause, fmt.Errorf("cannot safely restore %s: %w", previous.Profile, err))
	}
	if sameLaunch(previous, current) {
		return cause
	}
	if current != nil {
		return errors.Join(cause, fmt.Errorf("cannot safely restore %s: port %d has a different occupant", previous.Profile, s.Port))
	}
	if err := recovery.Start(ctx); err != nil {
		return errors.Join(cause, fmt.Errorf("restore %s: %w", previous.Profile, err))
	}
	return fmt.Errorf("replacement failed; restored %s on port %d: %w", previous.Profile, s.Port, cause)
}

func (s Slot) Stop(ctx context.Context, approved instances.Instance) error {
	return withLock(ctx, s.Port, func() error {
		return s.stopIfCurrent(ctx, approved)
	})
}

func (s Slot) stopIfCurrent(ctx context.Context, approved instances.Instance) error {
	current, err := s.occupant(ctx)
	if err != nil {
		return err
	}
	if !sameLaunch(&approved, current) {
		return fmt.Errorf("occupant of port %d changed; refusing to stop it", s.Port)
	}
	return s.Env.Stop(ctx, *current)
}

// Experiment reserves the slot across all trials and restores its original occupant.
// Each trial is validated before its prepared launch is applied.
func (s Slot) Experiment(ctx context.Context, approved *instances.Instance, run func(start func(string, Launch) (instances.Instance, error)) error) error {
	return withLock(ctx, s.Port, func() (result error) {
		current, err := s.occupant(ctx)
		if err != nil {
			return err
		}
		if !sameLaunch(approved, current) {
			return fmt.Errorf("occupant of port %d changed; repeat the sweep", s.Port)
		}
		var recovery Launch
		if current != nil {
			recovery, err = s.Env.Recovery(ctx, *current)
			if err != nil {
				return fmt.Errorf("cannot prepare sweep recovery: %w", err)
			}
		}
		original := current
		changed := false
		defer func() {
			if !changed {
				return
			}
			restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
			defer cancel()
			result = errors.Join(result, s.finishExperiment(restoreCtx, current, original, recovery))
		}()
		return run(func(profile string, launch Launch) (instances.Instance, error) {
			observed, err := s.occupant(ctx)
			if err != nil {
				return instances.Instance{}, err
			}
			if !sameLaunch(current, observed) {
				return instances.Instance{}, fmt.Errorf("occupant of port %d changed during sweep", s.Port)
			}
			if current != nil {
				if err := s.Env.Stop(ctx, *current); err != nil {
					checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
					defer cancel()
					if occupant, checkErr := s.occupant(checkCtx); checkErr == nil && occupant == nil {
						changed, current = true, nil
					}
					return instances.Instance{}, err
				}
			}
			changed, current = true, nil
			if err := launch.Start(ctx); err != nil {
				return instances.Instance{}, err
			}
			observed, err = s.occupant(context.WithoutCancel(ctx))
			if err != nil {
				return instances.Instance{}, err
			}
			if observed == nil || observed.Profile != profile {
				return instances.Instance{}, fmt.Errorf("could not identify sweep profile %q on port %d", profile, s.Port)
			}
			current = observed
			return *current, nil
		})
	})
}

func (s Slot) finishExperiment(ctx context.Context, trial, original *instances.Instance, recovery Launch) error {
	current, err := s.occupant(ctx)
	if err != nil {
		return fmt.Errorf("sweep cleanup: %w", err)
	}
	if !sameLaunch(trial, current) {
		return fmt.Errorf("sweep cleanup: occupant of port %d changed", s.Port)
	}
	if current != nil {
		if err := s.Env.Stop(ctx, *current); err != nil {
			return s.restoreIfVacant(ctx, original, recovery, fmt.Errorf("stop sweep trial: %w", err))
		}
	}
	if recovery != nil {
		if err := recovery.Start(ctx); err != nil {
			return fmt.Errorf("restore original sweep occupant: %w", err)
		}
	}
	return nil
}

func (s Slot) occupant(ctx context.Context) (*instances.Instance, error) {
	active, err := s.Env.Inspect(ctx, s.Port)
	if err != nil {
		return nil, err
	}
	if len(active) > 1 {
		return nil, fmt.Errorf("ambiguous occupants on port %d", s.Port)
	}
	if len(active) == 1 {
		if active[0].Owner == nil {
			return nil, fmt.Errorf("port %d is occupied by an unmanaged %s instance", s.Port, active[0].Backend)
		}
		return &active[0], nil
	}
	return nil, ensureAvailable(s.Port)
}

func ensureAvailable(port int) error {
	// A wildcard bind detects listeners on private/Linux addresses as well as localhost.
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return fmt.Errorf("port %d is not available: %w", port, err)
	}
	return listener.Close()
}

func sameLaunch(a, b *instances.Instance) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Owner != nil && b.Owner != nil && *a.Owner == *b.Owner &&
		a.Backend == b.Backend && a.Profile == b.Profile && a.Port == b.Port
}

func withLock(ctx context.Context, port int, run func() error) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".local", "state", "auriga", "locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("port-%d.lock", port)), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("cannot lock port %d: %w", port, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return run()
}
