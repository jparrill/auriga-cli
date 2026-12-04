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

type testStagedLaunch struct {
	testLaunch
	stage func() error
}

func (l testStagedLaunch) Stage(context.Context) error { return l.stage() }

type testEnvironment struct {
	active        []instances.Instance
	calls         []string
	recoveryError error
	stopError     error
	restoreError  error
	stopClears    bool
	cancelOnStop  context.CancelFunc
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
	return testLaunch(func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.calls = append(e.calls, "restore "+p.Profile)
		e.restored = &p
		return e.restoreError
	}), e.recoveryError
}

func (e *testEnvironment) Stop(_ context.Context, p instances.Instance) error {
	e.calls = append(e.calls, "stop "+p.Profile)
	if e.stopClears {
		var remaining []instances.Instance
		for _, other := range e.active {
			if other.Port != p.Port {
				remaining = append(remaining, other)
			}
		}
		e.active = remaining
	}
	if e.cancelOnStop != nil {
		e.cancelOnStop()
	}
	return e.stopError
}

func TestStageBeforeSlotReplacement(t *testing.T) {
	tests := []struct {
		name       string
		stageError bool
	}{
		{"When an image cannot be staged, it should leave the approved occupant running", true},
		{"When the occupant changes during staging, it should refuse to stop the new occupant", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			t.Setenv("HOME", t.TempDir())
			previous := instances.Instance{Port: 18090, Profile: "previous", Owner: &instances.Owner{PID: 42}}
			env := testEnvironment{active: []instances.Instance{previous}}
			launch := testStagedLaunch{
				testLaunch: func(context.Context) error { t.Error("unsafe launch"); return nil },
				stage: func() error {
					if tt.stageError {
						return errors.New("registry unavailable")
					}
					env.active[0].Owner = &instances.Owner{PID: 43}
					return nil
				},
			}
			slot := Slot{Port: previous.Port, Env: &env}
			g.Expect(slot.Apply(t.Context(), &previous, launch)).NotTo(Succeed())
			g.Expect(env.calls).To(Equal([]string{"prepare previous"}))
		})
	}
}

func TestRefreshSlot(t *testing.T) {
	tests := []struct {
		name       string
		update     bool
		startError error
		wantCalls  []string
	}{
		{"When a refresh finds no revision change, it should keep the occupant running", false, nil, []string{"prepare previous"}},
		{"When a refresh stages a new revision, it should start the replacement", true, nil,
			[]string{"prepare previous", "stop previous", "start updated"}},
		{"When the updated revision fails to start, it should restore the prior launch", true, errors.New("bad image"),
			[]string{"prepare previous", "stop previous", "start updated", "restore previous"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			t.Setenv("HOME", t.TempDir())
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			g.Expect(err).NotTo(HaveOccurred())
			port := listener.Addr().(*net.TCPAddr).Port
			g.Expect(listener.Close()).To(Succeed())
			previous := instances.Instance{Port: port, Profile: "previous", Owner: &instances.Owner{PID: 42}}
			env := testEnvironment{active: []instances.Instance{previous}, stopClears: true}
			slot := Slot{Port: port, Env: &env}
			changed, err := slot.Refresh(t.Context(), previous, func(_ context.Context, recovery Launch) (Launch, error) {
				g.Expect(recovery).NotTo(BeNil())
				if !tt.update {
					return nil, nil
				}
				return testLaunch(func(context.Context) error {
					env.calls = append(env.calls, "start updated")
					return tt.startError
				}), nil
			})
			if tt.startError != nil {
				g.Expect(err).To(MatchError(ContainSubstring("restored previous")))
			} else {
				g.Expect(err).NotTo(HaveOccurred())
			}
			g.Expect(changed).To(Equal(tt.update && tt.startError == nil))
			g.Expect(env.calls).To(Equal(tt.wantCalls))
		})
	}
}

func TestSlotReplacement(t *testing.T) {
	failed := errors.New("injected failure")
	tests := []struct {
		name                           string
		changed, unmanaged, ambiguous  bool
		recovery, stop, start, restore error
		partialStop, cancelled         bool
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
			name: "When stopping fails after the port is released, it should restore the previous launch",
			stop: failed, partialStop: true, wantErr: "restored previous",
			calls: []string{"prepare previous", "stop previous", "restore previous"},
		},
		{
			name:      "When cancellation follows stopping, it should restore with a separate context",
			cancelled: true, wantErr: "restored previous",
			calls: []string{"prepare previous", "stop previous", "start replacement", "restore previous"},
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
				stopClears: tt.stop == nil || tt.partialStop,
			}
			if tt.ambiguous {
				env.active = append(env.active, current)
			}
			slot := Slot{Port: port, Env: &env}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancelled {
				env.cancelOnStop = cancel
			}
			err = slot.Apply(ctx, &approved, testLaunch(func(ctx context.Context) error {
				env.calls = append(env.calls, "start replacement")
				if err := ctx.Err(); err != nil {
					return err
				}
				return tt.start
			}))
			if tt.wantErr == "" {
				g.Expect(err).NotTo(HaveOccurred())
			} else {
				g.Expect(err).To(MatchError(ContainSubstring(tt.wantErr)))
			}
			g.Expect(env.calls).To(Equal(tt.calls))
			g.Expect(env.active).To(ContainElement(HaveField("Profile", "other")))
		})
	}
}

func TestSlotSerializesConcurrentStarts(t *testing.T) {
	t.Run("When a launch holds the selected slot, it should reject concurrent mutation of that slot", func(t *testing.T) {
		g := NewWithT(t)
		t.Setenv("HOME", t.TempDir())
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		g.Expect(err).NotTo(HaveOccurred())
		port := listener.Addr().(*net.TCPAddr).Port
		g.Expect(listener.Close()).To(Succeed())
		slot := Slot{Port: port, Env: &testEnvironment{}}
		entered, release := make(chan struct{}), make(chan struct{})
		result := make(chan error, 1)
		defer func() {
			close(release)
			g.Eventually(result).Should(Receive(Succeed()))
		}()
		go func() {
			result <- slot.Apply(t.Context(), nil, testLaunch(func(context.Context) error {
				close(entered)
				<-release
				return nil
			}))
		}()
		g.Eventually(entered).Should(BeClosed())
		err = slot.Apply(t.Context(), nil, testLaunch(func(context.Context) error {
			return errors.New("competing launch started")
		}))
		g.Expect(err).To(MatchError(ContainSubstring("cannot lock port")))
	})
}

func TestSlotExperiment(t *testing.T) {
	tests := []struct {
		name        string
		withPrior   bool
		cancelTrial bool
		stopFailure bool
	}{
		{name: "When the slot had an occupant, it should restore it rather than the sweep profile", withPrior: true},
		{name: "When the slot was empty, it should stop the trial and leave it empty"},
		{name: "When a trial is cancelled, it should restore the original occupant with its own context", withPrior: true, cancelTrial: true},
		{name: "When trial cleanup fails after releasing the port, it should still restore the original occupant", withPrior: true, stopFailure: true},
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
				if tt.stopFailure {
					env.stopError = errors.New("stop reported failure")
				}
				return ctx.Err()
			})
			if tt.cancelTrial {
				g.Expect(err).To(MatchError(context.Canceled))
			} else if tt.stopFailure {
				g.Expect(err).To(MatchError(ContainSubstring("restored previous")))
			} else {
				g.Expect(err).NotTo(HaveOccurred())
			}
			g.Expect(env.calls).To(ContainElement("stop trial"))
			g.Expect(env.restored).To(Equal(prior))
		})
	}
}
