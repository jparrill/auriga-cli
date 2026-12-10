package modelassets

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/huggingface"
	"github.com/jparrill/auriga-cli/internal/ui"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

type syncRepairTransport func(*http.Request) (*http.Response, error)

func (f syncRepairTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSyncProfileRepairsIncompleteFiles(t *testing.T) {
	const complete = "complete model fixture"
	tests := []struct {
		name        string
		field       string
		model       string
		file        string
		prefix      string
		shortReply  bool
		rejectRange bool
		noHash      bool
		dryRun      bool
		freshRetry  bool
		badFresh    bool
		wantStatus  string
	}{
		{
			name:  "When an existing model is incomplete, it should resume it before reporting success",
			field: "model", model: "model.gguf", file: "model.gguf", wantStatus: "ok",
		},
		{
			name:  "When a model shard is incomplete, it should resume only that shard",
			field: "model", model: "model-00001-of-00002.gguf", file: "model-00002-of-00002.gguf", wantStatus: "ok",
		},
		{
			name:  "When a DFlash drafter is incomplete, it should resume it",
			field: "dflash", model: "model.gguf", file: "drafter.gguf", wantStatus: "ok",
		},
		{
			name:  "When an MTP drafter is incomplete, it should resume it",
			field: "mtp_drafter", model: "model.gguf", file: "drafter.gguf", wantStatus: "ok",
		},
		{
			name:  "When a projector is incomplete, it should resume it",
			field: "mmproj", model: "model.gguf", file: "mmproj.gguf", wantStatus: "ok",
		},
		{
			name:  "When a resumed download is still short, it should fail instead of reporting success",
			field: "model", model: "model.gguf", file: "model.gguf", shortReply: true, wantStatus: "fail",
		},
		{
			name:  "When an older DFlash revision is shorter, it should retry with a clean download",
			field: "dflash", model: "model.gguf", file: "drafter.gguf",
			prefix: "old drafter", freshRetry: true, wantStatus: "ok",
		},
		{
			name:  "When the clean retry also fails verification, it should leave no usable drafter",
			field: "dflash", model: "model.gguf", file: "drafter.gguf",
			prefix: "old drafter", freshRetry: true, badFresh: true, wantStatus: "fail",
		},
		{
			name:  "When the server rejects the resume range, it should not accept an incomplete file",
			field: "model", model: "model.gguf", file: "model.gguf", rejectRange: true, wantStatus: "fail",
		},
		{
			name:  "When upstream has no hash, it should verify the resumed file by size",
			field: "model", model: "model.gguf", file: "model.gguf", noHash: true, wantStatus: "ok",
		},
		{
			name:  "When an existing local drafter has a different hash, it should preserve that revision",
			field: "dflash", model: "model.gguf", file: "drafter.gguf",
			prefix: strings.Repeat("x", len(complete)), wantStatus: "skip",
		},
		{
			name:  "When dry-running an incomplete model, it should preserve the original file",
			field: "model", model: "model.gguf", file: "model.gguf", dryRun: true, wantStatus: "ok",
		},
		{
			name:  "When dry-running an incomplete projector, it should preserve the original file",
			field: "mmproj", model: "model.gguf", file: "mmproj.gguf", dryRun: true, wantStatus: "ok",
		},
		{
			name:  "When dry-running an incomplete drafter, it should preserve the original file",
			field: "dflash", model: "model.gguf", file: "drafter.gguf", dryRun: true, wantStatus: "ok",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			ui.InitLogger(false)
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Setenv("HF_TOKEN", "offline-test-token")
			oldDryRun := config.DryRun
			t.Cleanup(func() { config.DryRun = oldDryRun })
			config.DryRun = tt.dryRun
			dir := t.TempDir()
			mmprojDir := t.TempDir()
			viper.Set("profiles.repair.repo", "test/model")
			viper.Set("profiles.repair.model", tt.model)
			viper.Set("llama_server.gguf_dir", dir)
			viper.Set("llama_server.mmproj_dir", mmprojDir)

			assets := map[string]string{tt.model: complete, tt.file: complete}
			for file, data := range assets {
				g.Expect(os.WriteFile(filepath.Join(dir, file), []byte(data), 0600)).To(Succeed())
			}
			path := filepath.Join(dir, tt.file)
			if tt.field != "model" {
				viper.Set("profiles.repair."+tt.field, tt.file)
			}
			if tt.field == "mmproj" {
				path = filepath.Join(mmprojDir, "repair", tt.file)
				g.Expect(os.MkdirAll(filepath.Dir(path), 0700)).To(Succeed())
			}
			prefix := complete[:10]
			if tt.prefix != "" {
				prefix = tt.prefix
			}
			g.Expect(os.WriteFile(path, []byte(prefix), 0600)).To(Succeed())

			var ranges []string
			oldTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = oldTransport })
			http.DefaultTransport = syncRepairTransport(func(req *http.Request) (*http.Response, error) {
				status := http.StatusOK
				var body string
				switch req.URL.Path {
				case "/api/models/test/model/tree/main":
					var files []huggingface.RepoFile
					for file, data := range assets {
						hash := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
						if tt.noHash {
							hash = ""
						}
						files = append(files, huggingface.RepoFile{Path: file, Size: int64(len(data)),
							LFS: &huggingface.LFSInfo{OID: hash, Size: int64(len(data))}})
					}
					encoded, err := json.Marshal(files)
					if err != nil {
						return nil, err
					}
					body = string(encoded)
				case "/test/model/resolve/main/" + tt.file:
					rangeHeader := req.Header.Get("Range")
					ranges = append(ranges, rangeHeader)
					body = complete
					if rangeHeader != "" {
						offset, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rangeHeader, "bytes="), "-"))
						if err != nil || offset < 0 || offset >= len(complete) {
							return nil, fmt.Errorf("expected a valid resumable request, got %q", rangeHeader)
						}
						status = http.StatusPartialContent
						body = complete[offset:]
						if tt.shortReply {
							body = body[:len(body)-1]
						}
						if tt.rejectRange {
							status = http.StatusRequestedRangeNotSatisfiable
							body = ""
						}
					} else if tt.badFresh && len(ranges) == 2 {
						body = strings.Repeat("x", len(complete))
					}
				default:
					return nil, fmt.Errorf("unexpected offline request: %s", req.URL.Path)
				}
				return &http.Response{
					StatusCode: status, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: req,
				}, nil
			})

			result := SyncProfile("repair")
			g.Expect(result.Status).To(Equal(tt.wantStatus), result.Detail)
			if tt.wantStatus == "skip" || tt.dryRun {
				g.Expect(ranges).To(BeEmpty())
				data, err := os.ReadFile(path)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(data)).To(Equal(prefix))
				saved, err := filepath.Glob(path + ".invalid-*")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(saved).To(BeEmpty())
				return
			}
			expectedRanges := []string{fmt.Sprintf("bytes=%d-", len(prefix))}
			if tt.freshRetry {
				expectedRanges = append(expectedRanges, "")
				saved, err := filepath.Glob(path + ".invalid-*")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(saved).To(HaveLen(1), "the mixed revision should remain available for inspection")
				staged, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".auriga-download-*.partial"))
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(staged).To(BeEmpty())
			}
			g.Expect(ranges).To(Equal(expectedRanges))
			if tt.wantStatus == "fail" {
				g.Expect(result.Detail).To(ContainSubstring("verification failed"))
				_, err := os.Stat(path)
				g.Expect(os.IsNotExist(err)).To(BeTrue(), "invalid downloads must not be usable by switch")
				saved, err := filepath.Glob(path + ".invalid-*")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(saved).To(HaveLen(1), "invalid bytes should be preserved for inspection")
				g.Expect(Sync("repair")).To(Succeed(), "retrying should download a clean revision")
				data, err := os.ReadFile(path)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(data)).To(Equal(complete))
				expectedRanges = append(expectedRanges, "")
				g.Expect(ranges).To(Equal(expectedRanges))
				g.Expect(SyncProfile("repair").Status).To(Equal("skip"))
				g.Expect(ranges).To(Equal(expectedRanges), "the repaired file should not be downloaded again")
				return
			}
			data, err := os.ReadFile(path)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(data)).To(Equal(complete))
			g.Expect(VerifyFile("repair", tt.file, path, "test/model", tt.file)).To(BeTrue())
			g.Expect(SyncProfile("repair").Status).To(Equal("skip"))
			g.Expect(ranges).To(Equal(expectedRanges), "verified files should not be downloaded again")
		})
	}
}
