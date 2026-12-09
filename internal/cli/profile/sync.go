package profile

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"syscall"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/lifecycle"
	"github.com/jparrill/auriga-cli/internal/modelassets"
	"github.com/jparrill/auriga-cli/internal/podman"
	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newProfileSyncCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync model files and check Podman images for updates",
		Long: `Sync profile files by downloading missing model, projector, drafter and LoRA files.
Without --name, syncs all profiles. With --name, syncs only the specified profile.
Podman profiles pull their configured image references regardless of the
startup pull policy. An active managed profile is restarted only when an
image changes. An inactive profile stays stopped.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			profiles := profilecatalog.List(viper.GetViper())
			return modelassets.SyncWith(name, func(name string) modelassets.SyncResult {
				for _, profile := range profiles {
					if profile.Name == name && profile.Backend == podman.Backend {
						return syncPodmanProfile(ctx, profile, profiles)
					}
				}
				return modelassets.SyncProfileContext(ctx, name)
			})
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Sync only this profile")
	return cmd
}

func syncPodmanProfile(ctx context.Context, profile profilecatalog.Profile, profiles []profilecatalog.Profile) modelassets.SyncResult {
	status, detail, err := refreshPodman(ctx, profile, profiles)
	if err != nil {
		status, detail = "fail", err.Error()
		ui.Fail(fmt.Sprintf("[%s] %s", profile.Name, detail))
	} else {
		ui.Info(fmt.Sprintf("[%s] %s", profile.Name, detail))
	}
	return modelassets.SyncResult{Name: profile.Name, Status: status, Detail: detail}
}

func refreshPodman(ctx context.Context, profile profilecatalog.Profile, profiles []profilecatalog.Profile) (string, string, error) {
	if err := errors.Join(profile.Diagnostics...); err != nil {
		return "", "", err
	}
	if profile.Podman == nil {
		return "", "", errors.Join(profile.Diagnostics...)
	}
	if config.DryRun {
		_, err := profile.Podman.Resolve(viper.ConfigFileUsed(), profile.Port)
		return "preview", "[dry-run] would pull configured images and restart the active service only if changed", err
	}
	var active *instances.Instance
	inventory := instances.Observe(ctx)
	for _, observed := range inventory.Instances {
		if observed.Profile != profile.Name {
			continue
		}
		if active != nil || observed.Owner == nil || observed.Backend != podman.Backend || inventory.Slot(observed.Port) == 0 {
			return "", "", errors.New("profile has ambiguous or unverified ownership; refusing refresh")
		}
		active = &observed
	}
	port := profile.Port
	if active != nil {
		port = active.Port
	}
	spec, err := profile.Podman.Resolve(viper.ConfigFileUsed(), port)
	if err != nil {
		return "", "", err
	}
	if active == nil || active.Health == "inactive" {
		if err := podman.SyncImages(ctx, spec); err != nil {
			return "", "", err
		}
		return "image-checked", "image check complete; profile is inactive", nil
	}
	slot := lifecycle.Slot{Port: port, Env: managedEnvironment{profiles}}
	changed, err := slot.Refresh(ctx, *active, func(ctx context.Context, previous lifecycle.Launch) (lifecycle.Launch, error) {
		launch, ok := previous.(*podman.Launch)
		if !ok {
			return nil, errors.New("cannot establish Podman recovery")
		}
		next, err := launch.RefreshImages(ctx, spec)
		if next == nil {
			return nil, err
		}
		return next, err
	})
	if err != nil {
		return "", "", err
	}
	if changed {
		return "image-restarted", "updated images; service restarted and ready", nil
	}
	return "image-checked", "images are current; service was not restarted", nil
}
