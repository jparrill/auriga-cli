package benchmark

import (
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
	bench "github.com/jparrill/auriga-cli/internal/benchmark"
	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newBenchmarkCompareCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "compare <run-A> <run-B>",
		Short: "Compare results between two benchmark runs",
		Long: `Side-by-side comparison of two benchmark runs showing pass/fail deltas,
time differences, and regressions.

Examples:
  auriga benchmark compare latest 2026-07-10_1430
  auriga benchmark compare 2026-07-12_0900 2026-07-12_1400`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBenchmarkCompare(cmd.OutOrStdout(), args[0], args[1])
		},
	}

	return cmd
}

type comparisonRow struct {
	suite   string
	taskID  string
	backend string
	resultA *bench.Result
	resultB *bench.Result
}

func runBenchmarkCompare(out io.Writer, runA, runB string) error {
	resultsDir := config.ExpandHome(viper.GetString("benchmark.results_dir"))

	dirA := resolveRunDir(resultsDir, runA)
	if dirA == "" {
		return fmt.Errorf("run %q not found in %s", runA, resultsDir)
	}
	dirB := resolveRunDir(resultsDir, runB)
	if dirB == "" {
		return fmt.Errorf("run %q not found in %s", runB, resultsDir)
	}

	resultsA, err := bench.LoadSummary(dirA)
	if err != nil {
		return fmt.Errorf("cannot load run A (%s): %w", runA, err)
	}
	resultsB, err := bench.LoadSummary(dirB)
	if err != nil {
		return fmt.Errorf("cannot load run B (%s): %w", runB, err)
	}

	rows := buildComparison(resultsA, resultsB)
	return printComparison(out, rows, filepath.Base(dirA), filepath.Base(dirB))
}

func resultKey(r bench.Result) string {
	return fmt.Sprintf("%s__%s__%s", r.Suite, r.TaskID, r.Backend)
}

func buildComparison(a, b []bench.Result) []comparisonRow {
	mapA := make(map[string]*bench.Result)
	for i := range a {
		mapA[resultKey(a[i])] = &a[i]
	}

	mapB := make(map[string]*bench.Result)
	for i := range b {
		mapB[resultKey(b[i])] = &b[i]
	}

	seen := make(map[string]bool)
	var rows []comparisonRow

	for _, r := range a {
		key := resultKey(r)
		if seen[key] {
			continue
		}
		seen[key] = true
		row := comparisonRow{
			suite:   r.Suite,
			taskID:  r.TaskID,
			backend: r.Backend,
			resultA: mapA[key],
			resultB: mapB[key],
		}
		rows = append(rows, row)
	}

	for _, r := range b {
		key := resultKey(r)
		if seen[key] {
			continue
		}
		seen[key] = true
		rows = append(rows, comparisonRow{
			suite:   r.Suite,
			taskID:  r.TaskID,
			backend: r.Backend,
			resultA: nil,
			resultB: mapB[key],
		})
	}

	return rows
}

func deltaSymbol(row comparisonRow) string {
	if row.resultA == nil {
		return ui.AccentStyle.Render("new")
	}
	if row.resultB == nil {
		return ui.MutedStyle.Render("gone")
	}
	if row.resultA.Success == row.resultB.Success {
		return ui.MutedStyle.Render("=")
	}
	if !row.resultA.Success && row.resultB.Success {
		return ui.SuccessStyle.Render("+")
	}
	return ui.ErrorStyle.Render("-")
}

func passSymbol(r *bench.Result) string {
	if r == nil {
		return ui.MutedStyle.Render("—")
	}
	if r.Success {
		return ui.StatusText("passed")
	}
	return ui.StatusText("failed")
}

func timeStr(r *bench.Result) string {
	if r == nil {
		return ui.MutedStyle.Render("—")
	}
	return formatDuration(r.Duration, false)
}

