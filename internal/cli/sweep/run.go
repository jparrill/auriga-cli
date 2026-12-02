package sweep

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/cli/profile"
	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/modelassets"
	"github.com/jparrill/auriga-cli/internal/perf"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

func newSweepRunCmd() *cobra.Command {
	var configFile string
	var format string
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Execute a parameter sweep",
		Long: `Run a full parameter sweep from a config file. This modifies the auriga config,
restarts the server for each combination, and benchmarks performance.

The original config is backed up and restored after the sweep completes.
Handles SIGINT/SIGTERM gracefully: restores config and saves partial results.

Output format: json (default) or csv.

Example:
  auriga sweep run --config sweep.yaml
  auriga sweep run --config sweep.yaml --format csv`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := GetReportWriter(format); err != nil {
				return err
			}
			return runSweep(configFile, format)
		},
	}
	cmd.Flags().StringVar(&configFile, "config", "", "Path to sweep config YAML")
	cmd.Flags().StringVar(&format, "format", "json", "Output format: json or csv")
	cmd.MarkFlagRequired("config")
	return cmd
}

func runSweep(configPath, format string) error {
	cfg, err := loadSweepConfig(configPath)
	if err != nil {
		return err
	}

	issues := validateSweepConfig(cfg)
	var validationErrors []string
	for _, issue := range issues {
		if issue.Level == "error" {
			validationErrors = append(validationErrors, issue.Message)
		}
	}
	if len(validationErrors) > 0 {
		for _, e := range validationErrors {
			ui.Warn(fmt.Sprintf("  ✗ %s", e))
		}
		return fmt.Errorf("validation failed: %d error(s)", len(validationErrors))
	}

	combos := cartesianProduct(cfg)
	if len(combos) == 0 {
		ui.Warn("No combinations to test")
		return nil
	}

	profileKey := fmt.Sprintf("profiles.%s", cfg.Profile)
	if backend := viper.GetString(profileKey + ".backend"); backend != "" && backend != "llama-server" {
		return fmt.Errorf("profile %q does not support llama-server sweep parameters", cfg.Profile)
	}
	model := viper.GetString(profileKey + ".model")
	modelDisplay := filepath.Base(model)
	if parts := modelassets.SplitFiles(filepath.Base(model)); parts != nil {
		modelDisplay = fmt.Sprintf("%s (%d parts)", modelDisplay, len(parts))
	}
	profileType := viper.GetString(profileKey + ".type")
	if profileType == "" {
		profileType = "dense"
	}
	healthTimeoutMin := float64(viper.GetInt("llama_server.health_timeout")) / 60.0
	if healthTimeoutMin < 1.5 {
		healthTimeoutMin = 1.5
	}
	estMinutes := float64(len(combos)) * (healthTimeoutMin + 3.0)
	hostname, _ := os.Hostname()

	port := resolvePort(cfg)
	if viper.IsSet(profileKey+".port") && viper.GetInt(profileKey+".port") != port {
		return fmt.Errorf("profile %q has an incompatible pinned port for slot %d", cfg.Profile, cfg.Slot)
	}
	slotDisplay := fmt.Sprintf("%d (port %d)", cfg.Slot, port)

	params := []ui.OrderedParam{
		{Key: "Profile", Value: cfg.Profile},
		{Key: "Slot", Value: slotDisplay},
		{Key: "Type", Value: profileType},
		{Key: "Model", Value: modelDisplay},
		{Key: "Combinations", Value: fmt.Sprintf("%d", len(combos))},
		{Key: "Iterations/combo", Value: fmt.Sprintf("%d", cfg.Iterations)},
		{Key: "Est. runtime", Value: fmt.Sprintf("~%.0fmin", estMinutes)},
	}

	if config.DryRun {
		ui.Info("Dry run — showing combinations without executing")
		for i, combo := range combos {
			ui.Info(fmt.Sprintf("  [%d/%d] %s", i+1, len(combos), comboLabel(combo)))
		}
		return nil
	}

	confirmed, err := ui.ConfirmOperationOrdered("Run parameter sweep", params, "", config.Yes)
	if err != nil || !confirmed {
		return nil
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	var results []SweepResult
	baseFlags := viper.GetStringSlice(profileKey + ".flags")
	sweepStart := time.Now()
	abort := newAbortTracker(2)
	sweepErr := profile.TuneProfile(ctx, cfg.Profile, cfg.Slot, func(start func(string, []string) (instances.Instance, error)) error {
		for i, combo := range combos {
			if err := ctx.Err(); err != nil {
				return err
			}
			started := time.Now()
			result := SweepResult{Index: i, Overrides: flattenCombo(combo), ResolvedFlags: trialFlags(baseFlags, combo)}
			label := fmt.Sprintf("[%d/%d] %s", i+1, len(combos), comboLabel(combo))
			err := ui.WithSpinner(label, func() error {
				trial, err := start(combo.ProfileFields["bin"], result.ResolvedFlags)
				if err != nil {
					return err
				}
				return measureTrial(ctx, trial, cfg.Iterations, &result)
			})
			result.DurationMs = time.Since(started).Milliseconds()
			if err != nil {
				result.Error = err.Error()
				ui.Warn(fmt.Sprintf("%s — %v", label, err))
			} else {
				ui.Ok(label)
				abort.recordSuccess()
			}
			results = append(results, result)
			if err != nil && abort.recordFailure() {
				return fmt.Errorf("sweep stopped after two consecutive failures: %w", err)
			}
		}
		return nil
	})

	printSweepResults(results, cfg)

	report := &SweepReport{
		Profile:       cfg.Profile,
		Model:         model,
		Hostname:      hostname,
		Timestamp:     sweepStart.Format(time.RFC3339),
		TotalDuration: time.Since(sweepStart).Milliseconds(),
		Results:       results,
		Complete:      sweepErr == nil && len(results) == len(combos),
	}
	reportPath, err := saveSweepReport(report, format, sweepStart)
	if err != nil {
		ui.Warn(fmt.Sprintf("Failed to save report: %v", err))
	} else {
		ui.Ok(fmt.Sprintf("Report saved to %s", reportPath))
	}

	return errors.Join(sweepErr, err)
}

func measureTrial(ctx context.Context, trial instances.Instance, iterations int, result *SweepResult) error {
	endpoint, err := trial.ReadyEndpoint()
	if err != nil {
		return err
	}
	_ = perf.MeasureOnce(ctx, endpoint, false) // Preserve the sweep's best-effort warmup.
	result.TTFT = perf.MeasureTTFTAt(ctx, endpoint).Milliseconds()
	if iterations <= 0 {
		iterations = perf.Iterations
	}
	noThink := perf.Measure(ctx, endpoint, false, iterations)
	think := perf.Measure(ctx, endpoint, true, iterations)
	result.Prompt = noThink.PromptTokPerSec
	result.NoThink = BenchData{Median: noThink.GenerationTokPerSec, Min: noThink.GenMin, Max: noThink.GenMax}
	result.Think = BenchData{Median: think.GenerationTokPerSec, Min: think.GenMin, Max: think.GenMax}
	if noThink.Error != "" {
		return errors.New(noThink.Error)
	}
	if think.Error != "" {
		return errors.New(think.Error)
	}
	return nil
}

func cartesianProduct(cfg SweepConfig) []Combination {
	type dimension struct {
		category string
		key      string
		values   []string
	}

	var dims []dimension

	keys := sortedKeys(cfg.ProfileFields)
	for _, k := range keys {
		dims = append(dims, dimension{category: "profile", key: k, values: cfg.ProfileFields[k]})
	}

	keys = sortedKeys(cfg.Parameters)
	for _, k := range keys {
		dims = append(dims, dimension{category: "param", key: k, values: cfg.Parameters[k]})
	}

	keys = sortedKeys(cfg.Toggles)
	for _, k := range keys {
		dims = append(dims, dimension{category: "toggle", key: k, values: cfg.Toggles[k]})
	}

	if len(dims) == 0 {
		return nil
	}

	total := 1
	for _, d := range dims {
		if len(d.values) == 0 {
			return nil
		}
		total *= len(d.values)
	}

	combos := make([]Combination, 0, total)
	indices := make([]int, len(dims))

	for {
		combo := Combination{
			ProfileFields: make(map[string]string),
			Parameters:    make(map[string]string),
			Toggles:       make(map[string]string),
		}

		for i, d := range dims {
			val := d.values[indices[i]]
			switch d.category {
			case "profile":
				combo.ProfileFields[d.key] = val
			case "param":
				combo.Parameters[d.key] = val
			case "toggle":
				combo.Toggles[d.key] = val
			}
		}

		combos = append(combos, combo)

		carry := true
		for i := len(dims) - 1; i >= 0 && carry; i-- {
			indices[i]++
			if indices[i] < len(dims[i].values) {
				carry = false
			} else {
				indices[i] = 0
			}
		}
		if carry {
			break
		}
	}

	return combos
}

func trialFlags(base []string, combo Combination) []string {
	flagsNode := flowSequence(base)
	for _, param := range sortedKeys(combo.Parameters) {
		val := combo.Parameters[param]
		if targets, ok := paramAliases[param]; ok {
			for _, t := range targets {
				derived := val
				if t.Divide > 0 {
					if n, err := strconv.Atoi(val); err == nil {
						derived = strconv.Itoa(n / t.Divide)
					}
				}
				setFlagValue(flagsNode, "--"+t.Flag, derived)
			}
		} else {
			setFlagValue(flagsNode, "--"+param, val)
		}
	}

	for _, toggle := range sortedKeys(combo.Toggles) {
		applyToggle(flagsNode, toggle, combo.Toggles[toggle])
	}
	flags := make([]string, 0, len(flagsNode.Content))
	for _, node := range flagsNode.Content {
		flags = append(flags, node.Value)
	}
	return flags
}

func setFlagValue(flagsSeq *yaml.Node, flag, value string) {
	for i := len(flagsSeq.Content) - 1; i >= 0; i-- {
		if flagsSeq.Content[i].Value == flag && i+1 < len(flagsSeq.Content) && isFlagValue(flagsSeq.Content[i+1].Value) {
			flagsSeq.Content[i+1].Value = value
			return
		}
		if strings.HasPrefix(flagsSeq.Content[i].Value, flag+"=") {
			flagsSeq.Content[i].Value = flag + "=" + value
			return
		}
	}
	flagsSeq.Content = append(flagsSeq.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: flag},
		&yaml.Node{Kind: yaml.ScalarNode, Value: value},
	)
}

