package profile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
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
	var force bool
	cmd := &cobra.Command{
		Use:   "sync [profile]",
		Args:  cobra.MaximumNArgs(1),
		Short: "Sync model files and check Podman images for updates",
		Long: `Sync profile files by downloading missing model, projector, drafter and LoRA files.
Local Jinja templates configured for native llama-server profiles are verified.
Specify a profile by name (or with --name); by default syncs all profiles.
After verification, an interactive sync offers to replace files with a confirmed
SHA256 mismatch. --force approves those replacements without prompting.
Non-interactive sync without --force only reports the mismatches.
Podman profiles pull their configured image references regardless of the
startup pull policy. An active managed profile is restarted only when an
image changes. An inactive profile stays stopped.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			selection := name
			if len(args) == 1 {
				if cmd.Flags().Changed("name") {
					return errors.New("specify the profile as an argument or with --name, not both")
				}
				selection = args[0]
			}
			if (len(args) == 1 || cmd.Flags().Changed("name")) && strings.TrimSpace(selection) == "" {
				return errors.New("profile name must not be empty")
			}
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			profiles := profilecatalog.List(viper.GetViper())
			mismatches := make(modelassets.SyncMismatches)
			err := mismatches.SyncWith(selection, func(name string) modelassets.SyncResult {
				for _, profile := range profiles {
					if profile.Name == name && profile.Backend == podman.Backend {
						return syncPodmanProfile(ctx, profile, profiles)
					}
				}
				return mismatches.SyncProfile(ctx, name)
			})
			if err != nil || len(mismatches) == 0 {
				return err
			}
			return refreshGGUFs(ctx, cmd, profiles, mismatches, force)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Sync only this profile")
	cmd.Flags().BoolVar(&force, "force", false, "Replace files with a confirmed SHA256 mismatch without prompting")
	return cmd
}

func refreshGGUFs(ctx context.Context, cmd *cobra.Command, profiles []profilecatalog.Profile, mismatches modelassets.SyncMismatches, force bool) error {
	const title = "Replace files with a SHA256 mismatch?"
	paths := mismatches.Paths()
	var fields []ui.OrderedParam
	for _, path := range paths {
		fields = append(fields, ui.OrderedParam{Key: "File", Value: path})
	}
	fields = append(fields, ui.OrderedParam{Key: "Active instances", Value: "Affected managed instances will be restarted"})
	input, terminal := cmd.InOrStdin().(*os.File)
	interactive := terminal && ui.IsTerminal(input) && ui.IsTerminal(cmd.OutOrStdout()) && os.Getenv("TERM") != "dumb"
	if !force && !config.DryRun && interactive && !config.Yes {
		approved, err := ui.ConfirmOperationOrdered(title, fields, "", false)
		if err != nil || !approved {
			return err
		}
	} else {
		if err := ui.PrintFields(cmd.OutOrStdout(), title, fields...); err != nil {
			return err
		}
		if config.DryRun {
			ui.Info("[dry-run] no files replaced or instances restarted")
			return nil
		}
		if !force {
			ui.Info("Use --force to replace these files without prompting")
			return nil
		}
	}

	if err := mismatches.CheckSources(viper.GetViper()); err != nil {
		return err
	}
	staged, err := mismatches.Stage(ctx)
	if err != nil {
		return err
	}
	defer staged.Close()
	err = lifecycle.RefreshFiles(ctx, [2]int{config.SlotPort(1), config.SlotPort(2)}, managedEnvironment{profiles}, lifecycle.FileUpdate{
		Consumers: func(ctx context.Context) ([]instances.Instance, error) {
			if err := staged.Check(); err != nil {
				return nil, err
			}
			return modelassets.GGUFConsumers(ctx, paths)
		},
		Publish: staged.Publish,
		Restore: staged.Restore,
	})
	if err != nil {
		return err
	}
	for _, backup := range staged.Backups() {
		ui.Ok(fmt.Sprintf("Replaced %s; previous revision saved at %s", filepath.Base(backup), backup))
	}
	return nil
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
