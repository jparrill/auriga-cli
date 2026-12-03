package podman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

func TestStageImagePolicy(t *testing.T) {
	for _, tt := range []struct {
		name, policy                        string
		cached, failed, wantPull, wantError bool
	}{
		{"When never has a cache miss, it should fail without a pull", "never", false, false, false, true},
		{"When never has a cached image, it should pin its ID", "never", true, false, false, false},
		{"When missing has a cache miss, it should pull before resolving the ID", "missing", false, false, true, false},
		{"When missing has the image, it should reuse the local revision", "missing", true, false, false, false},
		{"When always has a cached tag, it should pin the updated revision", "always", true, false, true, false},
		{"When an always pull fails, it should refuse to fall back silently", "always", true, true, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			dir := t.TempDir()
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			t.Setenv("PODMAN_TEST_PULL", filepath.Join(dir, "pulled"))
			if tt.cached {
				t.Setenv("PODMAN_TEST_CACHED", "yes")
			}
			if tt.failed {
				t.Setenv("PODMAN_TEST_FAILED", "yes")
			}
			original, updated := strings.Repeat("a", 64), strings.Repeat("b", 64)
			fixture := `#!/bin/sh
test "$1" = --remote=false || exit 16
shift
case "$1 $2" in
  'image exists') test "$PODMAN_TEST_CACHED" = yes ;;
  'pull --quiet')
    test "$3" = localhost/test:qualified || exit 17
    touch "$PODMAN_TEST_PULL"
    test "$PODMAN_TEST_FAILED" != yes || exit 18
    echo ` + updated + ` ;;
  'image inspect')
    if test -f "$PODMAN_TEST_PULL"; then echo ` + updated + `; else echo ` + original + `; fi ;;
  *) exit 15 ;;
esac
`
			g.Expect(os.WriteFile(filepath.Join(dir, "podman"), []byte(fixture), 0700)).To(Succeed())
			l := Launch{record: record{Spec: Spec{Policy: tt.policy, Members: []Member{
				{Name: "engine", Image: "localhost/test:qualified"}, {Name: "api", Image: "localhost/test:qualified"},
			}}}}
			err := l.Stage(t.Context())
			if tt.wantError {
				g.Expect(err).To(HaveOccurred())
			} else {
				g.Expect(err).NotTo(HaveOccurred())
				want := original
				if tt.wantPull {
					want = updated
				}
				g.Expect(l.Images).To(Equal([]string{want, want}))
			}
			_, err = os.Stat(os.Getenv("PODMAN_TEST_PULL"))
			g.Expect(err == nil).To(Equal(tt.wantPull))
		})
	}
}

func TestQuadletLifecycle(t *testing.T) {
	t.Run("When a graph has an API and engine, it should persist only the approved slot mapping and image policy", func(t *testing.T) {
		g := NewWithT(t)
		r := record{Port: 18090, ID: strings.Repeat("c", 24), Images: []string{strings.Repeat("a", 64), strings.Repeat("b", 64)},
			Env: make([][][]byte, 2), Spec: Spec{Policy: "always", ContainerPort: 8731, Endpoint: "api",
				Members: []Member{
					{Name: "engine", Image: "localhost/test:engine", IPC: "host"},
					{Name: "api", Image: "localhost/test:api", Command: []string{"a b", "$HOME", "%h"}},
				},
			},
		}
		prepared, persisted := r.units(true), r.units(false)
		g.Expect(persisted).To(HaveLen(3))
		g.Expect(persisted[0].content).To(ContainSubstring("GlobalArgs=--remote=false"))
		g.Expect(persisted[1].content).To(ContainSubstring("GlobalArgs=--remote=false"))
		g.Expect(persisted[1].content).To(ContainSubstring("PodmanArgs=--ipc=host"))
		g.Expect(persisted[1].content).NotTo(ContainSubstring("PublishPort"))
		g.Expect(persisted[2].content).To(ContainSubstring("PublishPort=127.0.0.1:18090:8731/tcp"))
		r.Spec.Address = BindHost
		g.Expect(r.units(false)[2].content).To(ContainSubstring("PublishPort=0.0.0.0:18090:8731/tcp"))
		g.Expect(r.endpoint().URL).To(Equal("http://127.0.0.1:18090"))
		r.Spec.Address = "100.77.65.108"
		g.Expect(r.units(false)[2].content).To(ContainSubstring("PublishPort=100.77.65.108:18090:8731/tcp"))
		g.Expect(r.endpoint().URL).To(Equal("http://100.77.65.108:18090"))
		g.Expect(persisted[2].content).To(ContainSubstring(`Exec="a b" "$$HOME" "%%h"`))
		g.Expect(persisted[2].content).To(ContainSubstring("Pull=always"))
		g.Expect(persisted[2].content).To(ContainSubstring("WantedBy=default.target"))
		g.Expect(prepared[2].content).To(ContainSubstring("Image=" + strings.Repeat("b", 64) + "\nPull=never"))
		g.Expect(prepared[2].content).NotTo(ContainSubstring("WantedBy"))
	})
}

func TestRefreshImages(t *testing.T) {
	tests := []struct {
		name            string
		changed, failed bool
	}{
		{"When the registry returns the running image, it should stage no restart", false, false},
		{"When an image changes, it should stage only the new image and preserve the running recipe", true, false},
		{"When the registry cannot be reached, it should fail with the previous image untouched", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			dir := t.TempDir()
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			original, updated := strings.Repeat("a", 64), strings.Repeat("b", 64)
			resolved := original
			if tt.changed {
				resolved = updated
			}
			t.Setenv("PODMAN_TEST_RESOLVED", resolved)
			if tt.failed {
				t.Setenv("PODMAN_TEST_FAILED", "yes")
			}
			fixture := `#!/bin/sh
test "$1" = --remote=false || exit 16
shift
case "$1 $2" in
  'image exists') exit 0 ;;
  'pull --quiet')
    test "$3" = localhost/api:current || exit 17
    test "$PODMAN_TEST_FAILED" != yes || exit 18
    echo "sha256:$PODMAN_TEST_RESOLVED" ;;
  *) exit 15 ;;
esac
`
			g.Expect(os.WriteFile(filepath.Join(dir, "podman"), []byte(fixture), 0700)).To(Succeed())
			previous := Launch{record: record{
				Persistent: true, Port: 18090, Images: []string{original},
				Spec: Spec{Policy: "never", Address: ProbeHost, ContainerPort: 8000, Model: "api", Endpoint: "api",
					Members: []Member{{Name: "api", Image: "localhost/api:current", Command: []string{"original"}}}},
			}}
			desired := previous.Spec
			desired.Address, desired.Policy = BindHost, "always"
			desired.Members = []Member{{Name: "api", Image: "localhost/api:current", Command: []string{"edited"}}}
			next, err := previous.RefreshImages(t.Context(), desired)
			g.Expect(previous.Images).To(Equal([]string{original}))
			if tt.failed {
				g.Expect(err).To(MatchError(ContainSubstring("pull")))
				g.Expect(next).To(BeNil())
				return
			}
			g.Expect(err).NotTo(HaveOccurred())
			if !tt.changed {
				g.Expect(next).To(BeNil())
				return
			}
			g.Expect(next.Images).To(Equal([]string{updated}))
			g.Expect(next.Persistent).To(BeTrue())
			g.Expect(next.Spec.Policy).To(Equal("never"))
			g.Expect(next.Spec.Address).To(Equal(ProbeHost))
			g.Expect(next.Spec.Members[0].Command).To(Equal([]string{"original"}))
		})
	}
}
