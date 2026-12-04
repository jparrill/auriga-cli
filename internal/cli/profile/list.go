package profile

import (
	"io"
	"strings"

	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newProfileListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List configured profiles",
		Long: `Compare configured profiles by runtime, port, model type and configured features.
Use auriga profile show <profile> for model, repository and binary details.
Use auriga ps to see which instances are running.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			profiles := profilecatalog.List(viper.GetViper())
			if len(profiles) == 0 {
				return ui.PrintPanel(cmd.OutOrStdout(), ui.TerminalWidth(cmd.OutOrStdout()), "Profiles",
					"No profiles configured.\nCreate one with: auriga profile create <name> --repo <hf-repo>")
			}
			for _, p := range profiles {
				printProfileDiagnostics(cmd.ErrOrStderr(), p)
			}
			return printProfiles(cmd.OutOrStdout(), ui.TerminalWidth(cmd.OutOrStdout()), profiles)
		},
	}
}

func printProfiles(out io.Writer, width int, profiles []profilecatalog.Profile) error {
	tbl := ui.NewTable("Profiles", "PROFILE", "RUNTIME", "PORT", "TYPE", "FEATURES")
	for _, p := range profiles {
		tbl.AddRow(p.Name, p.Backend, ui.FormatPort(p.Port), ui.ValueOrDash(p.Type), ui.ValueOrDash(profileFeatures(p)))
	}
	if tbl.Fits(ui.PanelBodyWidth(width)) {
		return tbl.PrintWidth(out, width)
	}

	var rows []string
	for _, p := range profiles {
		details := []string{ui.RuntimeStyle.Render(p.Backend)}
		if p.Port > 0 {
			details = append(details, ":"+ui.PortStyle.Render(ui.FormatPort(p.Port)))
		} else {
			details = append(details, "port "+ui.StatusText("unknown"))
		}
		if p.Type != "" {
			details = append(details, p.Type)
		}
		if features := profileFeatures(p); features != "" {
			details = append(details, features)
		}
		rows = append(rows, ui.ModelStyle.Render(p.Name)+"\n  "+strings.Join(details, " · "))
	}
	return ui.PrintPanel(out, width, "Profiles", strings.Join(rows, "\n\n"))
}

func profileFeatures(p profilecatalog.Profile) string {
	var features []string
	if p.Spec != "" {
		features = append(features, p.Spec)
	}
	if p.Vision != nil && *p.Vision {
		features = append(features, "vision")
	}
	return strings.Join(features, ", ")
}

func printProfileDiagnostics(out io.Writer, p profilecatalog.Profile) {
	for _, diagnostic := range p.Diagnostics {
		_ = ui.Message(out, "Warning", diagnostic.Error())
	}
}
