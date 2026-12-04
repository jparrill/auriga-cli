package instances

import (
	"testing"

	. "github.com/onsi/gomega"
)

func TestLlamaKVTypes(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		environment string
		defaultType string
		want        string
	}{
		{
			name:        "When llama-server uses its built-in cache defaults, it should report f16 for both sides",
			defaultType: "f16", want: "f16/f16",
		},
		{
			name:        "When only V is configured, it should keep the default K type",
			args:        []string{"-ctv", "q8_0"},
			defaultType: "f16", want: "f16/q8_0",
		},
		{
			name:        "When the runtime environment configures both cache types, it should report both",
			environment: "LLAMA_ARG_CACHE_TYPE_K=q8_0\x00LLAMA_ARG_CACHE_TYPE_V=q4_0\x00",
			defaultType: "f16", want: "q8_0/q4_0",
		},
		{
			name:        "When aliases repeat a setting, it should use the last flag ahead of the environment",
			args:        []string{"--cache-type-k", "q8_0", "-ctk=q4_0"},
			environment: "LLAMA_ARG_CACHE_TYPE_K=bf16\x00LLAMA_ARG_CACHE_TYPE_V=q8_0\x00",
			defaultType: "f16", want: "q4_0/q8_0",
		},
		{
			name:        "When custom runtime defaults are unavailable, it should only report measured settings",
			args:        []string{"--cache-type-v", "q8_0"},
			defaultType: "unknown", want: "unknown/q8_0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			NewWithT(t).Expect(llamaKVTypes(tt.args, tt.environment, tt.defaultType)).To(Equal(tt.want))
		})
	}
}
