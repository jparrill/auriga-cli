package modelassets

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/gomega"
)

func TestRestorePartiallyPublishedAssets(t *testing.T) {
	t.Run("When an asset changes during publication, it should roll back earlier replacements and keep the changed asset", func(t *testing.T) {
		g := NewWithT(t)
		dir := t.TempDir()
		refresh := &StagedRefresh{}
		defer refresh.Close()
		for _, name := range []string{"model.gguf", "draft.gguf"} {
			path := filepath.Join(dir, name)
			download := path + ".staged"
			g.Expect(os.WriteFile(path, []byte("original"), 0600)).To(Succeed())
			g.Expect(os.WriteFile(download, []byte("verified"), 0600)).To(Succeed())
			original, err := os.Stat(path)
			g.Expect(err).NotTo(HaveOccurred())
			replacement, err := os.Stat(download)
			g.Expect(err).NotTo(HaveOccurred())
			refresh.files = append(refresh.files, stagedAsset{path: path, download: download, original: original, replacement: replacement})
		}
		g.Expect(os.WriteFile(refresh.files[1].path, []byte("externally changed"), 0600)).To(Succeed())
		g.Expect(refresh.Publish()).To(MatchError(ContainSubstring("changed during sync")))
		g.Expect(refresh.Restore()).To(Succeed())
		for i, want := range []string{"original", "externally changed"} {
			data, err := os.ReadFile(refresh.files[i].path)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(data)).To(Equal(want))
		}
		g.Expect(refresh.Backups()).To(BeEmpty())
	})
}
