package benchmark

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/strata"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestEndpointBenchmark(t *testing.T) {
	tests := []struct {
		name, backend, resumeModel, resumeBackend, want  string
		warmupFailure, resume, resumeFailed, retryFailed bool
		generationFailures                               int
	}{
		{name: "When Strata solves a problem, it should persist the authenticated served identity", backend: "strata"},
		{name: "When vLLM solves a problem, it should preserve its backend in results", backend: "vllm"},
		{name: "When llama-server solves a problem, it should preserve slot compatibility", backend: "llama-server"},
		{name: "When generation fails once, it should retry and clear the recovered error", backend: "strata", generationFailures: 1},
		{name: "When generation keeps failing, it should persist the redacted engine error", backend: "strata", generationFailures: 2},
		{name: "When warmup fails, it should abort before creating results", backend: "strata", warmupFailure: true, want: "HTTP 500: \"engine failed\""},
		{name: "When a completed problem is resumed, it should not generate it again", backend: "strata", resume: true, resumeModel: "edge0", resumeBackend: "strata"},
		{name: "When a failed problem is resumed without retry, it should preserve the failure", backend: "strata", resume: true, resumeModel: "edge0", resumeBackend: "strata", resumeFailed: true},
		{name: "When failed problems are retried, it should generate and persist the new result", backend: "strata", resume: true, resumeModel: "edge0", resumeBackend: "strata", resumeFailed: true, retryFailed: true},
		{name: "When resuming another backend, it should reject mixed results", backend: "strata", resume: true, resumeModel: "edge0", resumeBackend: "vllm", want: "different model/backend"},
		{name: "When resuming another model, it should reject mixed results", backend: "strata", resume: true, resumeModel: "other", resumeBackend: "strata", want: "different model/backend"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			root := t.TempDir()
			suite := filepath.Join(root, "suites", "smoke")
			g.Expect(os.MkdirAll(suite, 0700)).To(Succeed())
			g.Expect(os.WriteFile(filepath.Join(suite, "suite.yaml"), []byte("name: smoke\nformat: gsm8k\nproblems: problems.jsonl\n"), 0600)).To(Succeed())
			g.Expect(os.WriteFile(filepath.Join(suite, "problems.jsonl"), []byte(`{"task_id":"answer","prompt":"6*7?","test":"#### 42"}`+"\n"), 0600)).To(Succeed())
			viper.Set("benchmark.suites_dir", filepath.Dir(suite))
			generations := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.backend == "strata" && r.Header.Get("Authorization") != "Bearer private" {
					http.Error(w, "missing authentication", http.StatusUnauthorized)
					return
				}
				switch r.URL.Path {
				case "/health":
					_, _ = fmt.Fprint(w, `{"loaded":true,"model":"edge0"}`)
				case "/v1/models":
					_, _ = fmt.Fprint(w, `{"data":[{"id":"edge0","status":{"value":"loaded"}}]}`)
				case "/v1/chat/completions":
					generations++
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					g.Expect(payload).To(HaveKeyWithValue("model", "edge0"))
					if generations == 1 {
						g.Expect(payload).To(HaveKeyWithValue("max_tokens", float64(8)))
						if tt.warmupFailure {
							w.WriteHeader(500)
							_, _ = fmt.Fprint(w, `{"error":{"message":"engine failed"}}`)
							return
						}
					}
					if generations > 1 && generations <= tt.generationFailures+1 {
						w.WriteHeader(500)
						_, _ = fmt.Fprint(w, `{"error":{"message":"engine private failed"}}`)
						return
					}
					_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"#### 42"}}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			e := inference.Endpoint{URL: srv.URL, Backend: tt.backend}
			if tt.backend == "strata" {
				e = inference.ForRuntime(strata.Runtime{Config: map[string]any{"api_key": "private", "model_name": "edge0"}})
				e.URL = srv.URL
			}
			cfg := RunConfig{Endpoint: &e, SuiteName: "smoke", ResultsDir: filepath.Join(root, "results"),
				MaxRetries: 2, MaxTokens: 32, GenTimeout: time.Second, ProfileName: "test", RetryFailed: tt.retryFailed}
			if tt.resume {
				cfg.ResumeDir = filepath.Join(cfg.ResultsDir, "previous")
				g.Expect(os.MkdirAll(cfg.ResumeDir, 0700)).To(Succeed())
				data, err := json.Marshal([]Result{{Model: tt.resumeModel, Backend: tt.resumeBackend, TaskID: "answer", Success: !tt.resumeFailed}})
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(os.WriteFile(filepath.Join(cfg.ResumeDir, "summary.json"), data, 0600)).To(Succeed())
				g.Expect(os.Symlink("untouched", filepath.Join(cfg.ResultsDir, "latest"))).To(Succeed())
			}
			results, err := RunAll(cfg)
			if tt.want != "" {
				g.Expect(err).To(MatchError(ContainSubstring(tt.want)))
				g.Expect(generations).To(Equal(1))
				if tt.warmupFailure {
					_, err := os.Stat(cfg.ResultsDir)
					g.Expect(os.IsNotExist(err)).To(BeTrue())
				} else if tt.resume {
					target, err := os.Readlink(filepath.Join(cfg.ResultsDir, "latest"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(target).To(Equal("untouched"))
				}
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(results).To(HaveLen(1))
			g.Expect(results[0].Success).To(Equal((!tt.resumeFailed || tt.retryFailed) && tt.generationFailures < 2))
			if tt.generationFailures == 2 {
				g.Expect(results[0].Error).To(ContainSubstring("engine [redacted] failed"))
				g.Expect(results[0].Error).NotTo(ContainSubstring("private"))
			} else {
				g.Expect(results[0].Error).To(BeEmpty())
			}
			g.Expect(results[0].Backend).To(Equal(tt.backend))
			g.Expect(results[0].Model).To(Equal("edge0"))
			wantGenerations := 2
			if tt.resume && !tt.retryFailed {
				wantGenerations = 1
			}
			if tt.generationFailures > 0 {
				wantGenerations = 3
			}
			g.Expect(generations).To(Equal(wantGenerations))
			saved := loadCompletedResults(filepath.Join(cfg.ResultsDir, "latest"))
			g.Expect(saved).To(HaveKeyWithValue("answer", results[0]))
		})
	}
}
