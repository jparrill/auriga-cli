package instances

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jparrill/auriga-cli/internal/inference"
	. "github.com/onsi/gomega"
)

func TestContainerHealth(t *testing.T) {
	for _, tt := range []struct {
		name, health, kv, spec string
	}{
		{
			"When health reports BF16 and a loaded MTP drafter, it should show both",
			`{"context":262144,"vision":{"enabled":true},"kv_cache":"bf16","drafter_default":"mtp","drafter_weights_loaded":true}`,
			"bf16", "mtp",
		},
		{
			"When the cache is not reported as a type and the drafter is unloaded, it should keep those fields unknown",
			`{"context":262144,"vision":{"enabled":true},"kv_cache":{"used":10},"drafter_default":"mtp","drafter_weights_loaded":false}`,
			"", "",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tt.health)
			}))
			defer server.Close()
			p := Instance{Endpoint: inference.Endpoint{URL: server.URL, HealthPath: "/health"}}
			readContainerHealth(t.Context(), &p)
			g.Expect(p.Context).To(Equal(262144))
			g.Expect(p.Vision).To(HaveValue(BeTrue()))
			g.Expect(p.KV).To(Equal(tt.kv))
			g.Expect(p.Spec).To(Equal(tt.spec))
		})
	}
}
