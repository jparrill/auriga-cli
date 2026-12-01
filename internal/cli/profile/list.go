package profile

import (
	"fmt"
	"path/filepath"

	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newProfileListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List configured profiles",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runProfileList()
		},
	}
}

func runProfileList() error {
	profiles := viper.GetStringMap("profiles")
	if len(profiles) == 0 {
		ui.Warn("No profiles configured. Create one with: auriga profile create <name> --repo <hf-repo>")
		return nil
	}

	hasCustomBin := false
	for name := range profiles {
		if strata.IsProfile(name) || viper.GetString(fmt.Sprintf("profiles.%s.bin", name)) != "" {
			hasCustomBin = true
			break
		}
	}

	headers := []string{"PROFILE", "BACKEND", "TYPE", "PORT", "SPEC", "REPO", "MODEL", "VISION"}
	if hasCustomBin {
		headers = append(headers, "BIN")
	}
	tbl := ui.NewTable("Profiles", headers...)

	for name := range profiles {
		profileKey := fmt.Sprintf("profiles.%s", name)
		backend := profileBackend(name)
		repo := viper.GetString(profileKey + ".repo")
		if repo == "" {
			repo = "-"
		}
		bin := viper.GetString(profileKey + ".bin")
		model := viper.GetString(profileKey + ".model")
		if model == "" {
			if md := viper.GetString(profileKey + ".model_dir"); md != "" {
				model = filepath.Base(md)
			}
		}
		mmproj := viper.GetString(profileKey + ".mmproj")
		flags := viper.GetStringSlice(profileKey + ".flags")
		vision := "no"
		if mmproj != "" {
			vision = ui.SuccessStyle.Render("yes")
		}
		spec := "-"
		if strata.IsProfile(name) {
			bin = ""
			if runtime, err := strata.Resolve(name, 0); err == nil {
				model, spec = runtime.Model(), runtime.Spec()
				bin, _ = runtime.Config["exe"].(string)
				if bin != "" && !filepath.IsAbs(bin) {
					bin = filepath.Join(runtime.ModelDir, bin)
				}
				if runtime.Vision() {
					vision = "yes"
				}
			}
		}
		if viper.GetString(profileKey+".dflash") != "" {
			spec = ui.SuccessStyle.Render("dflash")
		}
		if containsFlag(flags, "draft-mtp") || viper.GetString(profileKey+".mtp_drafter") != "" {
			spec = ui.SuccessStyle.Render("mtp")
		}
		pType := profileType(name)
		portStr := "-"
		if p := viper.GetInt(profileKey + ".port"); p > 0 {
			portStr = fmt.Sprintf("%d", p)
		} else if strata.IsProfile(name) {
			portStr = fmt.Sprintf("%d", strata.ProfilePort(name))
		}

		row := []string{name, backend, pType, portStr, spec, repo, model, vision}
		if hasCustomBin {
			if bin != "" {
				row = append(row, bin)
			} else {
				row = append(row, "-")
			}
		}
		tbl.AddRow(row...)
	}

	tbl.Print()
	return nil
}
