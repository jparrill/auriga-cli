package profile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/lifecycle"
	"github.com/jparrill/auriga-cli/internal/podman"
	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/viper"
)

func runManagedProfile(ctx context.Context, name string, opts SwitchOpts, replace, foreground bool) error {
	if err := validateSlot(opts.Slot); err != nil {
		return err
	}
	port := config.SlotPort(opts.Slot)
	if port > 65535 || config.SlotPort(1) == config.SlotPort(2) {
		return fmt.Errorf("inference slots must have distinct valid ports")
	}
	profiles := profilecatalog.List(viper.GetViper())
	var selected profilecatalog.Profile
	for _, profile := range profiles {
		if profile.Name == name {
			selected = profile
			break
		}
	}
	if selected.Name == "" {
		return fmt.Errorf("profile %q not found — run: auriga profile list", name)
	}
	if viper.IsSet("profiles."+name+".port") && selected.Port != port {
		return fmt.Errorf("profile %q is pinned to port %s, incompatible with slot %d (port %d)", name, ui.FormatPort(selected.Port), opts.Slot, port)
	}
	provider := launchProviders[selected.Backend]
	if provider == nil {
		return fmt.Errorf("profile %q has unsupported backend %q", name, selected.Backend)
	}
	if err := errors.Join(selected.Diagnostics...); err != nil {
		return err
	}
	contextSize := opts.CtxSize
	if contextSize <= 0 {
		contextSize = profileCtxSize(name)
	}
	if selected.Backend == "strata" && opts.CtxSize == 0 {
		contextSize = viper.GetInt("profiles." + name + ".ctx_size")
		if contextSize <= 0 {
			contextSize = 131072
		}
	}
	var container *podman.Spec
	if selected.Backend == podman.Backend {
		if opts.CtxSize != 0 {
			return fmt.Errorf("--ctx-size is unsupported for Podman profiles; configure context in the service")
		}
		contextSize = 0
		if selected.Podman == nil {
			return errors.Join(selected.Diagnostics...)
		}
		spec, err := selected.Podman.Resolve(viper.ConfigFileUsed(), port)
		if err != nil {
			return err
		}
		container = &spec
	}
	launch, err := provider.prepare(launchRequest{ctx: ctx, podman: container, profile: selected, slot: opts.Slot, context: contextSize,
		persistent: opts.Persistent, verify: !config.DryRun})
	if err != nil {
		return err
	}
	title := "Start inference profile"
	if replace {
		title = "Switch inference profile"
	}
	mode := "daemon"
	if opts.Persistent {
		mode = "persistent (systemd)"
	} else if foreground {
		mode = "foreground"
	}
	params := []ui.OrderedParam{
		{Key: "Profile", Value: name}, {Key: "Backend", Value: selected.Backend},
		{Key: "Model", Value: ui.ValueOrDash(selected.Model)}, {Key: "Mode", Value: mode},
		{Key: "Slot", Value: strconv.Itoa(opts.Slot)}, {Key: "Port", Value: strconv.Itoa(port)},
		{Key: "Binary", Value: ui.ValueOrDash(selected.Binary)}, {Key: "Context", Value: ui.FormatContext(contextSize)},
	}
	if selected.LoRA.Path != "" {
		params = append(params, ui.OrderedParam{Key: "LoRA", Value: selected.LoRA.File})
	}
	if container != nil {
		spec := container
		publication := ui.FormatPublication(fmt.Sprintf("%s:%d:%d/tcp", spec.Address, port, spec.ContainerPort))
		params = append(params, ui.OrderedParam{Key: "Publication", Value: publication},
			ui.OrderedParam{Key: "Pull policy", Value: spec.Policy})
		for _, member := range spec.Members {
			params = append(params, ui.OrderedParam{Key: "Image (" + member.Name + ")", Value: member.Image})
		}
	}
	if config.DryRun {
		return ui.PrintFields(os.Stdout, title+" (dry run)", params...)
	}
	env := managedEnvironment{profiles}
	active, err := env.Inspect(ctx, port)
	if err != nil {
		return err
	}
	var approved *instances.Instance
	switch len(active) {
	case 0:
	case 1:
		if !replace {
			return fmt.Errorf("port %d already has a running instance — use auriga profile switch", port)
		}
		if active[0].Owner == nil {
			return fmt.Errorf("port %d is occupied by an unmanaged %s instance", port, active[0].Backend)
		}
		approved = &active[0]
		params = append([]ui.OrderedParam{
			{Key: "Current profile", Value: ui.ModelStyle.Render(approved.Profile) + " (" + ui.RuntimeStyle.Render(approved.Backend) + ")"},
		}, params...)
		params = append(params, ui.OrderedParam{Key: "Impact",
			Value: ui.WarningStyle.Render("The current instance will stop before the new profile starts.")})
	default:
		return fmt.Errorf("ambiguous occupants on port %d", port)
	}
	confirmed, err := ui.ConfirmOperationOrdered(title, params, "", opts.AutoConfirm)
	if err != nil || !confirmed {
		return err
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	slot := lifecycle.Slot{Port: port, Env: env}
	if err := slot.Apply(ctx, approved, launch); err != nil {
		return err
	}
	ui.Ok(fmt.Sprintf("%s (%s) ready on port %d", name, selected.Backend, port))
	if foreground {
		owner, err := instances.Observe(context.WithoutCancel(ctx)).ForPort(port)
		if err != nil {
			return err
		}
		if owner.Owner == nil || owner.Profile != name {
			return fmt.Errorf("could not identify the foreground launch on port %d", port)
		}
		<-ctx.Done()
		stopCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer done()
		return slot.Stop(stopCtx, owner)
	}
	return nil
}

func runManagedStop(ctx context.Context, name string) error {
	inventory := instances.Observe(ctx)
	var targets []instances.Instance
	if name != "" {
		instance, err := inventory.ForProfile(name)
		if err != nil {
			return err
		}
		targets = append(targets, instance)
	} else {
		for _, instance := range inventory.Instances {
			if inventory.Slot(instance.Port) != 0 && instance.Owner != nil {
				targets = append(targets, instance)
			}
		}
	}
	var failures []error
	for _, instance := range targets {
		if inventory.Slot(instance.Port) == 0 || instance.Owner == nil {
			failures = append(failures, fmt.Errorf("profile %q is outside the managed slots or is not owned by Auriga", instance.Profile))
			continue
		}
		if config.DryRun {
			ui.Info(fmt.Sprintf("[dry-run] Stop %s on port %d", instance.Profile, instance.Port))
			continue
		}
		slot := lifecycle.Slot{Port: instance.Port, Env: managedEnvironment{}}
		if err := slot.Stop(ctx, instance); err != nil {
			failures = append(failures, err)
			continue
		}
		ui.Ok(fmt.Sprintf("Stopped %s on port %d", instance.Profile, instance.Port))
	}
	return errors.Join(failures...)
}

// TuneProfile keeps temporary flags and binary choices off disk. The callback
// runs while the selected slot is reserved and receives each verified trial.
func TuneProfile(ctx context.Context, name string, slotNumber int, run func(start func(string, []string) (instances.Instance, error)) error) error {
	if err := validateSlot(slotNumber); err != nil {
		return err
	}
	profiles := profilecatalog.List(viper.GetViper())
	var selected profilecatalog.Profile
	for _, profile := range profiles {
		if profile.Name == name {
			selected = profile
			break
		}
	}
	if selected.Backend != "llama-server" {
		return fmt.Errorf("profile %q does not support llama-server sweep parameters", name)
	}
	if err := errors.Join(selected.Diagnostics...); err != nil {
		return err
	}
	port := config.SlotPort(slotNumber)
	if port > 65535 || config.SlotPort(1) == config.SlotPort(2) {
		return fmt.Errorf("inference slots must have distinct valid ports")
	}
	if viper.IsSet("profiles."+name+".port") && selected.Port != port {
		return fmt.Errorf("profile %q is pinned to port %s, incompatible with slot %d (port %d)", name, ui.FormatPort(selected.Port), slotNumber, port)
	}
	env := managedEnvironment{profiles}
	active, err := env.Inspect(ctx, port)
	if err != nil {
		return err
	}
	var approved *instances.Instance
	switch len(active) {
	case 0:
	case 1:
		approved = &active[0]
	default:
		return fmt.Errorf("ambiguous occupants on port %d", port)
	}
	request := launchRequest{profile: selected, slot: slotNumber, context: profileCtxSize(name), persistent: true, verify: true}
	session := lifecycle.Slot{Port: port, Env: env}
	return session.Experiment(ctx, approved, func(start func(string, lifecycle.Launch) (instances.Instance, error)) error {
		return run(func(binary string, flags []string) (instances.Instance, error) {
			request.overrideBinary, request.overrideFlags = binary, flags
			request.profile.Flags = flags
			launch, err := launchProviders[selected.Backend].prepare(request)
			if err != nil {
				return instances.Instance{}, err
			}
			request.verify = false // Same profile assets throughout this experiment.
			return start(name, launch)
		})
	})
}
