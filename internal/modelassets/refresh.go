package modelassets

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/huggingface"
	"github.com/jparrill/auriga-cli/internal/strata"
)

// SyncMismatches records confirmed SHA256 mismatches without changing the existing files.
type SyncMismatches map[string]syncMismatch

type syncMismatch struct {
	repo, file, hash string
	size             int64
	original         os.FileInfo
	err              error
}

func (m SyncMismatches) record(path string, mismatch syncMismatch) {
	real, err := canonicalPath(path)
	if err != nil {
		mismatch.err = err
		real = path
	}
	if previous, ok := m[real]; ok {
		switch {
		case previous.err != nil:
			mismatch.err = previous.err
		case previous.hash != mismatch.hash:
			mismatch.err = fmt.Errorf("conflicting upstream hashes for %s", real)
		}
	}
	m[real] = mismatch
}

func (m SyncMismatches) Paths() []string {
	return slices.Sorted(maps.Keys(m))
}

type StagedRefresh struct {
	files []stagedAsset
}

type stagedAsset struct {
	path, download, backupDir string
	original, replacement     os.FileInfo
	published                 bool
}

// Stage downloads each replacement beside the destination and checks it against
// the same upstream metadata that prompted the replacement.
func (m SyncMismatches) Stage(ctx context.Context) (*StagedRefresh, error) {
	paths := m.Paths()
	for _, path := range paths {
		if err := m[path].err; err != nil {
			return nil, err
		}
		if !m[path].original.Mode().IsRegular() || strata.ContainsFile(path) {
			return nil, fmt.Errorf("cannot replace protected or non-regular asset %s", path)
		}
	}

	refresh := &StagedRefresh{}
	for _, path := range paths {
		mismatch := m[path]
		download, err := downloadToTemp(ctx, path, huggingface.DownloadURL(mismatch.repo, mismatch.file), mismatch.file)
		if err != nil {
			refresh.Close()
			return nil, err
		}
		refresh.files = append(refresh.files, stagedAsset{path: path, download: download, original: mismatch.original})
		info, err := verifyReplacement(download, mismatch)
		if err != nil {
			refresh.Close()
			return nil, fmt.Errorf("replacement verification failed for %s: %w", path, err)
		}
		refresh.files[len(refresh.files)-1].replacement = info
	}
	return refresh, nil
}

func verifyReplacement(path string, mismatch syncMismatch) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() == 0 || (mismatch.size > 0 && info.Size() != mismatch.size) {
		return nil, fmt.Errorf("unexpected size: %d bytes (upstream: %d)", info.Size(), mismatch.size)
	}
	hash, err := exec.HashFileSHA256(path, mismatch.file)
	if err != nil {
		return nil, err
	}
	if hash != mismatch.hash {
		return nil, errors.New("SHA256 differs from the verified upstream metadata")
	}
	return info, os.Chmod(path, mismatch.original.Mode().Perm())
}

func (r *StagedRefresh) Check() error {
	for _, file := range r.files {
		if err := requireUnchanged(file.path, file.original); err != nil {
			return err
		}
	}
	return nil
}

// Publish is called while the managed slots are locked and any consumers are
// stopped. A backup hard link keeps the previous revision without a copy.
func (r *StagedRefresh) Publish() error {
	for i := range r.files {
		file := &r.files[i]
		if err := requireUnchanged(file.path, file.original); err != nil {
			return err
		}
		dir, err := os.MkdirTemp(filepath.Dir(file.path), ".auriga-previous-")
		if err != nil {
			return err
		}
		file.backupDir = dir
		if err := os.Link(file.path, file.backup()); err != nil {
			return err
		}
		if err := os.Rename(file.download, file.path); err != nil {
			return err
		}
		file.published = true
	}
	return nil
}

func (r *StagedRefresh) Restore() error {
	var result error
	for i := len(r.files) - 1; i >= 0; i-- {
		file := &r.files[i]
		if !file.published {
			continue
		}
		err := requireUnchanged(file.path, file.replacement)
		if err == nil {
			err = os.Rename(file.backup(), file.path)
		}
		if err != nil {
			result = errors.Join(result, fmt.Errorf("cannot restore %s (previous file: %s): %w", file.path, file.backup(), err))
			continue
		}
		file.published = false
	}
	return result
}

func (r *StagedRefresh) Backups() []string {
	var paths []string
	for _, file := range r.files {
		if file.published {
			paths = append(paths, file.backup())
		}
	}
	return paths
}

func (r *StagedRefresh) Close() {
	for _, file := range r.files {
		_ = os.Remove(file.download)
		if file.backupDir != "" && !file.published {
			_ = os.Remove(file.backup())
			_ = os.Remove(file.backupDir)
		}
	}
}

func (f stagedAsset) backup() string {
	return filepath.Join(f.backupDir, filepath.Base(f.path))
}

func requireUnchanged(path string, expected os.FileInfo) error {
	actual, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("cannot recheck %s: %w", path, err)
	}
	if !os.SameFile(actual, expected) || actual.Size() != expected.Size() || !actual.ModTime().Equal(expected.ModTime()) {
		return fmt.Errorf("%s changed during sync; run sync again", path)
	}
	return nil
}

func canonicalPath(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(real)
}
