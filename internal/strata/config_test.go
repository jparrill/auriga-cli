package strata

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func qualifiedProfile(t *testing.T) (string, map[string]any) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	dir := t.TempDir()
	pack := filepath.Join(dir, "pack")
	files := map[string]string{
		"model.json": `{"model_name":"edge0-test","context":262144}`,
		"dense.bin":  "dense", "experts.bin": "experts", "index.txt": "index",
		"latent_dense_q4.bin": "q4", "model-skeleton.gguf": "skeleton",
		"tokenizer/tokenizer.json": "{}", "ple-fp8.gguf": "ple", "mmproj-BF16.gguf": "vision",
		"mtp/dense.bin": "dense", "mtp/dense.txt": "index", "mtp/draft_vocab.bin": "vocab", "mtp/experts.bin": "experts",
	}
	g := NewWithT(t)
	inventory := Inventory{Revision: "1111111111111111111111111111111111111111", Files: map[string]int64{}}
	for name, content := range files {
		path := filepath.Join(pack, name)
		g.Expect(os.MkdirAll(filepath.Dir(path), 0700)).To(Succeed())
		g.Expect(os.WriteFile(path, []byte(content), 0600)).To(Succeed())
		inventory.Files[name] = int64(len(content))
	}
	inventoryData, err := json.Marshal(inventory)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(os.WriteFile(filepath.Join(dir, "inventory.json"), inventoryData, 0600)).To(Succeed())
	for _, file := range []string{"python", "server.py", "engine", "vision", "key"} {
		g.Expect(os.WriteFile(filepath.Join(dir, file), []byte("private"), 0600)).To(Succeed())
	}
	runtime := map[string]any{"model_name": "edge0-test", "cwd": pack, "host": "100.77.65.108",
		"exe": filepath.Join(dir, "engine"), "parallel": 1,
		"args":   []any{"--pack", ".", "--kv", "q4_0", "--max-context", "131072", "--mtp", "./mtp", "--ple-gguf", "./ple-fp8.gguf", "--spec", "4"},
		"env":    map[string]any{"STRATA_LATENT_DENSE": filepath.Join(pack, "latent_dense_q4.bin"), "STRATA_IO_PREFETCH": "0"},
		"vision": map[string]any{"exe": filepath.Join(dir, "vision"), "model": "./model-skeleton.gguf", "mmproj": "./mmproj-BF16.gguf", "gpu": false}}
	viper.Set("strata.python", filepath.Join(dir, "python"))
	viper.Set("strata.server", filepath.Join(dir, "server.py"))
	viper.Set("profiles.test", map[string]any{"backend": "strata", "model_dir": pack, "port": 8094,
		"runtime_config": filepath.Join(dir, "runtime.json"), "api_key_file": filepath.Join(dir, "key"), "inventory_file": filepath.Join(dir, "inventory.json")})
	return dir, runtime
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name    string
		change  func(string, map[string]any)
		context int
		want    string
	}{
		{name: "When a qualified pack is started, it should preserve vision MTP and tuning", context: 65536},
		{name: "When a snapshot file is truncated, it should reject before launch", change: func(d string, _ map[string]any) { _ = os.WriteFile(filepath.Join(d, "pack/experts.bin"), nil, 0600) }, want: "wrong size"},
		{name: "When the Q4 latent table is absent, it should reject before launch", change: func(d string, _ map[string]any) { _ = os.Remove(filepath.Join(d, "pack/latent_dense_q4.bin")) }, want: "latent_dense_q4"},
		{name: "When a drafter file is absent, it should reject before launch", change: func(d string, _ map[string]any) { _ = os.Remove(filepath.Join(d, "pack/mtp/draft_vocab.bin")) }, want: "draft_vocab"},
		{name: "When the runtime points at another pack, it should reject the mismatch", change: func(d string, c map[string]any) { c["cwd"] = d }, want: "cwd"},
		{name: "When the runtime advertises another model, it should reject the mismatch", change: func(_ string, c map[string]any) { c["model_name"] = "other" }, want: "model_name"},
		{name: "When the host is public, it should reject accidental exposure", change: func(_ string, c map[string]any) { c["host"] = "8.8.8.8" }, want: "private"},
		{name: "When the host is wildcard, it should reject accidental exposure", change: func(_ string, c map[string]any) { c["host"] = "0.0.0.0" }, want: "private"},
		{name: "When the key is readable by others, it should reject the secret permissions", change: func(d string, _ map[string]any) { _ = os.Chmod(filepath.Join(d, "key"), 0644) }, want: "group/world"},
		{name: "When context exceeds the model limit, it should reject the override", context: 524288, want: "exceeds"},
		{name: "When arguments are malformed, it should return an error without panicking", change: func(_ string, c map[string]any) { c["args"] = []any{map[string]any{"bad": true}} }, want: "strings"},
		{name: "When the isolated SDK is absent, it should reject before launch", change: func(_ string, c map[string]any) { c["lib_dirs"] = []any{"/nonexistent/auriga-sdk"} }, want: "library directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			dir, c := qualifiedProfile(t)
			if tt.change != nil {
				tt.change(dir, c)
			}
			data, err := json.Marshal(c)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(os.WriteFile(filepath.Join(dir, "runtime.json"), data, 0600)).To(Succeed())
			before, err := os.ReadFile(filepath.Join(dir, "pack/model.json"))
			g.Expect(err).NotTo(HaveOccurred())
			r, err := Resolve("test", tt.context)
			if tt.want != "" {
				g.Expect(err).To(MatchError(ContainSubstring(tt.want)))
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(r.Context).To(Equal(65536))
			g.Expect(r.Spec()).To(Equal("mtp"))
			g.Expect(r.Vision()).To(BeTrue())
			g.Expect(r.Config["parallel"]).To(BeNumerically("==", 1))
			g.Expect(r.Config["env"]).To(HaveKeyWithValue("STRATA_IO_PREFETCH", "0"))
			g.Expect(r.Config["args"]).To(ContainElements("--kv", "q4_0", "65536"))
			g.Expect(r.Config["api_key"]).To(Equal("private"))
			after, err := os.ReadFile(filepath.Join(dir, "pack/model.json"))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(after).To(Equal(before))
		})
	}
}

