package perf

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jparrill/auriga-cli/internal/inference"
)

const (
	Iterations = 5
	MaxTokens  = 256
)

var Prompt = `Analyze this Go code for bugs, performance issues, and improvements. Be thorough:

func processItems(items []Item) ([]Result, error) {
    var results []Result
    for i := 0; i < len(items); i++ {
        item := items[i]
        if item.Type == "" {
            continue
        }
        data, err := fetchData(item.ID)
        if err != nil {
            log.Printf("failed to fetch %s: %v", item.ID, err)
            continue
        }
        result, err := transform(data, item.Config)
        if err != nil {
            return nil, fmt.Errorf("transform failed for %s: %w", item.ID, err)
        }
        if result.Score > threshold {
            results = append(results, result)
        }
    }
    if len(results) == 0 {
        return nil, fmt.Errorf("no results met threshold")
    }
    return results, nil
}`

type BenchResult struct {
	PromptTokPerSec     float64
	GenerationTokPerSec float64
	GenMin              float64
	GenMax              float64
	PromptTokens        int
	GeneratedTokens     int
	Error               string
}

type ChatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
	Timings struct {
		PromptN         int     `json:"prompt_n"`
		PromptMs        float64 `json:"prompt_ms"`
		PromptPerSecond float64 `json:"prompt_per_second"`
		PredictedN      int     `json:"predicted_n"`
		PredictedMs     float64 `json:"predicted_ms"`
		PredictedPerSec float64 `json:"predicted_per_second"`
	} `json:"timings"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func RunBench(port int, thinking bool) BenchResult {
	return RunBenchN(port, thinking, Iterations)
}

func RunBenchN(port int, thinking bool, iterations int) BenchResult {
	endpoint, err := endpointForPort(port)
	if err != nil {
		return BenchResult{Error: err.Error()}
	}
	return Measure(context.Background(), endpoint, thinking, iterations)
}

func Measure(ctx context.Context, endpoint inference.Endpoint, thinking bool, iterations int) BenchResult {
	if iterations < 1 {
		return BenchResult{Error: "measurement iterations must be positive"}
	}
	var genSamples, promptSamples []float64
	var last BenchResult

	for i := 0; i < iterations; i++ {
		r := MeasureOnce(ctx, endpoint, thinking)
		if r.Error != "" {
			return r
		}
		genSamples = append(genSamples, r.GenerationTokPerSec)
		promptSamples = append(promptSamples, r.PromptTokPerSec)
		last = r
	}

	sort.Float64s(genSamples)
	sort.Float64s(promptSamples)

	return BenchResult{
		PromptTokPerSec:     Median(promptSamples),
		GenerationTokPerSec: Median(genSamples),
		GenMin:              genSamples[0],
		GenMax:              genSamples[len(genSamples)-1],
		PromptTokens:        last.PromptTokens,
		GeneratedTokens:     last.GeneratedTokens,
	}
}

func RunSingleBench(port int, thinking bool) BenchResult {
	endpoint, err := endpointForPort(port)
	if err != nil {
		return BenchResult{Error: err.Error()}
	}
	return MeasureOnce(context.Background(), endpoint, thinking)
}

func endpointForPort(port int) (inference.Endpoint, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	endpoint, err := inference.ForPort(port)
	if err != nil {
		return endpoint, err
	}
	model, err := endpoint.RunningModel(ctx)
	if err != nil {
		return endpoint, err
	}
	endpoint.Model = model
	return endpoint, nil
}

func MeasureOnce(parent context.Context, endpoint inference.Endpoint, thinking bool) BenchResult {
	ctx, cancel := context.WithTimeout(parent, 120*time.Second)
	defer cancel()
	start := time.Now()
	resp, err := endpoint.Request(ctx, http.MethodPost, "/v1/chat/completions", endpoint.ChatPayload(Prompt, MaxTokens, 0.3, thinking))
	if err != nil {
		return BenchResult{Error: err.Error()}
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	elapsed := time.Since(start)
	if err != nil {
		return BenchResult{Error: err.Error()}
	}

	var cr ChatResponse
	if err := json.Unmarshal(respBody, &cr); err != nil {
		return BenchResult{Error: fmt.Sprintf("parse error: %s", err)}
	}
	if len(cr.Choices) == 0 {
		return BenchResult{Error: "inference returned no choices"}
	}
	if cr.Model != "" && cr.Model != endpoint.Model {
		return BenchResult{Error: "served model changed during measurement"}
	}

	if cr.Timings.PredictedPerSec > 0 {
		return BenchResult{
			PromptTokPerSec:     cr.Timings.PromptPerSecond,
			GenerationTokPerSec: cr.Timings.PredictedPerSec,
			PromptTokens:        cr.Timings.PromptN,
			GeneratedTokens:     cr.Timings.PredictedN,
		}
	}

	// Fallback: compute from usage + wall-clock (vLLM and other OpenAI-compatible servers)
	secs := elapsed.Seconds()
	promptTok := cr.Usage.PromptTokens
	genTok := cr.Usage.CompletionTokens
	var genTokS float64
	if genTok > 0 && secs > 0 {
		genTokS = float64(genTok) / secs
	}
	return BenchResult{
		PromptTokPerSec:     0,
		GenerationTokPerSec: genTokS,
		PromptTokens:        promptTok,
		GeneratedTokens:     genTok,
	}
}

func MeasureTTFT(port int) (time.Duration, string) {
	endpoint, err := endpointForPort(port)
	if err != nil {
		return 0, ""
	}
	return MeasureTTFTAt(context.Background(), endpoint), endpoint.Model
}

func MeasureTTFTAt(parent context.Context, endpoint inference.Endpoint) time.Duration {
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	payload := endpoint.ChatPayload("Reply hello.", 128, 0, false)
	payload["stream"] = true
	start := time.Now()
	resp, err := endpoint.Request(ctx, http.MethodPost, "/v1/chat/completions", payload)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()

	// Read until first SSE data line with content (not just headers)
	ttft := time.Duration(0)
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			var chunk struct {
				Model   string `json:"model"`
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
				} `json:"choices"`
			}
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &chunk) == nil {
				if chunk.Model != "" && chunk.Model != endpoint.Model {
					return 0
				}
				for _, choice := range chunk.Choices {
					if choice.Delta.Content != "" {
						ttft = time.Since(start)
						break
					}
				}
			}
			if ttft > 0 {
				break
			}
		}
	}

	return ttft
}

func Median(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 0 {
		return (sorted[n/2-1] + sorted[n/2]) / 2
	}
	return sorted[n/2]
}
