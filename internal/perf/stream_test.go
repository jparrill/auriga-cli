package perf

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	. "github.com/onsi/gomega"
)

func TestContentTTFT(t *testing.T) {
	tests := []struct {
		name    string
		content bool
	}{
		{name: "When a role frame precedes text, it should measure the first content instead of the role", content: true},
		{name: "When a stream has no content, it should not invent a successful TTFT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			generations := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					_, _ = fmt.Fprint(w, `{"data":[{"id":"test-model"}]}`)
					return
				}
				generations++
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n")
				w.(http.Flusher).Flush()
				time.Sleep(35 * time.Millisecond)
				if tt.content {
					_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
				}
				_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			duration, model := MeasureTTFT(extractPort(t, srv))
			g.Expect(model).To(Equal("test-model"))
			if tt.content {
				g.Expect(duration).To(BeNumerically(">=", 35*time.Millisecond))
			} else {
				g.Expect(duration).To(BeZero())
			}
			g.Expect(generations).To(Equal(1))
		})
	}
}
