package benchmark

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	bench "github.com/jparrill/auriga-cli/internal/benchmark"
	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newBenchmarkShowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show [run]",
		Short: "Show detailed results for a benchmark run",
		Long: `Show per-problem results and performance metrics for a benchmark run.

Examples:
  auriga benchmark show                     # Latest run
  auriga benchmark show 2026-09-08_0956     # Specific run`,
		RunE: func(cmd *cobra.Command, args []string) error {
			run := "latest"
			if len(args) > 0 {
				run = args[0]
			}
			return runBenchmarkShow(cmd.OutOrStdout(), run)
		},
	}
	return cmd
}

func runBenchmarkShow(out io.Writer, run string) error {
	resultsDir := config.ExpandHome(viper.GetString("benchmark.results_dir"))
	runDir := resolveRunDir(resultsDir, run)
	if runDir == "" {
		return fmt.Errorf("run %q not found in %s", run, resultsDir)
	}

	results, err := bench.LoadSummary(runDir)
	if err != nil {
		return fmt.Errorf("cannot load results in %s: %w", runDir, err)
	}

	if len(results) == 0 {
		return ui.Message(out, "", "No results in this run")
	}

	for i := range results {
		results[i].Model = filepath.Base(results[i].Model)
	}

	if err := ui.PrintFields(out, "Benchmark run",
		ui.OrderedParam{Key: "Run", Value: filepath.Base(runDir)},
		ui.OrderedParam{Key: "Directory", Value: runDir}); err != nil {
		return err
	}
	return bench.PrintSummary(out, results)
}

func resolveRunDir(resultsDir, run string) string {
	if run == "latest" {
		latestLink := filepath.Join(resultsDir, "latest")
		target, err := os.Readlink(latestLink)
		if err != nil {
			return ""
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(resultsDir, target)
		}
		return target
	}

	dir := filepath.Join(resultsDir, run)
	if _, err := os.Stat(dir); err == nil {
		return dir
	}

	entries, err := os.ReadDir(resultsDir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() && strings.Contains(e.Name(), run) {
			return filepath.Join(resultsDir, e.Name())
		}
	}
	return ""
}
