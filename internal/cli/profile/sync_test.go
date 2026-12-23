package profile

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/ui"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestProfileSyncRefresh(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		dryRun      bool
		badBytes    bool
		shared      bool
		conflicting bool
		download    bool
		wantErr     string
	}{
		{
			name: "When a non-interactive sync finds a mismatch, it should keep the existing asset",
			args: []string{"fixture"},
		},
		{
			name: "When forcing a dry-run, it should preview without downloading or replacing the asset",
			args: []string{"--name", "fixture", "--force"}, dryRun: true,
		},
		{
			name: "When forcing sync for one profile, it should only redownload its mismatched drafter",
			args: []string{"fixture", "--force"}, download: true,
		},
		{
			name: "When two profiles share the same source, it should replace the shared drafter only once",
			args: []string{"--force"}, shared: true, download: true,
		},
		{
			name: "When an unselected profile uses a different source for the same drafter, it should refuse the replacement",
			args: []string{"fixture", "--force"}, shared: true, conflicting: true, wantErr: "different source",
		},
		{
			name: "When the replacement fails verification, it should preserve the original file",
			args: []string{"fixture", "--force"}, download: true, badBytes: true, wantErr: "replacement verification failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			ui.InitLogger(false)
			viper.Reset()
			t.Cleanup(viper.Reset)
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("HF_TOKEN", "test-token")
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			for binary, body := range map[string]string{"pgrep": "exit 1", "ps": "exit 0", "podman": "exit 0", "systemctl": "exit 1"} {
				g.Expect(os.WriteFile(filepath.Join(dir, binary), []byte("#!/bin/sh\n"+body+"\n"), 0700)).To(Succeed())
			}
			dryRun, transport := config.DryRun, http.DefaultTransport
			t.Cleanup(func() { config.DryRun, http.DefaultTransport = dryRun, transport })
			config.DryRun = tt.dryRun

			viper.Set("profiles.fixture.repo", "test/model")
			viper.Set("profiles.fixture.model", "model.gguf")
			viper.Set("profiles.fixture.dflash", "draft.gguf")
			viper.Set("profiles.other.model", "other.gguf")
			viper.Set("profiles.other.repo", "unselected/model")
			if tt.shared {
				viper.Set("profiles.other.model", "model.gguf")
				viper.Set("profiles.other.dflash", "draft.gguf")
				if !tt.conflicting {
					viper.Set("profiles.other.repo", "test/model")
				}
			}
			viper.Set("llama_server.gguf_dir", dir)
			model, oldDraft, newDraft := "model", "draft-v1", "draft-v2"
			modelPath, draftPath := filepath.Join(dir, "model.gguf"), filepath.Join(dir, "draft.gguf")
			g.Expect(os.WriteFile(modelPath, []byte(model), 0600)).To(Succeed())
			g.Expect(os.WriteFile(draftPath, []byte(oldDraft), 0600)).To(Succeed())

			var downloads []string
			http.DefaultTransport = setupTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "/api/models/test/model/tree/main":
					body = fmt.Sprintf(`[
						{"path":"model.gguf","size":%d,"lfs":{"oid":"%x"}},
						{"path":"draft.gguf","size":%d,"lfs":{"oid":"%x"}}
					]`, len(model), sha256.Sum256([]byte(model)), len(newDraft), sha256.Sum256([]byte(newDraft)))
				case "/test/model/resolve/main/draft.gguf":
					downloads = append(downloads, req.Header.Get("Range"))
					body = newDraft
					if tt.badBytes {
						body = oldDraft
					}
				default:
					t.Errorf("unexpected request: %s", req.URL.Path)
					return nil, fmt.Errorf("unexpected request: %s", req.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)),
					ContentLength: int64(len(body)), Header: make(http.Header)}, nil
			})

			cmd := newProfileSyncCmd()
			cmd.SetArgs(tt.args)
			cmd.SetIn(strings.NewReader(""))
			var output bytes.Buffer
			cmd.SetOut(&output)
			var syncErr error
			summary := captureValidateOutput(t, func() {
				syncErr = cmd.ExecuteContext(t.Context())
			})
			g.Expect(summary).To(MatchRegexp(`Warnings\s+1\s`), "a shared SHA256 mismatch counts as one warning")
			if tt.wantErr != "" {
				g.Expect(syncErr).To(MatchError(ContainSubstring(tt.wantErr)))
			} else {
				g.Expect(syncErr).NotTo(HaveOccurred())
			}
			wantDraft := oldDraft
			if tt.download {
				g.Expect(downloads).To(Equal([]string{""}), "a replacement must start from scratch")
				if !tt.badBytes {
					wantDraft = newDraft
					backups, err := filepath.Glob(filepath.Join(dir, ".auriga-previous-*", "draft.gguf"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(backups).To(HaveLen(1))
					saved, err := os.ReadFile(backups[0])
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(string(saved)).To(Equal(oldDraft))
				}
			} else {
				g.Expect(downloads).To(BeEmpty())
				g.Expect(output.String()).To(ContainSubstring("draft.gguf"))
			}
			data, err := os.ReadFile(draftPath)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(data)).To(Equal(wantDraft))
			data, err = os.ReadFile(modelPath)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(data)).To(Equal(model))
			staged, err := filepath.Glob(filepath.Join(dir, ".auriga-download-*"))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(staged).To(BeEmpty())
		})
	}
}
