// Package modelassets manages files shared by model and profile operations.
package modelassets

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/huggingface"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/viper"
)

type SyncResult struct {
	Name   string
	Status string // "ok", "skip", "fail", "warn"
	Detail string
}

func Sync(name string) error {
	return SyncMismatches(nil).SyncWith(name, SyncProfile)
}

func (mismatches SyncMismatches) SyncWith(name string, syncOne func(string) SyncResult) error {
	var results []SyncResult

	if name != "" {
		existing := viper.GetStringMap(fmt.Sprintf("profiles.%s", name))
		if len(existing) == 0 {
			return fmt.Errorf("profile %q not found", name)
		}
		ui.Info("Syncing profile " + ui.ModelStyle.Render(name))
		results = []SyncResult{syncOne(name)}
	} else {
		results = syncAllProfiles(syncOne)
	}

	printSyncSummary(results, len(mismatches))
	for _, result := range results {
		if result.Status == "fail" {
			return fmt.Errorf("profile sync failed: %s: %s", result.Name, result.Detail)
		}
	}
	return nil
}

func SyncProfile(name string) SyncResult {
	return SyncProfileContext(context.Background(), name)
}

func SyncProfileContext(ctx context.Context, name string) SyncResult {
	return SyncMismatches(nil).SyncProfile(ctx, name)
}

func (mismatches SyncMismatches) SyncProfile(ctx context.Context, name string) SyncResult {
	adapter, err := config.ProfileLoRA(viper.GetViper(), name)
	if err != nil {
		return SyncResult{Name: name, Status: "fail", Detail: err.Error()}
	}
	result := syncModelFiles(ctx, name, mismatches)
	if adapter.Path == "" || result.Status == "fail" {
		return result
	}
	status, detail, err := syncLoRA(ctx, adapter)
	if err != nil {
		return SyncResult{Name: name, Status: "fail", Detail: err.Error()}
	}
	ui.Info(fmt.Sprintf("[%s] %s", name, detail))
	if result.Status == "warn" || (result.Status == "ok" && status == "skip") {
		return result
	}
	return SyncResult{Name: name, Status: status, Detail: detail}
}

