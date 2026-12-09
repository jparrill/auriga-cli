package modelassets

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/huggingface"
	"github.com/jparrill/auriga-cli/internal/ui"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestProfileSyncLoRA(t *testing.T) {
	const artifact = "GGUF adapter fixture"
	const filename = "nested/adapter.gguf"
	tests := []struct {
		name        string
		local       string
		response    string
		interrupted bool
		dryRun      bool
		wantStatus  string
		wantFile    string
		wantRanges  []string
	}{
		{
			name:     "When a nested LoRA is missing, it should publish the verified file",
			response: artifact, wantStatus: "ok", wantFile: artifact, wantRanges: []string{""},
		},
		{
			name:     "When transferring a LoRA is interrupted, it should resume the staged download",
			response: artifact, interrupted: true, wantStatus: "ok", wantFile: artifact, wantRanges: []string{"", "bytes=4-"},
		},
		{
			name:     "When LoRA bytes have the right size but the wrong hash, it should fail without publishing",
			response: strings.Repeat("x", len(artifact)), wantStatus: "fail", wantRanges: []string{""},
		},
		{
			name:  "When a different LoRA file already exists, it should preserve it and fail",
			local: strings.Repeat("x", len(artifact)), wantStatus: "fail",
			wantFile: strings.Repeat("x", len(artifact)),
		},
		{
			name:  "When the verified LoRA is already present, it should skip the download",
			local: artifact, wantStatus: "skip", wantFile: artifact,
		},
		{
			name:   "When sync is a dry run, it should not fetch metadata or create adapter directories",
			dryRun: true, wantStatus: "preview",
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
			basePath := filepath.Join(dir, "base.gguf")
			adapterPath := filepath.Join(dir, filename)
			g.Expect(os.WriteFile(basePath, []byte("base"), 0600)).To(Succeed())
			if tt.local != "" {
				g.Expect(os.MkdirAll(filepath.Dir(adapterPath), 0700)).To(Succeed())
				g.Expect(os.WriteFile(adapterPath, []byte(tt.local), 0600)).To(Succeed())
			}
			viper.Set("llama_server.gguf_dir", dir)
			viper.Set("profiles.adapted.model", "base.gguf")
			viper.Set("profiles.adapted.lora", filename)
			viper.Set("profiles.adapted.lora_repo", "test/adapters")

			var ranges []string
			var calls int
			oldTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = oldTransport })
			http.DefaultTransport = syncRepairTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				status := http.StatusOK
				var body io.Reader
				var length int
				switch req.URL.Path {
				case "/api/models/test/adapters/tree/main/nested":
					encoded, err := json.Marshal([]huggingface.RepoFile{
						{Path: filename, Size: int64(len(artifact)), LFS: &huggingface.LFSInfo{
							OID: fmt.Sprintf("%x", sha256.Sum256([]byte(artifact))), Size: int64(len(artifact)),
						}},
					})
					if err != nil {
						return nil, err
					}
					body, length = strings.NewReader(string(encoded)), len(encoded)
				case "/test/adapters/resolve/main/" + filename:
					rangeHeader := req.Header.Get("Range")
					ranges = append(ranges, rangeHeader)
					payload := tt.response
					if rangeHeader == "bytes=4-" {
						status = http.StatusPartialContent
						payload = payload[4:]
					}
					body, length = strings.NewReader(payload), len(payload)
					if tt.interrupted && rangeHeader == "" {
						body = io.MultiReader(strings.NewReader(payload[:4]), iotest.ErrReader(io.ErrUnexpectedEOF))
					}
				default:
					return nil, fmt.Errorf("unexpected offline request: %s", req.URL.Path)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(body), ContentLength: int64(length)}, nil
			})

			result := SyncProfileContext(t.Context(), "adapted")
			g.Expect(result.Status).To(Equal(tt.wantStatus), result.Detail)
			g.Expect(ranges).To(Equal(tt.wantRanges))
			data, err := os.ReadFile(adapterPath)
			if tt.wantFile == "" {
				g.Expect(err).To(MatchError(os.ErrNotExist))
			} else {
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(data)).To(Equal(tt.wantFile))
			}
			g.Expect(filepath.Glob(filepath.Join(filepath.Dir(adapterPath), ".auriga-lora-*.partial"))).To(BeEmpty())
			if tt.dryRun {
				g.Expect(calls).To(BeZero())
				_, err := os.Stat(filepath.Dir(adapterPath))
				g.Expect(err).To(MatchError(os.ErrNotExist))
			}
		})
	}
}
