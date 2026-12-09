package modelassets

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestProtectedReferences(t *testing.T) {
	tests := []struct {
		name, field, link string
	}{
		{"When a split model uses nested symlinks, it should protect the target of every shard", "model", "nested/model-00001-of-00002.gguf"},
		{"When the legacy projector is a symlink, it should protect its target", "mmproj", "projector.gguf"},
		{"When a configured LoRA is a symlink, it should protect its target", "lora", "nested/adapter.gguf"},
		{"When a profile uses a raw LoRA flag, it should protect the adapter's symlink target", "flags", "local-adapter.gguf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			dir := t.TempDir()
			bin := t.TempDir()
			t.Setenv("PATH", bin)
			g.Expect(os.WriteFile(filepath.Join(bin, "pgrep"), []byte("#!/bin/sh\nexit 1\n"), 0700)).To(Succeed())
			viper.Set("llama_server.gguf_dir", dir)
			viper.Set("llama_server.mmproj_dir", dir)
			if tt.field == "flags" {
				viper.Set("profiles.sample.flags", []string{"--lora-scaled", tt.link + ":0.5"})
			} else {
				viper.Set("profiles.sample."+tt.field, tt.link)
			}

			parts := SplitFiles(tt.link)
			if len(parts) == 0 {
				parts = []string{tt.link}
			}
			var targets []string
			for _, part := range parts {
				target, err := os.CreateTemp(dir, "weights-*.gguf")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(target.Close()).To(Succeed())
				link := filepath.Join(dir, part)
				g.Expect(os.MkdirAll(filepath.Dir(link), 0700)).To(Succeed())
				g.Expect(os.Symlink(target.Name(), link)).To(Succeed())
				canonical, err := filepath.EvalSymlinks(target.Name())
				g.Expect(err).NotTo(HaveOccurred())
				targets = append(targets, canonical)
			}
			refs, err := ProtectedReferences(t.Context())
			g.Expect(err).NotTo(HaveOccurred())
			for _, target := range targets {
				g.Expect(refs).To(HaveKey(target))
			}
		})
	}
}
