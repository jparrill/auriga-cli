package config

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

// LoRA is a single GGUF adapter for a native llama-server profile.
type LoRA struct {
	File, Path, Repo string
}

func ProfileLoRA(settings *viper.Viper, name string) (LoRA, error) {
	key := "profiles." + name + "."
	adapter := LoRA{File: settings.GetString(key + "lora"), Repo: settings.GetString(key + "lora_repo")}
	if adapter.File == "" && adapter.Repo == "" {
		return adapter, nil
	}
	if backend := settings.GetString(key + "backend"); backend != "" && backend != "llama-server" {
		return LoRA{}, fmt.Errorf("profile %q: lora is supported only by llama-server", name)
	}
	if !filepath.IsLocal(adapter.File) || filepath.Clean(adapter.File) != adapter.File ||
		filepath.Ext(adapter.File) != ".gguf" || strings.ContainsAny(adapter.File, "\r\n\x00") {
		return LoRA{}, fmt.Errorf("profile %q: lora must name one GGUF relative to llama_server.gguf_dir", name)
	}
	if adapter.File == settings.GetString(key+"model") {
		return LoRA{}, fmt.Errorf("profile %q: lora must be a separate file from the base model", name)
	}
	dir := ExpandHome(settings.GetString("llama_server.gguf_dir"))
	if dir == "" {
		return LoRA{}, fmt.Errorf("profile %q: lora requires llama_server.gguf_dir", name)
	}
	absolute, err := filepath.Abs(filepath.Join(dir, adapter.File))
	if err != nil {
		return LoRA{}, fmt.Errorf("profile %q: resolve LoRA path: %w", name, err)
	}
	if strings.ContainsAny(absolute, "\r\n\x00") {
		return LoRA{}, fmt.Errorf("profile %q: LoRA path contains characters unsupported by --lora", name)
	}
	adapter.Path = absolute
	if err := adapter.CheckFlags(settings.GetStringSlice(key + "flags")); err != nil {
		return LoRA{}, fmt.Errorf("profile %q: %w", name, err)
	}
	return adapter, nil
}

func (a LoRA) CheckFlags(flags []string) error {
	if a.Path != "" {
		for _, flag := range flags {
			name, _, _ := strings.Cut(flag, "=")
			if name == "--lora" || name == "--lora-scaled" {
				return fmt.Errorf("lora and %s cannot be configured together", name)
			}
		}
	}
	return nil
}
