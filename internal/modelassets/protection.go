package modelassets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/instances"
	"github.com/spf13/viper"
)

func ConfiguredReferences() map[string]bool {
	refs := make(map[string]bool)
	for name := range viper.GetStringMap("profiles") {
		key := "profiles." + name + "."
		for _, field := range []string{"model", "mmproj", "dflash", "mtp_drafter"} {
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
	ggufDir := config.ExpandHome(viper.GetString("llama_server.gguf_dir"))
	projectorDir := config.ExpandHome(viper.GetString("llama_server.mmproj_dir"))
	for name := range viper.GetStringMap("profiles") {
		key := "profiles." + name + "."
		for _, field := range []string{"model", "dflash", "mtp_drafter"} {
			if file := viper.GetString(key + field); file != "" {
				active = append(active, assetPath(ggufDir, file))
			}
		}
		if file := viper.GetString(key + "mmproj"); file != "" {
			active = append(active, assetPath(projectorDir, file), assetPath(filepath.Join(projectorDir, name), file))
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