func TestPackProtection(t *testing.T) {
	t.Run("When a GGUF symlink points into a Strata pack, it should exclude it from pruning", func(t *testing.T) {
		g := NewWithT(t)
		dir, _ := qualifiedProfile(t)
		link := filepath.Join(dir, "linked.gguf")
		g.Expect(os.Symlink(filepath.Join(dir, "pack/model-skeleton.gguf"), link)).To(Succeed())
		g.Expect(ContainsFile(link)).To(BeTrue())
		g.Expect(ContainsFile(filepath.Join(dir, "other.gguf"))).To(BeFalse())
	})
}

func TestResolveSlotContext(t *testing.T) {
	tests := []struct {
		name        string
		port        int
		profilePort int
		wantPort    int
	}{
		{name: "When a MoE profile has no explicit port, it should use the configured second slot", wantPort: 9101},
		{name: "When slot 1 is selected, it should override the profile port", port: 9100, profilePort: 8094, wantPort: 9100},
		{name: "When slot 2 is selected, it should use the configured second slot", port: 9101, wantPort: 9101},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			dir, c := qualifiedProfile(t)
			viper.Set("llama_server.slot_1_port", 9100)
			viper.Set("llama_server.slot_2_port", 9101)
			viper.Set("profiles.test.type", "moe")
			viper.Set("profiles.test.port", tt.profilePort)
			viper.Set("profiles.test.ctx_size", 262144)
			data, err := json.Marshal(c)
			g.Expect(err).NotTo(HaveOccurred())
			path := filepath.Join(dir, "runtime.json")
			g.Expect(os.WriteFile(path, data, 0600)).To(Succeed())
			r, err := ResolveOnPort("test", 0, tt.port)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(r.Port).To(Equal(tt.wantPort))
			g.Expect(r.Config["port"]).To(Equal(tt.wantPort))
			g.Expect(r.Context).To(Equal(262144))
			g.Expect(r.Config["args"]).To(ContainElements("--max-context", "262144", "--mtp", "./mtp", "--kv", "q4_0"))
			g.Expect(r.Spec()).To(Equal("mtp"))
			g.Expect(r.Vision()).To(BeTrue())
			g.Expect(r.Config["api_key"]).To(Equal("private"))
			after, err := os.ReadFile(path)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(after).To(Equal(data))
		})
	}
}
