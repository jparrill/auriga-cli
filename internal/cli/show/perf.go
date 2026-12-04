package show

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/perf"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newShowPerfCmd() *cobra.Command {
	var withPerplexity bool
	cmd := &cobra.Command{
		Use:   "perf [profile-name]",
		Short: "Measure running inference instances",
		Long: `Report time to first content, prompt and generation throughput,
and optional llama-server perplexity. A named profile must be running.

Examples:
  auriga show perf
  auriga show perf qwen3.8-27b
  auriga show perf --ppl`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			return runObservedPerf(cmd.Context(), name, withPerplexity)
		},
	}
	cmd.Flags().BoolVar(&withPerplexity, "ppl", false, "Run perplexity measurement if not cached")
	return cmd
}

type perfResult struct {
	Target     instances.Instance
	TTFT       time.Duration
	NoThink    perf.BenchResult
	Think      perf.BenchResult
	Perplexity *perf.PerplexityResult
	Error      string
}

func runObservedPerf(ctx context.Context, profile string, withPerplexity bool) error {
	inventory := instances.Observe(ctx)
	targets := inventory.Instances
	if profile != "" {
		target, err := inventory.ForProfile(profile)
		if err != nil {
			return err
		}
		targets = []instances.Instance{target}
	}
	if len(targets) == 0 {
		ui.Warn("No running inference instances found")
		return nil
	}
	results := make([]perfResult, 0, len(targets))
	var firstError string
	for _, target := range targets {
		result := measureInstance(ctx, target, withPerplexity)
		results = append(results, result)
		if firstError == "" {
			firstError = result.Error
		}
	}
	printPerfResults(results)
	if firstError != "" {
		return fmt.Errorf("performance measurement failed: %s", firstError)
	}
	return nil
}

func measureInstance(ctx context.Context, target instances.Instance, withPerplexity bool) perfResult {
	r := perfResult{Target: target}
	endpoint, err := target.ReadyEndpoint()
	if err != nil {
		r.Error = err.Error()
		return r
	}
	ui.Info(fmt.Sprintf("Testing %s (port %d)...", ui.ValueOrDash(target.Profile), target.Port))
	ui.Info("  warmup...")
	if warmup := perf.MeasureOnce(ctx, endpoint, false); warmup.Error != "" {
		r.Error = warmup.Error
		return r
	}
	r.TTFT = perf.MeasureTTFTAt(ctx, endpoint)
	if r.TTFT == 0 {
		r.Error = "stream returned no content for TTFT"
		return r
	}
	ui.Info(fmt.Sprintf("  no-think (%d runs)...", perf.Iterations))
	r.NoThink = perf.Measure(ctx, endpoint, false, perf.Iterations)
	if r.NoThink.Error != "" {
		r.Error = r.NoThink.Error
		return r
	}
	ui.Info(fmt.Sprintf("  think (%d runs)...", perf.Iterations))
	r.Think = perf.Measure(ctx, endpoint, true, perf.Iterations)
	r.Error = r.Think.Error
	if r.Error == "" && target.Backend == "llama-server" {
		r.Perplexity = resolvePerplexity(target.Profile, target.Model, withPerplexity)
	}
	return r
}

func resolvePerplexity(profile, modelFile string, withPerplexity bool) *perf.PerplexityResult {
	if cached, ok := perf.GetCachedPerplexity(modelFile); ok {
		return &cached
	}
	if !withPerplexity {
		return nil
	}
	if !perf.PerplexityBinExists() {
		ui.Warn("llama-perplexity binary not found, skipping perplexity")
		return nil
	}
	if !perf.DatasetExists() {
		ui.Warn("wikitext-2 dataset not found, skipping perplexity")
		return nil
	}
	modelPath := filepath.Join(llamaserver.GGUFDir(), modelFile)
	if _, err := os.Stat(modelPath); err != nil {
		if configModel := viper.GetString(fmt.Sprintf("profiles.%s.model", profile)); configModel != "" {
			modelPath = filepath.Join(llamaserver.GGUFDir(), configModel)
		}
	}
	ui.Info("  perplexity (this takes 5-15 minutes)...")
	result, err := perf.RunPerplexity(modelPath)
	if err != nil {
		ui.Warn(fmt.Sprintf("perplexity failed: %v", err))
		return nil
	}
	return &result
}

func printPerfResults(results []perfResult) {
	tbl := ui.NewTable("Performance", "PROFILE", "TYPE", "PORT", "RUNTIME", "MODEL", "BINARY", "SPEC",
		"TTFT", "PROMPT", "NO-THINK GEN", "THINK GEN", "PPL")
	issues := ui.NewTable("Measurement issues", "PROFILE", "STATUS", "DETAIL")
	for _, r := range results {
		t := r.Target
		values := []string{ui.ValueOrDash(t.Profile), ui.ValueOrDash(t.Type), ui.FormatPort(t.Port),
			t.Backend, ui.ValueOrDash(t.Model), ui.ValueOrDash(t.Binary), ui.ValueOrDash(t.Spec)}
		if r.Error != "" {
			tbl.AddRow(append(values, "-", "-", "-", "-", "-")...)
			issues.AddRow(ui.ValueOrDash(t.Profile), "error", r.Error)
			continue
		}
		tbl.AddRow(append(values, fmt.Sprintf("%dms", r.TTFT.Milliseconds()),
			fmtTokS(r.NoThink.PromptTokPerSec, r.NoThink.Error), fmtTokSRange(r.NoThink),
			fmtTokSRange(r.Think), fmtPerplexity(r.Perplexity))...)
	}
	tbl.Print()
	if len(issues.Rows) > 0 {
		issues.Print()
	}
}

func fmtPerplexity(p *perf.PerplexityResult) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%.4f ±%.4f", p.Score, p.StdDev)
}

func fmtTokS(tokPerSec float64, err string) string {
	if err != "" {
		return "error"
	}
	if tokPerSec <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f tok/s", tokPerSec)
}

func fmtTokSRange(b perf.BenchResult) string {
	if b.Error != "" || b.GenerationTokPerSec <= 0 || b.GenMin == b.GenMax {
		return fmtTokS(b.GenerationTokPerSec, b.Error)
	}
	return fmt.Sprintf("%.1f (%.1f-%.1f)", b.GenerationTokPerSec, b.GenMin, b.GenMax)
}
