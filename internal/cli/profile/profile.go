package profile

import (
	"github.com/spf13/cobra"
)

func NewProfileCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "Manage inference profiles and their assets",
		Long: `Configure profiles and start them with a supported inference backend.
GGUF profile creation can resolve the model and optional projector from Hugging Face.

Examples:
  auriga profile create gemma4-12b-vision --repo unsloth/gemma-4-12b-it-GGUF --vision
  auriga profile create qwen3.6 --repo unsloth/Qwen3.6-35B-A3B-GGUF
  auriga profile create custom --repo unsloth/Qwen3-30B-A3B-GGUF --model Qwen3-30B-A3B-Q4_K_M.gguf
  auriga profile list
  auriga profile show gemma4-12b-vision
  auriga profile serve gemma4-12b-vision --slot 1
  auriga profile stop
  auriga profile delete gemma4-12b-vision`,
	}

	cmd.AddCommand(newProfileCreateCmd())
	cmd.AddCommand(newProfileSetupCmd())
	cmd.AddCommand(newProfileSyncCmd())
	cmd.AddCommand(newProfileListCmd())
	cmd.AddCommand(newProfileShowCmd())
	cmd.AddCommand(newProfileServeCmd())
	cmd.AddCommand(newProfileStopCmd())
	cmd.AddCommand(newProfileSwitchCmd())
	cmd.AddCommand(newProfileDeleteCmd())
	cmd.AddCommand(newProfilePruneCmd())
	cmd.AddCommand(newProfileValidateCmd())

	return cmd
}
