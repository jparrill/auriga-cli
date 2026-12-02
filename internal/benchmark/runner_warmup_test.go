package benchmark

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/gomega"
)

func TestRunAllStopsOnWarmupFailure(t *testing.T) {
	const serverError = "decode() failed: vk::Device::createEvent: ErrorOutOfDeviceMemory"
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "When warmup returns a server error, it should stop and report the detail",
			body: fmt.Sprintf(`{"error":{"code":500,"message":%q,"type":"server_error"}}`, serverError),
			want: fmt.Sprintf("HTTP 500: %q", serverError),
		},
		{
			name: "When warmup fails without a JSON message, it should stop and report the status",
			body: "Internal Server Error",
			want: "HTTP 500",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			t.Chdir(t.TempDir())
			const input = "fixture.txt"
			g.Expect(os.WriteFile(input, []byte("fixture"), 0600)).To(Succeed())

			var generations atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"status":"ok"}`)
			})
			mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"data":[{"id":"inkling-2-mini-q4"}]}`)
			})
			mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
				generations.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, tt.body)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			resultsDir := t.TempDir()
			results, err := RunAll(RunConfig{
				Host: srv.URL, ResultsDir: resultsDir, MaxRetries: 2, GenTimeout: time.Second,
				PlanFile: input, SourceHTML: input, Benchmarks: input,
			})
			g.Expect(err).To(MatchError(And(
				ContainSubstring("warmup failed on "+srv.URL),
				ContainSubstring(tt.want),
			)))
			g.Expect(results).To(BeEmpty())
			g.Expect(generations.Load()).To(Equal(int32(1)), "only the failed warmup should reach inference")
			entries, err := os.ReadDir(resultsDir)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(entries).To(BeEmpty(), "failed warmup should not create a run or update latest")
		})
	}
}
