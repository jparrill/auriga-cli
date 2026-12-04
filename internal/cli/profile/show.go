package profile

import (
	"fmt"

	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newProfileShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <profile>",
		Short: "Show details for a configured profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, p := range profilecatalog.List(viper.GetViper()) {
				if p.Name != args[0] {
					continue
				}
				printProfileDiagnostics(cmd.ErrOrStderr(), p)
				return ui.PrintFields(cmd.OutOrStdout(), "Profile details",
					ui.OrderedParam{Key: "Profile", Value: p.Name},
					ui.OrderedParam{Key: "Runtime", Value: p.Backend},
					ui.OrderedParam{Key: "Port", Value: ui.FormatPort(p.Port)},
					ui.OrderedParam{Key: "Type", Value: ui.ValueOrDash(p.Type)},
					ui.OrderedParam{Key: "Spec", Value: ui.ValueOrDash(p.Spec)},
					ui.OrderedParam{Key: "Vision", Value: ui.FormatVision(p.Vision)},
					ui.OrderedParam{Key: "Repo", Value: ui.ValueOrDash(p.Repo)},
					ui.OrderedParam{Key: "Model", Value: ui.ValueOrDash(p.Model)},
					ui.OrderedParam{Key: "Binary", Value: ui.ValueOrDash(p.Binary)})
			}
			return fmt.Errorf("profile %q not found; run: auriga profile list", args[0])
		},
	}
}
