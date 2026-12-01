package strata

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

func TestServiceLifecycle(t *testing.T) {
	tests := []struct {
		name                               string
		persistent, fail, loosePermissions bool
	}{
		{name: "When a daemon starts, it should own all children without enabling reboot startup"},
		{name: "When persistent startup succeeds, it should enable the owned service", persistent: true},
		{name: "When readiness fails, it should stop every child and not mark the profile active", fail: true},
		{name: "When old state has permissive modes, it should protect launch credentials before starting", loosePermissions: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			bin := t.TempDir()
			log := filepath.Join(home, "calls")
			t.Setenv("CALL_LOG", log)
			g.Expect(os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CALL_LOG\"\n"), 0700)).To(Succeed())
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			state := filepath.Join(home, ".local/state/auriga/strata")
			if tt.loosePermissions {
				g.Expect(os.MkdirAll(state, 0755)).To(Succeed())
				g.Expect(os.Chmod(state, 0755)).To(Succeed())
				g.Expect(os.WriteFile(filepath.Join(state, "8094-edge.runtime.json"), []byte("{}"), 0644)).To(Succeed())
				g.Expect(os.Chmod(filepath.Join(state, "8094-edge.runtime.json"), 0644)).To(Succeed())
			}
			r := Runtime{Name: "edge", Port: 8094, ModelDir: "/data/immutable pack", Python: "/opt/python", Server: "/opt/server.py", Host: "100.77.65.108", Config: map[string]any{"model_name": "edge0", "api_key": "never-in-unit", "env": map[string]any{"STRATA_IO_PREFETCH": "0"}}}
			err := Start(t.Context(), r, tt.persistent, func(context.Context) error {
				if tt.fail {
					return fmt.Errorf("wrong model")
				}
				return nil
			})
			if tt.fail {
				g.Expect(err).To(MatchError(ContainSubstring("wrong model")))
				g.Expect(ActiveProfile(8094)).To(BeEmpty())
			} else {
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(ActiveProfile(8094)).To(Equal("edge"))
				// No profile defaults exist here: rollback must use the saved launch.
				previous, err := Previous("edge", 8094)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(previous).To(Equal(r))
			}
			data, err := os.ReadFile(filepath.Join(home, ".config/systemd/user", Unit(8094)))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(data)).To(ContainSubstring("KillMode=control-group"))
			g.Expect(string(data)).To(ContainSubstring("MemorySwapMax=0"))
			g.Expect(string(data)).NotTo(ContainSubstring("never-in-unit"))
			info, err := os.Stat(filepath.Join(home, ".local/state/auriga/strata/8094-edge.json"))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(info.Mode().Perm()).To(Equal(os.FileMode(0600)))
			info, err = os.Stat(filepath.Join(state, "8094-edge.runtime.json"))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(info.Mode().Perm()).To(Equal(os.FileMode(0600)))
			info, err = os.Stat(state)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(info.Mode().Perm()).To(Equal(os.FileMode(0700)))
			unit, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", Unit(8094)))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(unit)).To(ContainSubstring("WorkingDirectory=/data/immutable pack\n"))
			calls, err := os.ReadFile(log)
			g.Expect(err).NotTo(HaveOccurred())
			if tt.fail {
				g.Expect(string(calls)).To(ContainSubstring("stop " + Unit(8094)))
				g.Expect(string(calls)).NotTo(ContainSubstring("--user enable"))
			} else {
				action := "disable"
				if tt.persistent {
					action = "enable"
				}
				g.Expect(string(calls)).To(ContainSubstring(action + " " + Unit(8094)))
			}
			g.Expect(strings.Contains(string(data), "--gpu-layers")).To(BeFalse())
		})
	}
}
