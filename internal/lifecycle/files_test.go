package lifecycle

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/jparrill/auriga-cli/internal/instances"
	. "github.com/onsi/gomega"
)

type fileTestEnvironment struct {
	testEnvironment
	launch func(instances.Instance) error
}

func (e *fileTestEnvironment) Recovery(_ context.Context, instance instances.Instance) (Launch, error) {
	e.calls = append(e.calls, "prepare "+instance.Profile)
	return testLaunch(func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return e.launch(instance)
	}), nil
}

func TestRefreshFiles(t *testing.T) {
	tests := []struct {
		name        string
		unmanaged   bool
		failRestart bool
		wantCalls   []string
	}{
		{
			name:      "When one slot consumes the asset, it should restart that slot and leave the other running",
			wantCalls: []string{"prepare affected", "stop affected", "publish", "start replacement"},
		},
		{
			name:        "When a replacement fails to start, it should restore files before relaunching the prior instance",
			failRestart: true,
			wantCalls:   []string{"prepare affected", "stop affected", "publish", "start replacement", "restore files", "start original"},
		},
		{
			name:      "When the consumer is unmanaged, it should leave all instances and files untouched",
			unmanaged: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			t.Setenv("HOME", t.TempDir())
			first, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			second, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			ports := [2]int{first.Addr().(*net.TCPAddr).Port, second.Addr().(*net.TCPAddr).Port}
			g.Expect(first.Close()).To(Succeed())
			g.Expect(second.Close()).To(Succeed())
			affected := instances.Instance{Port: ports[0], Profile: "affected", Owner: &instances.Owner{PID: 20}}
			unrelated := instances.Instance{Port: ports[1], Profile: "unrelated", Owner: &instances.Owner{PID: 25}}
			if tt.unmanaged {
				affected.Owner = nil
			}
			env := &fileTestEnvironment{testEnvironment: testEnvironment{active: []instances.Instance{affected, unrelated}, stopClears: true}}
			published := false
			env.launch = func(instance instances.Instance) error {
				if published {
					env.calls = append(env.calls, "start replacement")
					if tt.failRestart {
						return errors.New("replacement unhealthy")
					}
				} else {
					env.calls = append(env.calls, "start original")
				}
				instance.Owner = &instances.Owner{PID: 21}
				env.active = append(env.active, instance)
				return nil
			}
			update := FileUpdate{
				Consumers: func(ctx context.Context) ([]instances.Instance, error) {
					return env.Inspect(ctx, affected.Port)
				},
				Publish: func() error {
					env.calls = append(env.calls, "publish")
					published = true
					return nil
				},
				Restore: func() error {
					env.calls = append(env.calls, "restore files")
					published = false
					return nil
				},
			}
			err = RefreshFiles(t.Context(), ports, env, update)
			switch {
			case tt.unmanaged:
				g.Expect(err).To(MatchError(ContainSubstring("unmanaged")))
			case tt.failRestart:
				g.Expect(err).To(MatchError(ContainSubstring("replacement unhealthy")))
			default:
				g.Expect(err).NotTo(HaveOccurred())
			}
			g.Expect(env.calls).To(Equal(tt.wantCalls))
			g.Expect(published).To(Equal(!tt.unmanaged && !tt.failRestart))
			current, err := env.Inspect(t.Context(), unrelated.Port)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(current).To(Equal([]instances.Instance{unrelated}))
			current, err = env.Inspect(t.Context(), affected.Port)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(current).To(HaveLen(1))
		})
	}
}
