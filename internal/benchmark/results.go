package benchmark

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

func LoadSummary(runDir string) ([]Result, error) {
	path := filepath.Join(runDir, "summary.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var results []Result
	if err := json.Unmarshal(data, &results); err != nil {
		return nil, fmt.Errorf("invalid summary %s: %w", path, err)
	}
	return results, nil
}

func saveSummary(runDir string, results []Result) error {
	file, err := os.CreateTemp(runDir, ".summary-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	writeErr := encoder.Encode(results)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(runDir, "summary.json"))
}

func updateLatest(resultsDir, run string) error {
	stage, err := os.MkdirTemp(resultsDir, ".latest-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(stage) }()
	link := filepath.Join(stage, "latest")
	if err := os.Symlink(run, link); err != nil {
		return err
	}
	defer func() { _ = os.Remove(link) }()
	return os.Rename(link, filepath.Join(resultsDir, "latest"))
}
