package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jparrill/auriga-cli/internal/instances"
)

type FileUpdate struct {
	Consumers func(context.Context) ([]instances.Instance, error)
	Publish   func() error
	Restore   func() error
}

// RefreshFiles reserves both slots because an asset can be shared across
// profiles. Only verified consumers are stopped, and they reuse their launches.
func RefreshFiles(ctx context.Context, ports [2]int, env Environment, update FileUpdate) error {
	slices.Sort(ports[:])
	if ports[0] < 1 || ports[1] > 65535 || ports[0] == ports[1] {
		return errors.New("file refresh requires two distinct valid slot ports")
	}
	return withLock(ctx, ports[0], func() error {
		return withLock(ctx, ports[1], func() error {
			return refreshFiles(ctx, ports, env, update)
		})
	})
}

type fileConsumer struct {
	slot      Slot
	previous  instances.Instance
	launch    Launch
	restarted *instances.Instance
}

func refreshFiles(ctx context.Context, ports [2]int, env Environment, update FileUpdate) (result error) {
	active, err := update.Consumers(ctx)
	if err != nil {
		return err
	}
	var plan []fileConsumer
	for _, consumer := range active {
		if !slices.Contains(ports[:], consumer.Port) {
			return fmt.Errorf("consumer %s is outside the managed slots", consumer.Profile)
		}
		slot := Slot{Port: consumer.Port, Env: env}
		current, err := slot.occupant(ctx)
		if err != nil {
			return err
		}
		if !sameLaunch(&consumer, current) {
			return fmt.Errorf("occupant of port %d changed during file refresh", consumer.Port)
		}
		launch, err := env.Recovery(ctx, consumer)
		if err != nil {
			return fmt.Errorf("cannot prepare recovery of %s: %w", consumer.Profile, err)
		}
		plan = append(plan, fileConsumer{slot: slot, previous: consumer, launch: launch})
	}

	attempted := 0
	publishing := false
	defer func() {
		if result == nil || (!publishing && attempted == 0) {
			return
		}
		recoveryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		result = errors.Join(result, restoreFileConsumers(recoveryCtx, plan[:attempted], update, publishing))
	}()
	for _, consumer := range plan {
		current, err := consumer.slot.occupant(ctx)
		if err != nil {
			return err
		}
		if !sameLaunch(&consumer.previous, current) {
			return fmt.Errorf("occupant of port %d changed before stopping it", consumer.slot.Port)
		}
		attempted++
		if err := env.Stop(ctx, consumer.previous); err != nil {
			return fmt.Errorf("stop %s: %w", consumer.previous.Profile, err)
		}
	}
	if active, err := update.Consumers(ctx); err != nil {
		return err
	} else if len(active) != 0 {
		return errors.New("an asset is still in use; refusing to replace it")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	publishing = true
	if err := update.Publish(); err != nil {
		return err
	}
	for i := range plan {
		consumer := &plan[i]
		if err := consumer.launch.Start(ctx); err != nil {
			return fmt.Errorf("restart %s: %w", consumer.previous.Profile, err)
		}
		inspectCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		current, err := consumer.slot.occupant(inspectCtx)
		cancel()
		if err != nil {
			return err
		}
		if current == nil || current.Profile != consumer.previous.Profile ||
			current.Backend != consumer.previous.Backend || current.Owner.Unit != consumer.previous.Owner.Unit {
			return fmt.Errorf("cannot identify the restarted instance on port %d", consumer.slot.Port)
		}
		consumer.restarted = current
	}
	return ctx.Err()
}

func restoreFileConsumers(ctx context.Context, plan []fileConsumer, update FileUpdate, publishing bool) error {
	var recoveryErr error
	for _, consumer := range plan {
		if consumer.restarted != nil {
			recoveryErr = errors.Join(recoveryErr, consumer.slot.stopIfCurrent(ctx, *consumer.restarted))
		}
	}
	if publishing {
		if err := update.Restore(); err != nil {
			return errors.Join(recoveryErr, err)
		}
	}
	for _, consumer := range plan {
		current, err := consumer.slot.occupant(ctx)
		switch {
		case err != nil:
			recoveryErr = errors.Join(recoveryErr, err)
		case sameLaunch(&consumer.previous, current):
		case current != nil:
			recoveryErr = errors.Join(recoveryErr, fmt.Errorf("cannot restore %s: port %d has a different occupant", consumer.previous.Profile, consumer.slot.Port))
		default:
			if err := consumer.launch.Start(ctx); err != nil {
				recoveryErr = errors.Join(recoveryErr, fmt.Errorf("restore %s: %w", consumer.previous.Profile, err))
			}
		}
	}
	return recoveryErr
}