func syncModelFiles(ctx context.Context, name string, mismatches SyncMismatches) SyncResult {
	if strata.IsProfile(name) {
		if _, err := strata.Resolve(name, 0); err != nil {
			return SyncResult{Name: name, Status: "fail", Detail: err.Error()}
		}
		return SyncResult{Name: name, Status: "ok", Detail: "local Strata pack and runtime verified (no download)"}
	}
	if backend := viper.GetString("profiles." + name + ".backend"); backend == "vllm" || backend == "podman" {
		ui.Ok(fmt.Sprintf("[%s] %s backend — assets are provisioned separately", name, backend))
		return SyncResult{Name: name, Status: "skip", Detail: backend + " backend"}
	}

	repo := viper.GetString(fmt.Sprintf("profiles.%s.repo", name))
	model := viper.GetString(fmt.Sprintf("profiles.%s.model", name))
	mmproj := viper.GetString(fmt.Sprintf("profiles.%s.mmproj", name))

	if model == "" {
		detail := "profile has no model configured"
		ui.Fail(fmt.Sprintf("[%s] %s", name, detail))
		return SyncResult{Name: name, Status: "fail", Detail: detail}
	}

	home, _ := os.UserHomeDir()
	templates, err := llamaserver.VerifyChatTemplates(viper.GetStringSlice("profiles."+name+".flags"), home, os.TempDir())
	if err != nil {
		ui.Fail(fmt.Sprintf("[%s] %v", name, err))
		return SyncResult{Name: name, Status: "fail", Detail: err.Error()}
	}
	ggufDir := config.ExpandHome(viper.GetString("llama_server.gguf_dir"))
	mmprojDir := config.ExpandHome(viper.GetString("llama_server.mmproj_dir"))

	modelPath := filepath.Join(ggufDir, model)
	modelExists := FileExists(modelPath)

	if modelExists {
		if parts := SplitFiles(filepath.Base(model)); parts != nil {
			dir := filepath.Dir(model)
			for _, p := range parts {
				if dir != "." {
					p = filepath.Join(dir, p)
				}
				if !FileExists(filepath.Join(ggufDir, p)) {
					modelExists = false
					break
				}
			}
		}
	}

	if modelExists && repo != "" {
		if parts := SplitFiles(filepath.Base(model)); parts != nil {
			dir := filepath.Dir(model)
			for _, p := range parts {
				repoFile := p
				if dir != "." {
					repoFile = filepath.Join(dir, p)
				}
				partPath := filepath.Join(ggufDir, repoFile)
				if !mismatches.verify(name, repoFile, partPath, repo, repoFile) {
					modelExists = false
					break
				}
			}
		} else {
			modelExists = mismatches.verify(name, model, modelPath, repo, model)
		}
	}

	mmprojExists := true
	if mmproj != "" {
		mmprojPath := ExistingProjector(mmprojDir, name, mmproj)
		scopedPath := filepath.Join(mmprojDir, name, mmproj)
		switch {
		case mmprojPath == "":
			mmprojExists = false
		case mmprojPath != scopedPath:
			// A generic flat filename may belong to a different profile.
			mmprojExists = repo != "" && verifyFileIntegrity(name, mmproj, mmprojPath, repo, RepoFilename(mmproj, repo), true, nil) == verifiedFile
		case repo != "":
			originalName := RepoFilename(mmproj, repo)
			mmprojExists = mismatches.verify(name, mmproj, mmprojPath, repo, originalName)
		}
	}

	mtpDrafter := viper.GetString(fmt.Sprintf("profiles.%s.mtp_drafter", name))
	mtpDrafterRepo := viper.GetString(fmt.Sprintf("profiles.%s.mtp_drafter_repo", name))
	dflash := viper.GetString(fmt.Sprintf("profiles.%s.dflash", name))
	dflashRepo := viper.GetString(fmt.Sprintf("profiles.%s.dflash_repo", name))

	mtpDrafterExists := true
	if mtpDrafter != "" {
		drafterPath := filepath.Join(ggufDir, mtpDrafter)
		mtpDrafterExists = FileExists(drafterPath)
		if mtpDrafterExists {
			sourceRepo := mtpDrafterRepo
			if sourceRepo == "" {
				sourceRepo = repo
			}
			if sourceRepo != "" {
				mtpDrafterExists = mismatches.verify(name, mtpDrafter, drafterPath, sourceRepo, mtpDrafter)
			}
		}
	}

	dflashExists := true
	if dflash != "" {
		dflashPath := filepath.Join(ggufDir, dflash)
		dflashExists = FileExists(dflashPath)
		if dflashExists {
			drafterRepo := dflashRepo
			if drafterRepo == "" {
				drafterRepo = repo
			}
			if drafterRepo != "" {
				dflashExists = mismatches.verify(name, dflash, dflashPath, drafterRepo, dflash)
			}
		}
	}

	for _, path := range templates {
		ui.Ok(fmt.Sprintf("[%s] Verified: %s (Jinja chat template)", name, filepath.Base(path)))
	}

	allPresent := modelExists && mmprojExists && mtpDrafterExists && dflashExists
	if allPresent {
		ui.Ok(fmt.Sprintf("[%s] Model, projector and drafter files present", name))
		return SyncResult{Name: name, Status: "skip", Detail: "all files present"}
	}

	if repo == "" && mtpDrafterRepo == "" && dflashRepo == "" {
		var missing []string
		if !modelExists {
			missing = append(missing, model)
		}
		if !mmprojExists {
			missing = append(missing, mmproj)
		}
		if !mtpDrafterExists {
			missing = append(missing, mtpDrafter)
		}
		if !dflashExists {
			missing = append(missing, dflash)
		}
		detail := fmt.Sprintf("no repo — manual download needed: %s", strings.Join(missing, ", "))
		ui.Warn(fmt.Sprintf("[%s] %s", name, detail))
		return SyncResult{Name: name, Status: "warn", Detail: detail}
	}

	if !modelExists {
		filesToDownload := []string{model}
		if parts := SplitFiles(filepath.Base(model)); parts != nil {
			dir := filepath.Dir(model)
			filesToDownload = nil
			for _, p := range parts {
				if dir != "." {
					p = filepath.Join(dir, p)
				}
				filesToDownload = append(filesToDownload, p)
			}
		}

		for _, f := range filesToDownload {
			fPath := filepath.Join(ggufDir, f)
			resuming := FileExists(fPath)
			if resuming && mismatches.verify(name, f, fPath, repo, f) {
				continue
			}
			if !config.DryRun {
				if err := os.MkdirAll(filepath.Dir(fPath), 0755); err != nil {
					return SyncResult{Name: name, Status: "fail", Detail: err.Error()}
				}
			}
			url := huggingface.DownloadURL(repo, f)
			label := fmt.Sprintf("[%s] %s", name, f)
			err := exec.DownloadFile(ctx, url, fPath, label, exec.DownloadOpts{Resume: true})
			if err != nil {
				detail := fmt.Sprintf("model download failed: %v", err)
				ui.Fail(fmt.Sprintf("[%s] %s", name, detail))
				return SyncResult{Name: name, Status: "fail", Detail: detail}
			}
			if failure := finishDownload(ctx, name, f, fPath, repo, f, resuming); failure != nil {
				return *failure
			}
			info, _ := os.Stat(fPath)
			if info != nil {
				sizeGB := float64(info.Size()) / (1024 * 1024 * 1024)
				ui.Ok(fmt.Sprintf("[%s] Downloaded: %s (%.1f GB)", name, f, sizeGB))
			}
		}
	}

	if !mmprojExists {
		profileMmprojDir := filepath.Join(mmprojDir, name)
		if !config.DryRun {
			if err := os.MkdirAll(profileMmprojDir, 0755); err != nil {
				return SyncResult{Name: name, Status: "fail", Detail: err.Error()}
			}
		}
		originalName := RepoFilename(mmproj, repo)
		url := huggingface.DownloadURL(repo, originalName)
		mmprojPath := filepath.Join(profileMmprojDir, mmproj)
		resuming := FileExists(mmprojPath)
		label := fmt.Sprintf("[%s] %s", name, mmproj)
		err := exec.DownloadFile(ctx, url, mmprojPath, label, exec.DownloadOpts{Resume: true})
		if err != nil {
			if err := os.Remove(mmprojPath); err != nil && !os.IsNotExist(err) {
				return SyncResult{Name: name, Status: "fail", Detail: err.Error()}
			}
			url = huggingface.DownloadURL(repo, mmproj)
			err = exec.DownloadFile(ctx, url, mmprojPath, label, exec.DownloadOpts{Resume: true})
			if err != nil {
				detail := fmt.Sprintf("mmproj download failed: %v", err)
				ui.Fail(fmt.Sprintf("[%s] %s", name, detail))
				return SyncResult{Name: name, Status: "fail", Detail: detail}
			}
			originalName = mmproj
			resuming = false
		}
		if failure := finishDownload(ctx, name, mmproj, mmprojPath, repo, originalName, resuming); failure != nil {
			return *failure
		}
		ui.Ok(fmt.Sprintf("[%s] Downloaded: %s", name, mmproj))
	}

	for _, drafter := range []struct{ file, drafterRepo, field string }{
		{mtpDrafter, mtpDrafterRepo, "mtp_drafter"},
		{dflash, dflashRepo, "dflash"},
	} {
		if drafter.file == "" {
			continue
		}
		drafterPath := filepath.Join(ggufDir, drafter.file)
		if (drafter.field == "mtp_drafter" && mtpDrafterExists) ||
			(drafter.field == "dflash" && dflashExists) {
			continue
		}
		sourceRepo := drafter.drafterRepo
		if sourceRepo == "" {
			sourceRepo = repo
		}
		if sourceRepo == "" {
			ui.Warn(fmt.Sprintf("[%s] %s missing, no repo to download from", name, drafter.field))
			continue
		}
		url := huggingface.DownloadURL(sourceRepo, drafter.file)
		label := fmt.Sprintf("[%s] %s", name, drafter.file)
		resuming := FileExists(drafterPath)
		err := exec.DownloadFile(ctx, url, drafterPath, label, exec.DownloadOpts{Resume: true})
		if err != nil {
			detail := fmt.Sprintf("%s download failed: %v", drafter.field, err)
			ui.Fail(fmt.Sprintf("[%s] %s", name, detail))
			return SyncResult{Name: name, Status: "fail", Detail: detail}
		}
		if failure := finishDownload(ctx, name, drafter.file, drafterPath, sourceRepo, drafter.file, resuming); failure != nil {
			return *failure
		}
		info, _ := os.Stat(drafterPath)
		if info != nil {
			sizeGB := float64(info.Size()) / (1024 * 1024 * 1024)
			ui.Ok(fmt.Sprintf("[%s] Downloaded: %s (%.1f GB)", name, drafter.file, sizeGB))
		}
	}

	return SyncResult{Name: name, Status: "ok", Detail: "downloaded"}
}

