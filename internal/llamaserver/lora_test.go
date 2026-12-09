package llamaserver

import (
	"testing"

	. "github.com/onsi/gomega"
)

func TestLoRAPaths(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "When legacy flags load several adapters, it should return every file for protection",
			args: []string{"--lora", "a.gguf,b.gguf", "--lora-scaled=c.gguf:0.5,d.gguf:1", "--lora", `"e, f.gguf"`},
			want: []string{"a.gguf", "b.gguf", "c.gguf", "d.gguf", "e, f.gguf"},
		},
		{
			name: "When an adapter flag cannot be inspected, it should refuse to return a partial asset list",
			args: []string{"--lora", "a.gguf", "--lora-scaled", "b.gguf"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			paths, err := LoRAPaths(tt.args)
			if tt.want == nil {
				g.Expect(err).To(HaveOccurred())
				g.Expect(paths).To(BeEmpty())
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(paths).To(Equal(tt.want))
		})
	}
}
