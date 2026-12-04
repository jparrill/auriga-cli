package benchmark

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	bench "github.com/jparrill/auriga-cli/internal/benchmark"
	_ "github.com/jparrill/auriga-cli/internal/benchmark/formats" // register formats
	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type runOpts struct {
	Profile     string
	Slot        int
	Suite       string
	GenTimeout  int
	Temperature float64
	Resume      string
	RetryFailed bool
}

func newBenchmarkRunCmd() *cobra.Command {
	opts := &runOpts{}

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run benchmark suite against a slot or profile",
		Long: `Run a benchmark suite against a running inference slot or profile.

The slot must already have a model loaded. The model is auto-detected
from the running instance.

Examples:
  auriga benchmark run --slot 1                        # Default suite on slot 1
  auriga benchmark run --slot 2 --suite humaneval      # HumanEval on slot 2
  auriga benchmark run --slot 1 --timeout 3600         # 1h timeout
  auriga benchmark run --slot 1 --suite humaneval --resume latest  # Resume interrupted run
  auriga benchmark run --profile edge0-120b-strata --suite gsm8k`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBenchmarkRun(cmd.Context(), opts)
		},
	}

	cmd.Flags().IntVar(&opts.Slot, "slot", 0, "Slot to benchmark (1 or 2, alternative to --profile)")
	cmd.Flags().StringVar(&opts.Suite, "suite", "", "Benchmark suite to run (default: legacy webgen)")
	cmd.Flags().IntVar(&opts.GenTimeout, "timeout", 0, "Generation timeout in seconds (default from config)")
	cmd.Flags().Float64Var(&opts.Temperature, "temperature", 0.3, "LLM sampling temperature (0.0 = deterministic)")
	cmd.Flags().StringVar(&opts.Resume, "resume", "", "Resume interrupted run ('latest' or timestamp)")
	cmd.Flags().BoolVar(&opts.RetryFailed, "retry-failed", false, "Re-execute failed problems when resuming")
	cmd.Flags().StringVar(&opts.Profile, "profile", "", "Profile to benchmark (alternative to --slot)")
	cmd.MarkFlagsMutuallyExclusive("slot", "profile")
	cmd.MarkFlagsOneRequired("slot", "profile")

	return cmd
}

func runBenchmarkRun(ctx context.Context, opts *runOpts) error {
	if opts.Profile == "" && opts.Slot != 1 && opts.Slot != 2 {
		return fmt.Errorf("--slot must be 1 or 2, got %d", opts.Slot)
	}

	inventory := instances.Observe(ctx)
	var instance instances.Instance
	var err error
	if opts.Profile != "" {
		if len(viper.GetStringMap("profiles."+opts.Profile)) == 0 {
			return fmt.Errorf("profile %q not found", opts.Profile)
		}
		instance, err = inventory.ForProfile(opts.Profile)
	} else {
		instance, err = inventory.ForSlot(opts.Slot)
	}
	if err != nil {
		return err
	}
	endpoint, err := instance.ReadyEndpoint()
	if err != nil {
		return err
	}
	host := endpoint.URL
	profileName := instance.Profile
	slotLabel := fmt.Sprintf("- (port %d)", instance.Port)
	if slot := inventory.Slot(instance.Port); slot > 0 {
		slotLabel = fmt.Sprintf("%d (port %d)", slot, instance.Port)
	}

	resultsDir := config.ExpandHome(viper.GetString("benchmark.results_dir"))
	maxRetries := viper.GetInt("benchmark.max_retries")
	maxTokens := viper.GetInt("benchmark.max_tokens")
	genTimeout := viper.GetInt("benchmark.gen_timeout")

	if opts.GenTimeout > 0 {
		genTimeout = opts.GenTimeout
	}

	var resumeDir string
	if opts.Resume != "" {
		resumeDir = resolveRunDir(resultsDir, opts.Resume)
		if resumeDir == "" {
			return fmt.Errorf("run %q not found in %s", opts.Resume, resultsDir)
		}
	}

	suiteName := opts.Suite
	if suiteName == "" {
		suiteName = "(legacy webgen)"
	}

	resumeLabel := "-"
	if resumeDir != "" {
		resumeLabel = filepath.Base(resumeDir)
	}

	runLabel := time.Now().Format("2006-01-02_1504")
	if resumeDir != "" {
		runLabel = filepath.Base(resumeDir)
	}

	params := []ui.OrderedParam{
		{Key: "Run", Value: runLabel},
		{Key: "Profile", Value: ui.ValueOrDash(profileName)},
		{Key: "Slot", Value: slotLabel},
		{Key: "Suite", Value: suiteName},
		{Key: "Host", Value: host},
		{Key: "Timeout", Value: fmt.Sprintf("%ds", genTimeout)},
		{Key: "Max retries", Value: fmt.Sprintf("%d", maxRetries)},
		{Key: "Results", Value: resultsDir},
		{Key: "Resume", Value: resumeLabel},
	}

	confirmed, err := ui.ConfirmOperationOrdered("Run Benchmark", params, "", config.Yes)
	if err != nil || !confirmed {
		return err
	}

	cfg := bench.RunConfig{
		Context:     ctx,
		MaxRetries:  maxRetries,
		MaxTokens:   maxTokens,
		GenTimeout:  time.Duration(genTimeout) * time.Second,
		ResultsDir:  resultsDir,
		Host:        host,
		Endpoint:    &endpoint,
		Temperature: opts.Temperature,
		SuiteName:   opts.Suite,
		ResumeDir:   resumeDir,
		RetryFailed: opts.RetryFailed,
		ProfileName: profileName,
		PlanFile:    config.ExpandHome(viper.GetString("benchmark.plan_file")),
		SourceHTML:  config.ExpandHome(viper.GetString("benchmark.source_html")),
		Benchmarks:  config.ExpandHome(viper.GetString("benchmark.benchmarks_json")),
	}

	results, err := bench.RunAll(cfg)
	if err != nil {
		return err
	}

	return bench.PrintSummary(os.Stdout, results)
}