func SyncAllProfiles() []SyncResult {
	return syncAllProfiles(SyncProfile)
}

func syncAllProfiles(syncOne func(string) SyncResult) []SyncResult {
	profiles := viper.GetStringMap("profiles")
	if len(profiles) == 0 {
		ui.Warn("No profiles configured")
		return nil
	}

	ui.Info("Syncing profile files")

	var results []SyncResult
	for name := range profiles {
		results = append(results, syncOne(name))
	}
	return results
}

func PrintSyncSummary(results []SyncResult) {
	printSyncSummary(results, 0)
}

func printSyncSummary(results []SyncResult, mismatches int) {
	if len(results) == 0 {
		return
	}

	var ok, skip, fail, checked, restarted int
	warn := mismatches
	for _, r := range results {
		switch r.Status {
		case "ok":
			ok++
		case "skip":
			skip++
		case "warn":
			warn++
		case "fail":
			fail++
		case "image-checked":
			checked++
		case "image-restarted":
			restarted++
		}
	}

	fields := []ui.OrderedParam{
		{Key: "Downloaded", Value: fmt.Sprint(ok)},
		{Key: "Already present", Value: fmt.Sprint(skip)},
		{Key: "Warnings", Value: fmt.Sprint(warn)},
		{Key: "Failed", Value: fmt.Sprint(fail)},
	}
	if warn > 0 {
		fields[2].Value = ui.WarningStyle.Render(fields[2].Value)
	}
	if fail > 0 {
		fields[3].Value = ui.ErrorStyle.Render(fields[3].Value)
	}
	if checked+restarted != 0 {
		fields = append(fields,
			ui.OrderedParam{Key: "Podman checked", Value: fmt.Sprint(checked)},
			ui.OrderedParam{Key: "Podman restarted", Value: fmt.Sprint(restarted)})
	}
	_ = ui.PrintFields(os.Stdout, "Sync results", fields...)
}

