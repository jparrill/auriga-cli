package modelassets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/podman"
	"github.com/spf13/viper"
)

func ConfiguredReferences() map[string]bool {
	refs := make(map[string]bool)
	for name := range viper.GetStringMap("profiles") {
		key := "profiles." + name + "."
		for _, field := range []string{"model", "mmproj", "dflash", "mtp_drafter", "lora"} {
			addReference(refs, viper.GetString(key+field))
		}
	}
	return refs
}

// ProtectedReferences returns no usable result if live process inspection fails.
func ProtectedReferences(ctx context.Context) (map[string]bool, error) {
	active, err := instances.ActiveGGUFs(ctx)
	if err != nil {
		return nil, err
	}
	refs := ConfiguredReferences()
	mounts, err := podman.ActiveBindSources(ctx)
	if err != nil {
		return nil, err
	}
	ggufDir := config.ExpandHome(viper.GetString("llama_server.gguf_dir"))
	projectorDir := config.ExpandHome(viper.GetString("llama_server.mmproj_dir"))
	for name := range viper.GetStringMap("profiles") {
		key := "profiles." + name + "."
		if viper.GetString(key+"backend") == podman.Backend {
			path := viper.ConfigFileUsed()
			settings, err := podman.Load(path, name)
			if err != nil {
				return nil, fmt.Errorf("cannot inspect Podman assets of %q: %w", name, err)
			}
			port := viper.GetInt(key + "port")
			if port == 0 {
				port = config.SlotPort(1)
				if viper.GetString(key+"type") == "moe" {
					port = config.SlotPort(2)
				}
			}
			spec, err := settings.Resolve(path, port)
			if err != nil {
				return nil, fmt.Errorf("cannot inspect Podman assets of %q: %w", name, err)
			}
			for _, m := range spec.Members {
				mounts = append(mounts, m.BindSources()...)
			}
			continue
		}
		for _, field := range []string{"model", "dflash", "mtp_drafter", "lora"} {
			if file := viper.GetString(key + field); file != "" {
				active = append(active, assetPath(ggufDir, file))
			}
		}
		if file := viper.GetString(key + "mmproj"); file != "" {
			active = append(active, assetPath(projectorDir, file), assetPath(filepath.Join(projectorDir, name), file))
		}
		if backend := viper.GetString(key + "backend"); backend == "" || backend == "llama-server" {
			paths, err := llamaserver.LoRAPaths(viper.GetStringSlice(key + "flags"))
			if err != nil {
				return nil, fmt.Errorf("cannot inspect configured adapters of %q: %w", name, err)
			}
			for _, file := range paths {
				addReference(refs, filepath.Base(file))
				active = append(active, assetPath(ggufDir, file))
			}
		}
	}
	for _, mount := range mounts {
		refs[filepath.Clean(mount)] = true
		if real, err := filepath.EvalSymlinks(mount); err == nil {
			refs[real] = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("cannot resolve protected Podman mount: %w", err)
		}
	}
	for _, file := range active {
		addReference(refs, file)
		parts := SplitFiles(file)
		if len(parts) == 0 {
			parts = []string{file}
		}
		for _, part := range parts {
			real, err := filepath.EvalSymlinks(part)
			switch {
			case err == nil:
				refs[real] = true
			case !errors.Is(err, os.ErrNotExist):
				return nil, fmt.Errorf("cannot resolve protected asset %q: %w", part, err)
			}
		}
	}
	return refs, nil
}

// ProtectedFile includes configured and live bind roots and their descendants.
func ProtectedFile(path string, refs map[string]bool) bool {
	if refs[filepath.Base(path)] || withinReference(path, refs) {
		return true
	}
	real, err := filepath.EvalSymlinks(path)
	return err == nil && withinReference(real, refs)
}

func withinReference(path string, refs map[string]bool) bool {
	for path = filepath.Clean(path); ; path = filepath.Dir(path) {
		if refs[path] {
			return true
		}
		if filepath.Dir(path) == path {
			return false
		}
	}
}

func assetPath(dir, file string) string {
	if filepath.IsAbs(file) {
		return filepath.Clean(file)
	}
	return filepath.Join(dir, file)
}

func addReference(refs map[string]bool, file string) {
	if file == "" {
		return
	}
	refs[file] = true
	for _, part := range SplitFiles(file) {
		refs[part] = true
	}
}