func applyToggle(flagsSeq *yaml.Node, toggle, value string) {
	flagName := "--" + toggle
	if toggle == "np" {
		flagName = "-np"
	}

	if value == "off" {
		removeFlag(flagsSeq, flagName)
		return
	}

	if toggle == "np" {
		setFlagValue(flagsSeq, flagName, "1")
		return
	}

	setFlagValue(flagsSeq, flagName, value)
}

func removeFlag(flagsSeq *yaml.Node, flag string) {
	var filtered []*yaml.Node
	skip := false
	for i, node := range flagsSeq.Content {
		if skip {
			skip = false
			continue
		}
		if node.Value == flag {
			if i+1 < len(flagsSeq.Content) && isFlagValue(flagsSeq.Content[i+1].Value) {
				skip = true
			}
			continue
		}
		if strings.HasPrefix(node.Value, flag+"=") {
			continue
		}
		filtered = append(filtered, node)
	}
	flagsSeq.Content = filtered
}

func isFlagValue(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return true
	}
	_, err := strconv.ParseFloat(arg, 64)
	return err == nil
}

func resolvePort(cfg SweepConfig) int {
	return config.SlotPort(cfg.Slot)
}

func comboLabel(combo Combination) string {
	var parts []string
	for k, v := range combo.ProfileFields {
		parts = append(parts, fmt.Sprintf("%s=%s", k, filepath.Base(v)))
	}
	for k, v := range combo.Parameters {
		parts = append(parts, fmt.Sprintf("%s=%s", k, v))
	}
	for k, v := range combo.Toggles {
		parts = append(parts, fmt.Sprintf("%s=%s", k, v))
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}

func flattenCombo(combo Combination) map[string]string {
	flat := make(map[string]string)
	for k, v := range combo.ProfileFields {
		flat["field:"+k] = v
	}
	for k, v := range combo.Parameters {
		flat[k] = v
	}
	for k, v := range combo.Toggles {
		flat["toggle:"+k] = v
	}
	return flat
}

func printSweepResults(results []SweepResult, cfg SweepConfig) {
	fmt.Println()

	sorted := make([]SweepResult, len(results))
	copy(sorted, results)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].NoThink.Median > sorted[j].NoThink.Median
	})

	headers := []string{"#", "TTFT", "PROMPT", "NO-THINK", "THINK", "TIME"}

	allKeys := collectOverrideKeys(sorted)
	sort.Strings(allKeys)
	headers = append(headers, allKeys...)

	tbl := ui.NewTable("Sweep Results", headers...)

	for _, r := range sorted {
		if r.Error != "" {
			row := []string{fmt.Sprintf("%d", r.Index+1), "err", "err", "err", "err", "-"}
			for range allKeys {
				row = append(row, "-")
			}
			tbl.AddRow(row...)
			continue
		}

		row := []string{
			fmt.Sprintf("%d", r.Index+1),
			fmt.Sprintf("%dms", r.TTFT),
			fmt.Sprintf("%.1f", r.Prompt),
			fmt.Sprintf("%.1f (%.1f-%.1f)", r.NoThink.Median, r.NoThink.Min, r.NoThink.Max),
			fmt.Sprintf("%.1f (%.1f-%.1f)", r.Think.Median, r.Think.Min, r.Think.Max),
			fmt.Sprintf("%.0fs", float64(r.DurationMs)/1000),
		}
		for _, k := range allKeys {
			if v, ok := r.Overrides[k]; ok {
				if strings.Contains(v, "/") {
					v = filepath.Base(v)
				}
				row = append(row, v)
			} else {
				row = append(row, "-")
			}
		}
		tbl.AddRow(row...)
	}
	tbl.Print()

	if len(sorted) > 0 && sorted[0].Error == "" {
		fmt.Println()
		ui.Ok(fmt.Sprintf("Best no-think gen: %.1f tok/s (combo #%d)", sorted[0].NoThink.Median, sorted[0].Index+1))
	}
}

func collectOverrideKeys(results []SweepResult) []string {
	seen := make(map[string]bool)
	for _, r := range results {
		for k := range r.Overrides {
			seen[k] = true
		}
	}
	var keys []string
	for k := range seen {
		keys = append(keys, k)
	}
	return keys
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

type abortTracker struct {
	consecutive int
	threshold   int
}

func newAbortTracker(threshold int) *abortTracker {
	return &abortTracker{threshold: threshold}
}

func (a *abortTracker) recordFailure() bool {
	a.consecutive++
	return a.consecutive >= a.threshold
}

func (a *abortTracker) recordSuccess() {
	a.consecutive = 0
}