func formatDuration(seconds int, signed bool) string {
	sign := ""
	if signed && seconds > 0 {
		sign = "+"
	} else if signed && seconds < 0 {
		sign = "-"
	}
	seconds = absInt(seconds)
	if seconds < 60 {
		return fmt.Sprintf("%s%ds", sign, seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%s%dm%02ds", sign, seconds/60, seconds%60)
	}
	return fmt.Sprintf("%s%dh%02dm", sign, seconds/3600, (seconds%3600)/60)
}

func resultStr(r *bench.Result) string {
	if r == nil {
		return ui.MutedStyle.Render("—")
	}
	return fmt.Sprintf("%s %s", passSymbol(r), timeStr(r))
}

func profileLabel(runName, suite string, result *bench.Result) string {
	name := filepath.Base(runName)
	name = strings.TrimPrefix(name, suite+"-")
	name = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}_\d{4}$`).ReplaceAllString(name, "")
	if name == filepath.Base(runName) && result != nil {
		name = strings.TrimSuffix(filepath.Base(result.Model), filepath.Ext(result.Model))
	}
	return name
}

func comparisonProfile(rows []comparisonRow, runName string, first bool) string {
	for _, row := range rows {
		result := row.resultB
		if first {
			result = row.resultA
		}
		if result != nil {
			return profileLabel(runName, row.suite, result)
		}
	}
	return profileLabel(runName, "", nil)
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func winner(row comparisonRow, profileA, profileB string) string {
	if row.resultA == nil {
		return profileB + " (only)"
	}
	if row.resultB == nil {
		return profileA + " (only)"
	}
	if row.resultA.Success != row.resultB.Success {
		if row.resultA.Success {
			return fmt.Sprintf("%s (%s)", profileA, formatDuration(row.resultA.Duration-row.resultB.Duration, true))
		}
		return fmt.Sprintf("%s (%s)", profileB, formatDuration(row.resultB.Duration-row.resultA.Duration, true))
	}
	if row.resultA.Duration == row.resultB.Duration {
		return "tie"
	}
	if row.resultA.Duration < row.resultB.Duration {
		return fmt.Sprintf("%s (%s)", profileA, formatDuration(row.resultA.Duration-row.resultB.Duration, true))
	}
	return fmt.Sprintf("%s (%s)", profileB, formatDuration(row.resultB.Duration-row.resultA.Duration, true))
}

func printComparison(out io.Writer, rows []comparisonRow, nameA, nameB string) error {
	if len(rows) == 0 {
		return ui.Message(out, "", "No results to compare")
	}

	if err := ui.PrintFields(out, "Benchmark comparison", ui.OrderedParam{Key: "Run A", Value: nameA},
		ui.OrderedParam{Key: "Run B", Value: nameB}); err != nil {
		return err
	}

	profileA := comparisonProfile(rows, nameA, true)
	profileB := comparisonProfile(rows, nameB, false)
	if err := printComparisonSummary(out, rows, profileA, profileB); err != nil {
		return err
	}

	tbl := ui.NewTable("Per-problem comparison", "BENCHMARK", "TASK", "RUNTIME", "RUN A", "RUN B", "WINNER")
	for _, row := range rows {
		tbl.AddRow(row.suite, row.taskID, row.backend, resultStr(row.resultA), resultStr(row.resultB),
			winner(row, "A: "+profileA, "B: "+profileB))
	}
	return tbl.PrintTo(out)
}

func printComparisonSummary(out io.Writer, rows []comparisonRow, profileA, profileB string) error {
	var passA, failA, passB, failB, improved, regressed int
	var timeA, timeB int

	for _, row := range rows {
		if row.resultA != nil {
			if row.resultA.Success {
				passA++
			} else {
				failA++
			}
			timeA += row.resultA.Duration
		}
		if row.resultB != nil {
			if row.resultB.Success {
				passB++
			} else {
				failB++
			}
			timeB += row.resultB.Duration
		}
		if row.resultA != nil && row.resultB != nil {
			if !row.resultA.Success && row.resultB.Success {
				improved++
			}
			if row.resultA.Success && !row.resultB.Success {
				regressed++
			}
		}
	}

	totalA := passA + failA
	totalB := passB + failB
	rateA := float64(0)
	rateB := float64(0)
	if totalA > 0 {
		rateA = float64(passA) / float64(totalA) * 100
	}
	if totalB > 0 {
		rateB = float64(passB) / float64(totalB) * 100
	}

	rateDelta := rateB - rateA
	passedDelta := passB - passA
	timeDelta := timeB - timeA

	tbl := ui.NewTable("Summary", "RUN", "PROFILE", "PASS RATE", "PASSED", "TIME")
	tbl.AddRow("A", profileA, fmt.Sprintf("%.1f%%", rateA), fmt.Sprintf("%d/%d", passA, totalA), formatDuration(timeA, false))
	tbl.AddRow("B", profileB, fmt.Sprintf("%.1f%%", rateB), fmt.Sprintf("%d/%d", passB, totalB), formatDuration(timeB, false))
	tbl.AddRow("B − A", "", deltaStyle(rateDelta).Render(fmt.Sprintf("%+.1fpp", rateDelta)),
		deltaStyle(float64(passedDelta)).Render(fmt.Sprintf("%+d/%+d", passedDelta, totalB-totalA)),
		deltaStyle(-float64(timeDelta)).Render(formatDuration(timeDelta, true)))
	if err := tbl.PrintTo(out); err != nil {
		return err
	}
	return ui.PrintFields(out, "Task outcomes",
		ui.OrderedParam{Key: "Compared", Value: fmt.Sprint(len(rows))},
		ui.OrderedParam{Key: "Improved", Value: deltaStyle(float64(improved)).Render(fmt.Sprint(improved))},
		ui.OrderedParam{Key: "Regressed", Value: deltaStyle(-float64(regressed)).Render(fmt.Sprint(regressed))})
}

func deltaStyle(improvement float64) lipgloss.Style {
	switch {
	case improvement > 0:
		return ui.SuccessStyle
	case improvement < 0:
		return ui.ErrorStyle
	default:
		return ui.MutedStyle
	}
}
