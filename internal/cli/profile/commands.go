package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type SwitchOpts struct {
	Persistent  bool
	CtxSize     int
	Slot        int
	AutoConfirm bool
}

func newProfileServeCmd() *cobra.Command {
	var daemon bool
	var opts SwitchOpts
	cmd := &cobra.Command{
		Use:   "serve <profile-name>",
		Short: "Start a profile in an empty inference slot",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.AutoConfirm = config.Yes
			return runManagedProfile(cmd.Context(), args[0], opts, false, !daemon)
		},
	}
	cmd.Flags().BoolVarP(&daemon, "daemon", "d", false, "Run in background")
	cmd.Flags().IntVar(&opts.CtxSize, "ctx-size", 0, "Context window size (default from config)")
	cmd.Flags().IntVar(&opts.Slot, "slot", 0, "Slot to run on (1 or 2, required)")
	return cmd
}

func newProfileSwitchCmd() *cobra.Command {
	var opts SwitchOpts
	cmd := &cobra.Command{
		Use:   "switch <profile-name>",
		Short: "Switch to a different inference profile",
		Long: `Start a different profile in the selected slot. Any verified
Auriga-managed occupant can be replaced, regardless of backend.
An explicit profile port must match the selected slot.
--force is accepted for compatibility and does not permit stopping unmanaged listeners.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.AutoConfirm = config.Yes
			return runManagedProfile(cmd.Context(), args[0], opts, true, false)
		},
	}
	cmd.Flags().BoolVar(&opts.Persistent, "persistent", false, "Create systemd user service for reboot persistence")
	cmd.Flags().IntVar(&opts.CtxSize, "ctx-size", 0, "Context window size (default from config)")
	cmd.Flags().IntVar(&opts.Slot, "slot", 0, "Slot to run on (1 or 2, required)")
	cmd.Flags().Bool("force", false, "Compatibility flag; only verified managed instances can be replaced")
	return cmd
}

func newProfileStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop [profile-name]",
		Short: "Stop a named profile or all Auriga-managed slots",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var name string
			if len(args) == 1 {
				name = args[0]
			}
			return runManagedStop(cmd.Context(), name)
		},
	}
}

func validateSlot(slot int) error {
	if slot != 1 && slot != 2 {
		return fmt.Errorf("--slot must be 1 or 2, got %d", slot)
	}
	return nil
}

func profileBackend(name string) string {
	if b := viper.GetString("profiles." + name + ".backend"); b != "" {
		return b
	}
	return "llama-server"
}

func profileType(name string) string {
	key := "profiles." + name + "."
	if t := viper.GetString(key + "type"); t != "" {
		return t
	}
	return detectModelType(viper.GetString(key + "model"))
}

func detectModelType(model string) string {
	return llamaserver.ModelTypeFromName(model)
}

func profileCtxSize(name string) int {
	if c := viper.GetInt("profiles." + name + ".ctx_size"); c > 0 {
		return c
	}
	if c := viper.GetInt("llama_server.ctx_size"); c > 0 {
		return c
	}
	return 131072
}

func containsFlag(flags []string, name string) bool {
	return slices.ContainsFunc(flags, func(flag string) bool {
		return flag == name || strings.HasPrefix(flag, name+"=")
	})
}

func pidFileForPort(port int) string {
	return fmt.Sprintf("/tmp/auriga-llama-server-%d.pid", port)
}

func injectDrafterFlags(name, ggufDir string, flags []string) []string {
	if containsFlag(flags, "--model-draft") {
		return flags
	}
	key := "profiles." + name + "."
	for _, field := range []string{"mtp_drafter", "dflash"} {
		drafter := viper.GetString(key + field)
		if drafter == "" {
			continue
		}
		path := filepath.Join(ggufDir, drafter)
		if _, err := os.Stat(path); err != nil {
			ui.Warn(fmt.Sprintf("%s not found: %s — skipping --model-draft", field, drafter))
			continue
		}
		return append(flags, "--model-draft", path)
	}
	return flags
}
