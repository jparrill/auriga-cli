package show

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"context"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/perf"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var withPerplexity bool

func newShowPerfCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "perf [profile-name]",
		Short: "Quick performance test for running llama-server instances",
		Long: `Send test prompts to each running llama-server instance and report:
  - TTFT: Time to first token (prompt processing latency)
  - Prompt: Prompt processing speed (tok/s)
  - Gen: Token generation speed (tok/s), median of 5 runs with min-max range
  - Perplexity: wikitext-2 score (auto-measured on first run, cached after)

A warmup request runs before measuring to avoid cold-cache penalties.
If a profile name is given, only test that profile's port.

Examples:
  auriga show perf              # Test all (shows cached perplexity if available)
  auriga show perf qwen3.8-27b  # Test specific profile
  auriga show perf --ppl        # Also run perplexity measurement if not cached`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				return runPerfForProfile(args[0])
			}
			return runPerfAll()
		},
	}
	cmd.Flags().BoolVar(&withPerplexity, "ppl", false, "Run perplexity measurement if not cached")
	return cmd
}

type perfResult struct {
	Port       int
	Profile    string
	ModelType  string
	SpecType   string
	Model      string
	Binary     string
	TTFT       time.Duration
	NoThink    perf.BenchResult
	Think      perf.BenchResult
	Perplexity *perf.PerplexityResult
	Error      string
}

func runPerfAll() error {
	ports := collectActivePorts()
	if len(ports) == 0 {
		ui.Warn("No running llama-server instances found")
		return nil
	}

	var results []perfResult
	for _, p := range ports {
		r := benchPort(p.port, p.profile)
		results = append(results, r)
	}

	printPerfResults(results)
	for _, result := range results {
		if result.Error != "" {
			return fmt.Errorf("performance measurement failed: %s", result.Error)
		}
	}
	return nil
}

func runPerfForProfile(name string) error {
	profileKey := fmt.Sprintf("profiles.%s", name)
	model := viper.GetString(profileKey + ".model")
	modelDir := viper.GetString(profileKey + ".model_dir")
	if model == "" && modelDir == "" {
		return fmt.Errorf("profile %q not found", name)
	}

	port := resolveProfilePort(name)
	if strata.IsProfile(name) {
		e, err := inference.ForProfile(name, port)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := e.Ready(ctx); err != nil {
			return err
		}
	}
	r := benchPort(port, name)
	printPerfResults([]perfResult{r})
	if r.Error != "" {
		return fmt.Errorf("performance measurement failed: %s", r.Error)
	}
	return nil
}

type portInfo struct {
	port    int
	profile string
}

func collectActivePorts() []portInfo {
	var active []portInfo
	seen := map[int]bool{}

	for _, port := range llamaserver.AllSlotPorts() {
		if seen[port] {
			continue
		}
		seen[port] = true
		if isPortHealthy(port) {
			profile := resolveProfileForPort(port)
			active = append(active, portInfo{port: port, profile: profile})
		}
	}

	profiles := viper.GetStringMap("profiles")
	for name := range profiles {
		port := resolveProfilePort(name)
		if seen[port] {
			continue
		}
		seen[port] = true
		if isPortHealthy(port) {
			active = append(active, portInfo{port: port, profile: resolveProfileForPort(port)})
		}
	}

	return active
}

func resolveProfilePort(name string) int {
	return llamaserver.ProfilePort(name)
}

func resolveProfileForPort(port int) string {
	return llamaserver.ProfileForPort(port)
}

func getRunningModel(port int) string {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://localhost:%d/v1/models", port))
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ""
	}
	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &result) == nil && len(result.Data) > 0 {
		return result.Data[0].ID
	}
	return ""
}