// RepoFilename reverses the mmproj rename that setup/create apply.
// Profile stores "RepoBase-mmproj-f16.gguf" but the HF repo has "mmproj-f16.gguf".
func RepoFilename(profileName, repo string) string {
	repoBase := filepath.Base(repo)
	repoBase = strings.TrimSuffix(repoBase, "-GGUF")
	if strings.HasPrefix(profileName, repoBase+"-") {
		return profileName[len(repoBase)+1:]
	}
	return profileName
}

func finishDownload(ctx context.Context, name, displayName, path, repo, repoFilename string, resuming bool) *SyncResult {
	result := verifyFileIntegrity(name, displayName, path, repo, repoFilename, true, nil)
	if result == verifiedFile {
		return nil
	}

	// Keep invalid bytes for inspection, but do not leave a mixed-revision file
	// where a subsequent switch could mistake it for an existing local revision.
	detail := fmt.Sprintf("download verification failed: %s", path)
	saved, err := quarantineDownload(path)
	switch {
	case err != nil:
		detail += fmt.Sprintf("; could not move invalid file aside: %v", err)
	case result == differentFileHash && resuming && ctx.Err() == nil:
		ui.Warn(fmt.Sprintf("[%s] %s did not match after resuming; downloading from scratch", name, displayName))
		if err := retryDownload(ctx, name, displayName, path, repo, repoFilename); err == nil {
			return nil
		} else {
			detail += fmt.Sprintf("; saved as %s; fresh download failed: %v", saved, err)
		}
	default:
		detail += fmt.Sprintf("; saved as %s — sync again for a fresh download", saved)
	}
	ui.Fail(fmt.Sprintf("[%s] %s", name, detail))
	return &SyncResult{Name: name, Status: "fail", Detail: detail}
}

func quarantineDownload(path string) (string, error) {
	saved, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".invalid-*")
	if err != nil {
		return "", err
	}
	if err := saved.Close(); err != nil {
		_ = os.Remove(saved.Name())
		return "", err
	}
	if err := os.Rename(path, saved.Name()); err != nil {
		_ = os.Remove(saved.Name())
		return "", err
	}
	return saved.Name(), nil
}

func retryDownload(ctx context.Context, name, displayName, path, repo, repoFilename string) error {
	label := fmt.Sprintf("[%s] %s", name, displayName)
	staged, err := downloadToTemp(ctx, path, huggingface.DownloadURL(repo, repoFilename), label)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(staged) }()
	if verifyFileIntegrity(name, displayName, staged, repo, repoFilename, true, nil) != verifiedFile {
		return fmt.Errorf("verification failed for %s", displayName)
	}
	if err := os.Link(staged, path); err != nil {
		if os.IsExist(err) && verifyFileIntegrity(name, displayName, path, repo, repoFilename, true, nil) == verifiedFile {
			return nil
		}
		return fmt.Errorf("publish verified download: %w", err)
	}
	return nil
}

