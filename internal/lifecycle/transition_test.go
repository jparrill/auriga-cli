package lifecycle

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/jparrill/auriga-cli/internal/instances"
	. "github.com/onsi/gomega"
)

type testLaunch func(context.Context) error

func (l testLaunch) Start(ctx context.Context) error { return l(ctx) }

type testEnvironment struct {
	active        []instances.Instance
	calls         []string
	recoveryError error
	stopError     error
	restoreError  error
	stopClears    bool
	restored      *instances.Instance
}

func (e *testEnvironment) Inspect(_ context.Context, port int) ([]instances.Instance, error) {
	var matches []instances.Instance
	for _, p := range e.active {
		if p.Port == port {
			matches = append(matches, p)
		}
	}
	return matches, nil
}

func (e *testEnvironment) Recovery(_ context.Context, p instances.Instance) (Launch, error) {
	e.calls = append(e.calls, "prepare "+p.Profile)
	return testLaunch(func(context.Context) error {
		e.calls = append(e.calls, "restore "+p.Profile)
		e.restored = &p
		return e.restoreError
	}), e.recoveryError
}

func (e *testEnvironment) Stop(_ context.Context, p instances.Instance) error {
	e.calls = append(e.calls, "stop "+p.Profile)
	if e.stopClears {
		e.active = nil
	}
	return e.stopError
}

func TestSlotReplacement(t *testing.T) {
	failed := errors.New("injected failure")
	tests := []struct {
		name                           string
		changed, unmanaged, ambiguous  bool
		recovery, stop, start, restore error
		wantErr                        string
		calls                          []string
	}{
		{
			name:  "When switching from a managed backend, it should replace only the approved slot",
			calls: []string{"prepare previous", "stop previous", "start replacement"},
		},
		{
			name:    "When the approved occupant changes, it should stop nothing",
			changed: true, wantErr: "changed",
		},
		{
			name:      "When the occupant is external, it should stop nothing",
			unmanaged: true, wantErr: "unmanaged",
		},
		{
			name:      "When the slot has conflicting observations, it should stop nothing",
			ambiguous: true, wantErr: "ambiguous",
		},
		{
			name:     "When preparing recovery fails, it should leave the old instance running",
			recovery: failed, wantErr: "cannot prepare recovery", calls: []string{"prepare previous"},
		},
		{
			name: "When the previous instance cannot be stopped, it should not start a replacement",
			stop: failed, wantErr: "stop previous", calls: []string{"prepare previous", "stop previous"},
		},
		{
			name:  "When replacement readiness fails, it should restore the prior launch",
			start: failed, wantErr: "restored previous", calls: []string{"prepare previous", "stop previous", "start replacement", "restore previous"},
		},
		{
			name:  "When restoration also fails, it should report both failures",
			start: failed, restore: errors.New("restore error"), wantErr: "restore error",
			calls: []string{"prepare previous", "stop previous", "start replacement", "restore previous"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			t.Setenv("HOME", t.TempDir())
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			port := listener.Addr().(*net.TCPAddr).Port
			g.Expect(listener.Close()).To(Succeed())
			approved := instances.Instance{Port: port, Backend: "strata", Profile: "previous", Owner: &instances.Owner{Unit: "previous.service", PID: 42}}
			current := approved
			if tt.changed {
				current.Owner = &instances.Owner{Unit: "previous.service", PID: 43}
			}
			if tt.unmanaged {
				current.Owner = nil
			}
			env := testEnvironment{
				active:        []instances.Instance{current, {Port: port + 1, Profile: "other"}},
				recoveryError: tt.recovery, stopError: tt.stop, restoreError: tt.restore,
			}
			if tt.ambiguous {
				env.active = append(env.active, current)
			}
			slot := Slot{Port: port, Env: &env}
			err = slot.Apply(t.Context(), &approved, testLaunch(func(context.Context) error {
				env.calls = append(env.calls, "start replacement")
				return tt.start
			}))
			if tt.wantErr == "" {
				g.Expect(err).NotTo(HaveOccurred())
			} else {
				g.Expect(err).To(MatchError(ContainSubstring(tt.wantErr)))
			}
			g.Expect(env.calls).To(Equal(tt.calls))
		})
	}
}

func TestSlotExperiment(t *testing.T) {
	tests := []struct {
		name        string
		withPrior   bool
		cancelTrial bool
	}{
		{name: "When the slot had an occupant, it should restore it rather than the sweep profile", withPrior: true},
		{name: "When the slot was empty, it should stop the trial and leave it empty"},
		{name: "When a trial is cancelled, it should restore the original occupant with its own context", withPrior: true, cancelTrial: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			t.Setenv("HOME", t.TempDir())
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			port := listener.Addr().(*net.TCPAddr).Port
			g.Expect(listener.Close()).To(Succeed())
			env := testEnvironment{stopClears: true}
			var prior *instances.Instance
			if tt.withPrior {
				prior = &instances.Instance{Port: port, Backend: "strata", Profile: "previous", Owner: &instances.Owner{PID: 41}}
				env.active = append(env.active, *prior)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			slot := Slot{Port: port, Env: &env}
			err = slot.Experiment(ctx, prior, func(start func(string, Launch) (instances.Instance, error)) error {
				launch := testLaunch(func(context.Context) error {
					env.active = []instances.Instance{{Port: port, Profile: "trial", Backend: "llama-server", Owner: &instances.Owner{PID: 42}}}
					return nil
				})
				instance, err := start("trial", launch)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(instance.Profile).To(Equal("trial"))
				if tt.cancelTrial {
					cancel()
				}
				return ctx.Err()
			})
			if tt.cancelTrial {
				g.Expect(err).To(MatchError(context.Canceled))
			} else {
				g.Expect(err).NotTo(HaveOccurred())
			}
			g.Expect(env.calls).To(ContainElement("stop trial"))
			g.Expect(env.restored).To(Equal(prior))
		})
	}
}
