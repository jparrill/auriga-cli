package inference

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

type Generation struct {
	Content                        string
	PromptTokens, CompletionTokens int
	PromptTokPerSec, GenTokPerSec  float64
	TTFT                           float64
}

func (e Endpoint) Generate(ctx context.Context, prompt string, maxTokens int, temperature float64) (Generation, error) {
	started := time.Now()
	resp, err := e.Request(ctx, http.MethodPost, "/v1/chat/completions", e.ChatPayload(prompt, maxTokens, temperature, false))
	if err != nil {
		return Generation{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	var data struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
		Timings struct {
			PromptN     int     `json:"prompt_n"`
			PromptMS    float64 `json:"prompt_ms"`
			PredictedN  int     `json:"predicted_n"`
			PredictedMS float64 `json:"predicted_ms"`
		} `json:"timings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return Generation{}, fmt.Errorf("invalid generation response: %w", err)
	}
	if len(data.Choices) == 0 {
		return Generation{}, fmt.Errorf("inference returned no choices")
	}
	if e.Model != "" && data.Model != "" && e.Model != data.Model {
		return Generation{}, fmt.Errorf("served model changed during generation")
	}
	result := Generation{
		Content: data.Choices[0].Message.Content, PromptTokens: data.Usage.PromptTokens,
		CompletionTokens: data.Usage.CompletionTokens,
	}
	if data.Timings.PromptMS > 0 && data.Timings.PromptN > 0 {
		result.PromptTokPerSec = float64(data.Timings.PromptN) / (data.Timings.PromptMS / 1000)
		result.TTFT = data.Timings.PromptMS
	}
	if data.Timings.PredictedMS > 0 && data.Timings.PredictedN > 0 {
		result.GenTokPerSec = float64(data.Timings.PredictedN) / (data.Timings.PredictedMS / 1000)
	} else if elapsed := time.Since(started).Seconds(); elapsed > 0 && result.CompletionTokens > 0 {
		result.GenTokPerSec = float64(result.CompletionTokens) / elapsed
	}
	return result, nil
}
