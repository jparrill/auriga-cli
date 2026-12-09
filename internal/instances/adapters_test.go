package instances

import (
	"testing"

	. "github.com/onsi/gomega"
)

func TestReadLlamaAdapterFlags(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		environment string
		exact       bool
		spec        string
		vision      bool
		adapters    Adapters
	}{
		{
			name: "When a native process uses separate files, it should record the actual projector and drafter",
			args: []string{"-mm", "/models/vision projector.gguf", "--spec-type=draft-dflash",
				"--spec-draft-model", "/models/dflash.gguf", "--spec-draft-n-max=7", "--lora", "/models/coder.gguf"},
			exact: true, spec: "dflash", vision: true,
			adapters: Adapters{Projector: "/models/vision projector.gguf", DraftFile: "/models/dflash.gguf",
				DraftTokens: 7, LaunchLoRAs: []string{"/models/coder.gguf"}},
		},
		{
			name:        "When MTP runs without an external drafter, it should be identified as built-in",
			args:        []string{"--spec-type", "draft-mtp"},
			environment: "LLAMA_ARG_SPEC_DRAFT_N_MAX=3\x00",
			exact:       true, spec: "mtp", adapters: Adapters{DraftTokens: 3, BuiltInDraft: true},
		},
		{
			name:        "When an MTP drafter comes from the live environment, it should not be reported as built-in",
			args:        []string{"--spec-type", "draft-mtp", "--mmproj", "/actual/projector.gguf"},
			environment: "LLAMA_ARG_SPEC_DRAFT_MODEL=/models/mtp.gguf\x00LLAMA_ARG_MMPROJ=/default/projector.gguf\x00",
			exact:       true, spec: "mtp", vision: true,
			adapters: Adapters{Projector: "/actual/projector.gguf", DraftFile: "/models/mtp.gguf"},
		},
		{
			name: "When process arguments are flattened, it should avoid reporting incomplete filenames",
			args: []string{"--mmproj", "/models/possibly", "truncated.gguf", "-md", "/models/draft.gguf"},
			spec: "draft", vision: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			var instance Instance
			readLlamaAdapterFlags(process{args: tt.args, exactArgs: tt.exact}, tt.environment, &instance)
			g.Expect(instance.Spec).To(Equal(tt.spec))
			g.Expect(instance.Vision).NotTo(BeNil())
			g.Expect(*instance.Vision).To(Equal(tt.vision))
			g.Expect(instance.Adapters).To(Equal(tt.adapters))
		})
	}
}
