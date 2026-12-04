package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jparrill/auriga-cli/internal/cli/benchmark"
	"github.com/jparrill/auriga-cli/internal/cli/model"
	"github.com/jparrill/auriga-cli/internal/cli/profile"
	"github.com/jparrill/auriga-cli/internal/cli/ps"
	"github.com/jparrill/auriga-cli/internal/cli/show"
	"github.com/jparrill/auriga-cli/internal/cli/sweep"
	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func init() {
	cobra.AddTemplateFunc("aurigaHelpHeadings", styleHelpHeadings)
}

func NewRootCmd() *cobra.Command {
	var cfgFile string
	cmd := &cobra.Command{
		Use:   "auriga",
		Short: "AI server management CLI for auriga",
		Long: `Manage LLM models, benchmarks, and development workflows on the auriga AI server.

Examples:
  auriga model list                          # List all Ollama + GGUF models
  auriga model list --backend ollama         # Ollama models only
  auriga model ensure                        # Download missing models
  auriga model create --name my-model --gguf Qwen3.6.gguf

  auriga profile create mymodel --repo unsloth/gemma-4-12b-it-GGUF --vision
  auriga profile list                        # List configured profiles
  auriga profile serve qwen3.6-vision --slot 1  # Start a profile in an empty slot
  auriga profile stop                          # Stop managed inference instances

  auriga benchmark list                      # List all benchmark runs
  auriga benchmark show                      # Show latest run details

  auriga ps                                  # Show running components`,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			ui.InitLogger(config.Verbose)
			return initViper(cfgFile)
		},
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	cmd.PersistentFlags().BoolVarP(&config.Verbose, "verbose", "v", false, "Enable debug logging")
	cmd.PersistentFlags().BoolVar(&config.DryRun, "dry-run", false, "Print commands without executing")
	cmd.PersistentFlags().BoolVarP(&config.Yes, "yes", "y", false, "Skip confirmation prompts")

	cmd.PersistentFlags().StringVar(&cfgFile, "config", "", "Config file (default ~/.config/auriga/config.yaml)")

	cmd.AddCommand(newVersionCmd())
	cmd.AddCommand(profile.NewProfileCmd())
	cmd.AddCommand(model.NewModelCmd())
	cmd.AddCommand(benchmark.NewBenchmarkCmd())
	cmd.AddCommand(ps.NewPsCmd())
	cmd.AddCommand(show.NewShowCmd())
	cmd.AddCommand(sweep.NewSweepCmd())
	cmd.SetHelpTemplate(`{{with (or .Long .Short)}}{{aurigaHelpHeadings $.OutOrStdout (. | trimTrailingWhitespaces)}}

{{end}}{{if or .Runnable .HasSubCommands}}{{aurigaHelpHeadings .OutOrStdout .UsageString}}{{end}}`)

	return cmd
}

func styleHelpHeadings(out io.Writer, text string) string {
	if !ui.IsTerminal(out) {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		switch line {
		case "Usage:", "Aliases:", "Examples:", "Available Commands:", "Additional Commands:",
			"Flags:", "Global Flags:", "Additional help topics:":
			lines[i] = ui.SectionTitle(line)
		}
	}
	return strings.Join(lines, "\n")
}

func initViper(cfgFile string) error {
	if cfgFile != "" {
		viper.SetConfigFile(cfgFile)
	} else {
		viper.SetConfigName("config")
		viper.SetConfigType("yaml")
		viper.AddConfigPath(config.ExpandHome("~/.config/auriga"))
		viper.AddConfigPath(".")
	}

	viper.AutomaticEnv()
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))

	// Legacy env vars (compatible with Python scripts .envrc)
	viper.BindEnv("ollama.host", "OLLAMA_HOST")
	viper.BindEnv("ollama.models", "OLLAMA_MODELS")
	viper.BindEnv("ollama.models_dir", "OLLAMA_MODELS_DIR")
	viper.BindEnv("llama_server.host", "LLAMA_SERVER_HOST")
	viper.BindEnv("llama_server.bin", "LLAMA_SERVER_BIN")
	viper.BindEnv("llama_server.gguf_dir", "LLAMA_SERVER_GGUF_DIR")
	viper.BindEnv("llama_server.quant", "LLAMA_SERVER_QUANT")
	viper.BindEnv("llama_server.models", "LLAMA_SERVER_MODELS")
	viper.BindEnv("benchmark.max_tokens", "BENCH_MAX_TOKENS")
	viper.BindEnv("benchmark.max_retries", "BENCH_MAX_RETRIES")
	viper.BindEnv("benchmark.gen_timeout", "BENCH_GEN_TIMEOUT")
	viper.BindEnv("benchmark.results_dir", "BENCH_RESULTS_DIR")
	viper.BindEnv("benchmark.plan_file", "BENCH_PLAN_FILE")
	viper.BindEnv("benchmark.source_html", "BENCH_SOURCE_HTML")
	viper.BindEnv("benchmark.benchmarks_json", "BENCH_BENCHMARKS_JSON")

	// Defaults
	viper.SetDefault("ollama.host", config.DefaultOllamaHost)
	viper.SetDefault("ollama.models_dir", config.DefaultOllamaModelsDir)
	viper.SetDefault("llama_server.host", config.DefaultLlamaServerHost)
	viper.SetDefault("llama_server.bin", config.DefaultLlamaServerBin)
	viper.SetDefault("llama_server.gguf_dir", config.DefaultGGUFDir)
	viper.SetDefault("llama_server.mmproj_dir", config.DefaultMMProjDir)
	viper.SetDefault("llama_server.quant", config.DefaultQuant)
	viper.SetDefault("llama_server.slot_1_port", 8090)
	viper.SetDefault("llama_server.slot_2_port", 8091)
	viper.SetDefault("llama_server.ctx_size", 131072)
	viper.SetDefault("benchmark.results_dir", config.DefaultResultsDir)
	viper.SetDefault("benchmark.max_tokens", 32768)
	viper.SetDefault("benchmark.max_retries", 5)
	viper.SetDefault("benchmark.gen_timeout", 900)

	if err := viper.ReadInConfig(); err != nil {
		var missing viper.ConfigFileNotFoundError
		if cfgFile != "" || !errors.As(err, &missing) {
			return fmt.Errorf("load Auriga configuration: %w", err)
		}
	}
	return nil
}
