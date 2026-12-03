package podman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

func TestResolve(t *testing.T) {
	tests := []struct {
		name, inline, compose, wantError string
	}{
		{
			name: "When Inline defines the service graph, it should stage dependencies before the endpoint",
			inline: `
  inline:
    service: web
    services:
      web:
        image: localhost/vllm:rocm
        environment: {MODEL_ID: example, MixedCase: "true"}
        command: [serve, /models/a]
        depends_on: [engine]
      engine:
        image: localhost/engine:test
`,
		},
		{
			name: "When Compose has dependencies and unrelated siblings, it should import only the selected graph",
			inline: `
  compose: {file: compose.yaml, service: web}
`,
			compose: `
services:
  web:
    image: localhost/vllm:rocm
    environment: {MODEL_ID: example, MixedCase: "true"}
    command: [serve, /models/a]
    depends_on:
      engine: {condition: service_started}
    ports:
      - {host_ip: 0.0.0.0, published: 18090, target: 8000, protocol: tcp}
  engine:
    image: localhost/engine:test
  unrelated: {build: .}
`,
		},
		{
			name: "When both modes are configured, it should refuse the profile",
			inline: `
  inline: {image: localhost/engine:test}
  compose: {file: compose.yaml, service: web}
`,
			wantError: "exactly one",
		},
		{
			name: "When a dependency tries to publish a port, it should refuse the mapping",
			inline: `
  inline:
    service: web
    services:
      web: {image: localhost/api:test, depends_on: [engine]}
      engine: {image: localhost/engine:test, ports: ["127.0.0.1:18090:8000"]}
`,
			wantError: "ports must be omitted",
		},
		{
			name: "When dependencies form a cycle, it should refuse the graph",
			inline: `
  inline:
    service: web
    services:
      web: {image: localhost/api:test, depends_on: [engine]}
      engine: {image: localhost/engine:test, depends_on: [web]}
`,
			wantError: "dependency cycle",
		},
		{
			name: "When a service requests host networking, it should reject the unsupported setting",
			inline: `
  inline: {image: localhost/api:test, network_mode: host}
`,
			wantError: "unsupported field network_mode",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			yaml := "profiles:\n test:\n  backend: podman\n  podman:\n    model_id: example\n    container_port: 8000\n"
			// Indent the mode and its children inside the Podman mapping.
			data := []byte(yaml + indentMode(tt.inline))
			g.Expect(os.WriteFile(path, data, 0600)).To(Succeed())
			g.Expect(os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(tt.compose), 0600)).To(Succeed())
			settings, err := Load(path, "test")
			var spec Spec
			if err == nil {
				spec, err = settings.Resolve(path, 18090)
			}
			if tt.wantError != "" {
				g.Expect(err).To(MatchError(ContainSubstring(tt.wantError)))
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(spec.Policy).To(Equal("missing"))
			g.Expect(spec.Address).To(Equal("0.0.0.0"))
			g.Expect(spec.Members).To(HaveLen(2))
			g.Expect(spec.Members[0].Name).To(Equal("engine"))
			g.Expect(spec.Members[1].Name).To(Equal("web"))
			g.Expect(spec.Members[1].Environment).To(Equal([]string{"MODEL_ID=example", "MixedCase=true"}))
			g.Expect(spec.Members[1].Command).To(Equal([]string{"serve", "/models/a"}))
		})
	}
}

func indentMode(text string) string {
	var out string
	for _, line := range strings.Split(text, "\n") {
		if line != "" {
			out += "  " + line + "\n"
		}
	}
	return out
}
