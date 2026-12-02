package profile

import (
	"fmt"

	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newProfileListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List configured profiles",
		RunE: func(cmd *cobra.Command, args []string) error {
			profiles := profilecatalog.List(viper.GetViper())
			if len(profiles) == 0 {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "  %s No profiles configured. Create one with: auriga profile create <name> --repo <hf-repo>\n",
					ui.WarningStyle.Render("⚠"))
				return err
			}
			tbl := ui.NewTable("Profiles", "PROFILE", "BACKEND", "TYPE", "PORT", "SPEC", "REPO", "MODEL", "VISION", "BIN")
			for _, p := range profiles {
				spec := ui.ValueOrDash(p.Spec)
				if spec != "-" {
					spec = ui.SuccessStyle.Render(spec)
				}
				tbl.AddRow(p.Name, p.Backend, ui.ValueOrDash(p.Type), ui.FormatPort(p.Port), spec,
					ui.ValueOrDash(p.Repo), ui.ValueOrDash(p.Model), ui.FormatVision(p.Vision), ui.ValueOrDash(p.Binary))
				for _, diagnostic := range p.Diagnostics {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "  %s %v\n", ui.WarningStyle.Render("⚠"), diagnostic)
				}
			}
			return tbl.PrintTo(cmd.OutOrStdout())
		},
	}
}
