package benchmark

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	bench "github.com/jparrill/auriga-cli/internal/benchmark"
	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var (
	downloadURL         string
	downloadDescription string
	downloadLanguage    string
	downloadFormat      string
	downloadRunner      string
	downloadCompressed  bool
)

func newBenchmarkDownloadCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "download <suite-name>",
		Short: "Download a benchmark suite",
		Long: `Download a benchmark suite to ~/.config/auriga/suites/.

If the suite is in the registry, downloads from its registered URL.
If --url is provided, registers the suite and downloads it.

Examples:
  auriga benchmark download humaneval-go
  auriga benchmark download gsm8k --url "https://example.com/gsm8k.jsonl.gz" --description "Grade school math" --format humaneval --language go --compressed`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBenchmarkDownload(cmd.Context(), args[0])
		},
	}

	cmd.Flags().StringVar(&downloadURL, "url", "", "URL to download the suite JSONL from")
	cmd.Flags().StringVar(&downloadDescription, "description", "", "Suite description")
	cmd.Flags().StringVar(&downloadLanguage, "language", "", "Programming language (go, python, etc.)")
	cmd.Flags().StringVar(&downloadFormat, "format", "humaneval", "Problem format (humaneval, humaneval-go, quality, webgen)")
	cmd.Flags().StringVar(&downloadRunner, "runner", "", "Runner for execution (go, python3, etc.)")
	cmd.Flags().BoolVar(&downloadCompressed, "compressed", false, "URL points to gzip-compressed file")

	return cmd
}

func runBenchmarkDownload(ctx context.Context, name string) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return fmt.Errorf("invalid suite name %q", name)
	}
	registry, err := bench.LoadRegistry()
	if err != nil {
		return fmt.Errorf("load registry: %w", err)
	}

	entry, inRegistry := registry[name]

	if downloadURL != "" {
		entry = bench.RegistryEntry{
			URL:         downloadURL,
			Description: downloadDescription,
			Language:    downloadLanguage,
			Format:      downloadFormat,
			Compressed:  downloadCompressed,
			Runner:      downloadRunner,
		}
		if entry.Runner == "" {
			entry.Runner = entry.Language
		}

		inRegistry = true
	}

	if !inRegistry {
		available := make([]string, 0, len(registry))
		for k := range registry {
			available = append(available, k)
		}
		sort.Strings(available)
		return fmt.Errorf("unknown suite %q. Available: %s\nTo add a new suite, use: auriga benchmark download %s --url <URL>", name, strings.Join(available, ", "), name)
	}

	suitesDir := bench.SuitesDir()
	suiteDir := filepath.Join(suitesDir, name)

	if _, err := os.Stat(filepath.Join(suiteDir, "suite.yaml")); err == nil {
		ui.Warn(fmt.Sprintf("Suite %q already exists at %s", name, suiteDir))
		return nil
	}

	params := []ui.OrderedParam{
		{Key: "Suite", Value: name},
		{Key: "Source", Value: entry.URL},
		{Key: "Destination", Value: suiteDir},
	}

	if config.DryRun {
		ui.Info(fmt.Sprintf("[dry-run] Download suite %s", name))
		return nil
	}
	confirmed, err := ui.ConfirmOperationOrdered("Download Suite", params, "", config.Yes)
	if err != nil || !confirmed {
		return err
	}

	if err := os.MkdirAll(suitesDir, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(suitesDir, ".suite-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()

	ui.Info(fmt.Sprintf("Downloading %s...", name))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.URL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}

	var reader io.Reader = resp.Body
	if entry.Compressed {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return fmt.Errorf("cannot decompress: %w", err)
		}
		defer func() { _ = gz.Close() }()
		reader = gz
	}

	problemsPath := filepath.Join(stage, "problems.jsonl")
	outFile, err := os.Create(problemsPath)
	if err != nil {
		return fmt.Errorf("cannot create file: %w", err)
	}
	written, err := io.Copy(outFile, reader)
	closeErr := outFile.Close()
	if err != nil {
		return fmt.Errorf("write failed: %w", err)
	}

	if closeErr != nil {
		return closeErr
	}
	if written == 0 {
		return fmt.Errorf("suite %q has an empty dataset", name)
	}

	runner := entry.Runner
	if runner == "" {
		runner = entry.Language
	}

	data, err := yaml.Marshal(map[string]string{
		"name": name, "description": entry.Description, "language": entry.Language, "format": entry.Format,
		"source": entry.URL, "problems": "problems.jsonl", "runner": runner,
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "suite.yaml"), data, 0644); err != nil {
		return err
	}
	if err := os.Rename(stage, suiteDir); err != nil {
		return fmt.Errorf("publish suite %q: %w", name, err)
	}
	ui.Ok(fmt.Sprintf("Downloaded %d bytes → %s", written, suiteDir))
	if downloadURL != "" {
		if err := bench.AddRegistryEntry(name, entry); err != nil {
			return fmt.Errorf("suite %q was installed but could not be registered: %w", name, err)
		}
	}

	ui.Ok(fmt.Sprintf("Suite %q ready", name))
	ui.Info(fmt.Sprintf("Run: auriga benchmark run --suite %s --slot 1", name))

	return nil
}