func isPortHealthy(port int) bool {
	if endpoint, err := inference.ForPort(port); err == nil && endpoint.Backend == "strata" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		model, err := endpoint.RunningModel(ctx)
		if err != nil {
			return false
		}
		endpoint.Model = model
		return endpoint.Ready(ctx) == nil
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://localhost:%d/health", port))
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func benchPort(port int, profile string) perfResult {
	profileKey := fmt.Sprintf("profiles.%s", profile)
	pType := viper.GetString(profileKey + ".type")
	if pType == "" {
		pType = detectModelTypeShow(viper.GetString(profileKey + ".model"))
	}
	specType := resolveSpecType(profile)
	bin := filepath.Base(llamaserver.BinForProfile(profile))
	if viper.GetString(profileKey+".backend") == "vllm" {
		bin = "vllm"
	}
	result := perfResult{Port: port, Profile: profile, ModelType: pType, SpecType: specType, Binary: bin}
	if strata.IsProfile(profile) {
		result.Binary = "strata"
		result.ModelType = "moe"
	}

	ui.Info(fmt.Sprintf("Testing %s (port %d)...", profile, port))

	ui.Info("  warmup...")
	if warmup := perf.RunSingleBench(port, false); warmup.Error != "" {
		result.Error = warmup.Error
		return result
	}

	ttft, model := perf.MeasureTTFT(port)
	result.TTFT = ttft
	result.Model = filepath.Base(model)

	if result.ModelType == "dense" && model != "" {
		result.ModelType = detectModelTypeShow(filepath.Base(model))
	}

	ui.Info(fmt.Sprintf("  no-think (%d runs)...", perf.Iterations))
	result.NoThink = perf.RunBench(port, false)

	ui.Info(fmt.Sprintf("  think (%d runs)...", perf.Iterations))
	result.Think = perf.RunBench(port, true)
	if result.NoThink.Error != "" {
		result.Error = result.NoThink.Error
	}
	if result.Think.Error != "" {
		result.Error = result.Think.Error
	}
	if result.TTFT == 0 {
		result.Error = "stream returned no content for TTFT"
	}

	modelFile := result.Model
	if modelFile == "" {
		modelFile = viper.GetString(profileKey + ".model")
	}
	if !strata.IsProfile(profile) {
		result.Perplexity = resolvePerplexity(profile, modelFile)
	}

	return result
}

func resolvePerplexity(profile, modelFile string) *perf.PerplexityResult {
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
	fmt.Println()
	tbl := ui.NewTable("Performance",
		"PROFILE", "TYPE", "PORT", "BINARY", "SPEC", "MODEL",
		"TTFT", "PROMPT",
		"NO-THINK GEN", "THINK GEN",
		"PPL",
	)

	for _, r := range results {
		spec := r.SpecType
		if spec != "-" {
			spec = ui.SuccessStyle.Render(spec)
		}
		if r.Error != "" {
			tbl.AddRow(r.Profile, "-", fmt.Sprintf("%d", r.Port), r.Binary, spec, "-", "-", "-", "-", "-", "-")
			continue
		}

		ttft := fmt.Sprintf("%dms", r.TTFT.Milliseconds())
		prompt := fmtTokS(r.NoThink.PromptTokPerSec, r.NoThink.Error)
		noThinkGen := fmtTokSRange(r.NoThink)
		thinkGen := fmtTokSRange(r.Think)
		ppl := fmtPerplexity(r.Perplexity)

		tbl.AddRow(
			r.Profile,
			r.ModelType,
			fmt.Sprintf("%d", r.Port),
			r.Binary,
			spec,
			r.Model,
			ttft,
			prompt,
			noThinkGen,
			thinkGen,
			ppl,
		)
	}
	tbl.Print()
}

func fmtPerplexity(p *perf.PerplexityResult) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%.4f ±%.4f", p.Score, p.StdDev)
}

func resolveSpecType(profile string) string {
	if strata.IsProfile(profile) {
		if r, err := strata.Resolve(profile, 0); err == nil {
			return r.Spec()
		}
		return "-"
	}
	profileKey := fmt.Sprintf("profiles.%s", profile)
	flags := viper.GetStringSlice(profileKey + ".flags")
	for i, f := range flags {
		if f == "--spec-type" && i+1 < len(flags) {
			if label := llamaserver.SpecLabel(flags[i+1]); label != "" {
				return label
			}
		}
	}
	if viper.GetString(profileKey+".dflash") != "" {
		return "dflash"
	}
	for _, f := range flags {
		if f == "--model-draft" {
			return "dflash"
		}
	}
	if viper.GetString(profileKey+".mtp_drafter") != "" {
		return "mtp"
	}
	return "-"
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
	if b.Error != "" {
		return "error"
	}
	if b.GenMin == b.GenMax {
		return fmt.Sprintf("%.1f tok/s", b.GenerationTokPerSec)
	}
	return fmt.Sprintf("%.1f (%.1f-%.1f)", b.GenerationTokPerSec, b.GenMin, b.GenMax)
}
