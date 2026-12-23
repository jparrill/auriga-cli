package modelassets

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/huggingface"
)

func LoRAFileSize(adapter config.LoRA) (int64, error) {
	info, err := os.Stat(adapter.Path)
	if err != nil {
		return 0, fmt.Errorf("LoRA adapter %q: %w", adapter.File, err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return 0, fmt.Errorf("LoRA adapter %q must be a non-empty regular file", adapter.File)
	}
	return info.Size(), nil
}

type loraDigest struct {
	hash string
	size int64
}

func expectedLoRA(adapter config.LoRA) (loraDigest, error) {
	hash, size, err := huggingface.ExpectedHash(adapter.Repo, adapter.File)
	if err != nil {
		return loraDigest{}, fmt.Errorf("get LoRA metadata: %w", err)
	}
	if decoded, err := hex.DecodeString(hash); err != nil || len(decoded) != 32 || size <= 0 {
		return loraDigest{}, fmt.Errorf("LoRA adapter %q requires an upstream SHA-256 and file size", adapter.File)
	}
	return loraDigest{hash: hash, size: size}, nil
}

func (d loraDigest) verify(adapter config.LoRA) error {
	size, err := LoRAFileSize(adapter)
	if err != nil {
		return err
	}
	if size != d.size {
		return fmt.Errorf("LoRA adapter %q size mismatch: got %d bytes, expected %d", adapter.File, size, d.size)
	}
	hash, err := exec.HashFileSHA256(adapter.Path, adapter.File)
	if err != nil {
		return fmt.Errorf("hash LoRA adapter %q: %w", adapter.File, err)
	}
	if !strings.EqualFold(hash, d.hash) {
		return fmt.Errorf("LoRA adapter %q SHA-256 mismatch", adapter.File)
	}
	return nil
}

// VerifyLoRA checks the configured remote asset before a managed launch.
// Local-only adapters are checked by the server after loading.
func VerifyLoRA(adapter config.LoRA) error {
	if _, err := LoRAFileSize(adapter); err != nil || adapter.Repo == "" {
		return err
	}
	digest, err := expectedLoRA(adapter)
	if err != nil {
		return err
	}
	return digest.verify(adapter)
}

func syncLoRA(ctx context.Context, adapter config.LoRA) (string, string, error) {
	if config.DryRun {
		if adapter.Repo == "" {
			return "preview", fmt.Sprintf("[dry-run] would check local LoRA adapter %s", adapter.File), nil
		}
		return "preview", fmt.Sprintf("[dry-run] would verify or download LoRA adapter %s", adapter.File), nil
	}
	_, statErr := LoRAFileSize(adapter)
	if adapter.Repo == "" {
		return "skip", "local LoRA adapter present (no repository configured)", statErr
	}
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return "", "", statErr
	}
	digest, err := expectedLoRA(adapter)
	if err != nil {
		return "", "", err
	}
	if statErr == nil {
		return "skip", "LoRA adapter verified", digest.verify(adapter)
	}

	dir := filepath.Dir(adapter.Path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", "", err
	}
	file, err := os.CreateTemp(dir, ".auriga-lora-*.partial")
	if err != nil {
		return "", "", err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if err := file.Close(); err != nil {
		return "", "", err
	}
	staged := adapter
	staged.Path = file.Name()
	url := huggingface.DownloadURL(adapter.Repo, adapter.File)
	if err := exec.DownloadFile(ctx, url, staged.Path, adapter.File, exec.DownloadOpts{Resume: true}); err != nil {
		// Resume a partial transfer once within this sync. Other syncs have their own staging files.
		if _, statErr := LoRAFileSize(staged); statErr != nil || ctx.Err() != nil {
			return "", "", err
		}
		if retryErr := exec.DownloadFile(ctx, url, staged.Path, adapter.File, exec.DownloadOpts{Resume: true}); retryErr != nil {
			return "", "", retryErr
		}
	}
	if err := digest.verify(staged); err != nil {
		return "", "", err
	}
	// Publish only verified bytes, without replacing an existing file or another sync's result.
	if err := os.Link(staged.Path, adapter.Path); errors.Is(err, os.ErrExist) {
		return "skip", "LoRA adapter verified", digest.verify(adapter)
	} else if err != nil {
		return "", "", fmt.Errorf("publish LoRA adapter %q: %w", adapter.File, err)
	}
	return "ok", "downloaded and verified LoRA adapter " + adapter.File, nil
}