func downloadToTemp(ctx context.Context, path, url, label string) (string, error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".auriga-download-*.partial")
	if err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	if err := exec.DownloadFile(ctx, url, file.Name(), label, exec.DownloadOpts{}); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

type fileVerification int

const (
	failedFileVerification fileVerification = iota
	verifiedFile
	differentFileHash
)

// VerifyFile rejects incomplete files but allows existing local revisions whose
// hashes differ from the current upstream, with a warning.
func VerifyFile(profileName, displayName, localPath, repo, repoFilename string) bool {
	return SyncMismatches(nil).verify(profileName, displayName, localPath, repo, repoFilename)
}

func (mismatches SyncMismatches) verify(profileName, displayName, localPath, repo, repoFilename string) bool {
	return verifyFileIntegrity(profileName, displayName, localPath, repo, repoFilename, false, mismatches) != failedFileVerification
}

// Downloads must match upstream, including their hash, before reporting success.
func verifyFileIntegrity(profileName, displayName, localPath, repo, repoFilename string, strict bool, mismatches SyncMismatches) fileVerification {
	if strict && config.DryRun {
		return verifiedFile
	}
	expectedHash, expectedSize, err := huggingface.ExpectedHash(repo, repoFilename)
	if err != nil {
		if strict {
			ui.Warn(fmt.Sprintf("[%s] Cannot verify download: %v", profileName, err))
			return failedFileVerification
		}
		return verifiedFile
	}

	info, _ := os.Stat(localPath)
	if info == nil {
		return failedFileVerification
	}

	if expectedSize > 0 && info.Size() < expectedSize {
		ui.Warn(fmt.Sprintf("[%s] Incomplete: %s (%s, expected %s; %d bytes missing)",
			profileName, displayName, exec.FormatSize(info.Size()), exec.FormatSize(expectedSize), expectedSize-info.Size()))
		return failedFileVerification
	}
	if strict && expectedSize > 0 && info.Size() != expectedSize {
		ui.Warn(fmt.Sprintf("[%s] Size mismatch: %s (%d bytes, expected %d)",
			profileName, displayName, info.Size(), expectedSize))
		return failedFileVerification
	}

	if expectedHash == "" {
		return verifiedFile
	}

	label := fmt.Sprintf("[%s] %s", profileName, displayName)
	localHash, hashErr := exec.HashFileSHA256(localPath, label)
	if hashErr != nil {
		ui.Warn(fmt.Sprintf("[%s] Cannot verify hash: %v", profileName, hashErr))
		if strict {
			return failedFileVerification
		}
		return verifiedFile
	}

	if localHash != expectedHash {
		ui.Warn(fmt.Sprintf("[%s] SHA256 mismatch: %s (local file differs from HuggingFace, may be a different version)",
			profileName, displayName))
		if mismatches != nil {
			mismatches.record(localPath, syncMismatch{
				repo: repo, file: repoFilename, hash: expectedHash, size: expectedSize, original: info,
			})
		}
		return differentFileHash
	}

	ui.Ok(fmt.Sprintf("[%s] Verified: %s", profileName, displayName))
	return verifiedFile
}

func MmprojPath(profileName, mmprojFile string) string {
	mmprojDir := config.ExpandHome(viper.GetString("llama_server.mmproj_dir"))
	return filepath.Join(mmprojDir, profileName, mmprojFile)
}

func ExistingProjector(dir, profile, filename string) string {
	if filename == "" {
		return ""
	}
	for _, path := range []string{filepath.Join(dir, profile, filename), filepath.Join(dir, filename)} {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

var splitPattern = regexp.MustCompile(`^(.*)-(\d{5})-of-(\d{5})(\.gguf)$`)

func SplitFiles(filename string) []string {
	m := splitPattern.FindStringSubmatch(filename)
	if m == nil {
		return nil
	}
	total, err := strconv.Atoi(m[3])
	if err != nil || total <= 1 {
		return nil
	}
	dir := filepath.Dir(filename)
	var parts []string
	for i := 1; i <= total; i++ {
		part := fmt.Sprintf("%s-%05d-of-%05d%s", m[1], i, total, m[4])
		if dir != "." {
			part = filepath.Join(dir, filepath.Base(part))
		}
		parts = append(parts, part)
	}
	return parts
}
