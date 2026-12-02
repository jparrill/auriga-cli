package profile

import (
	"github.com/jparrill/auriga-cli/internal/modelassets"
	"github.com/spf13/cobra"
)

func newProfileSyncCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Download missing GGUF/mmproj for existing profiles",
		Long: `Sync profile files by downloading missing GGUFs and mmproj files.
Without --name, syncs all profiles. With --name, syncs only the specified profile.
Profiles with a repo are downloaded from Hugging Face; profiles without one
report missing files for manual provisioning.`,
		RunE: func(cmd *cobra.Command, args []string) error { return modelassets.Sync(name) },
	}
	cmd.Flags().StringVar(&name, "name", "", "Sync only this profile")
	return cmd
}
