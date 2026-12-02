package show

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/perf"
	. "github.com/onsi/gomega"
)

func TestMeasureObservedInstance(t *testing.T) {
	tests := []struct {
		name, backend, binary string
	}{
		{"When llama-server supplies timings, it should measure the already selected instance", "llama-server", "llama-server-mainline"},
		{"When native vLLM is selected, it should render its observed executable", "vllm", "vllm (native)"},
		{"When Strata is selected, it should use its reasoning dialect", "strata", "strata"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/chat/completions" {
					http.Error(w, "unexpected rediscovery", http.StatusBadRequest)
					return
				}
				var request map[string]any
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request["model"] != "served-model" {
					http.Error(w, "unexpected model", http.StatusBadRequest)
					return
				}
				if tt.backend == "strata" && request["reasoning_effort"] == nil {
					http.Error(w, "missing reasoning effort", http.StatusBadRequest)
					return
				}
				requests.Add(1)
				if request["stream"] == true {
					_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"not first content\"}}]}\n\n")
					_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
					return
				}
				_, _ = fmt.Fprint(w, `{"model":"served-model","choices":[{"message":{"content":"hello"}}],"timings":{"prompt_per_second":30,"predicted_per_second":10}}`)
			}))
			t.Cleanup(srv.Close)
			target := instances.Instance{
				Profile: "selected", Backend: tt.backend, Binary: tt.binary, Port: 18991, Health: "healthy",
				Endpoint: inference.Endpoint{Backend: tt.backend, Model: "served-model", URL: srv.URL},
			}
			result := measureInstance(t.Context(), target, false)
			g.Expect(result.Error).To(BeEmpty())
			g.Expect(result.Target.Binary).To(Equal(tt.binary))
			g.Expect(result.TTFT).To(BeNumerically(">", 0))
			g.Expect(result.NoThink.PromptTokPerSec).To(Equal(30.0))
			g.Expect(result.Think.GenerationTokPerSec).To(Equal(10.0))
			g.Expect(requests.Load()).To(BeNumerically("==", 2+2*perf.Iterations))
		})
	}
}

func TestThroughputPresentation(t *testing.T) {
	tests := map[string]struct {
		value perf.BenchResult
		want  string
	}{
		"When no rate is available, it should show a placeholder":                    {perf.BenchResult{}, "-"},
		"When one rate is observed, it should preserve its units":                    {perf.BenchResult{GenerationTokPerSec: 10, GenMin: 10, GenMax: 10}, "10.0 tok/s"},
		"When sampled rates vary, it should show the range":                          {perf.BenchResult{GenerationTokPerSec: 10, GenMin: 8, GenMax: 12}, "10.0 (8.0-12.0)"},
		"When the measurement failed, it should distinguish error from missing data": {perf.BenchResult{Error: "timeout"}, "error"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			NewWithT(t).Expect(fmtTokSRange(tt.value)).To(Equal(tt.want))
		})
	}
	NewWithT(t).Expect(fmtPerplexity(&perf.PerplexityResult{Score: 6.7794, StdDev: 0.05})).To(Equal("6.7794 ±0.0500"))
}
