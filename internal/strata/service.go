package strata

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func Unit(port int) string { return fmt.Sprintf("auriga-strata-%d.service", port) }

func control(args ...string) error {
	out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return nil
}

func Active(port int) bool     { return control("is-active", "--quiet", Unit(port)) == nil }
func Stop(port int) error      { return control("stop", Unit(port)) }
func Persistent(port int) bool { return control("is-enabled", "--quiet", Unit(port)) == nil }

// Previous restores the effective launch, independent of edited profile defaults.
func Previous(name string, port int) (Runtime, error) {
	var r Runtime
	dir, err := stateDir()
	if err != nil {
		return r, err
	}
	data, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("%d-%s.runtime.json", port, name)))
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	if r.Name != name || r.Port != port || r.Config == nil || r.Model() == "" {
		return r, fmt.Errorf("invalid saved Strata launch")
	}
	return r, nil
}

func stateDir() (string, error) {
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".local", "state", "auriga", "strata"), nil
}

func ActiveProfile(port int) string {
	dir, err := stateDir()
	if err != nil {
		return ""
	}
	data, _ := os.ReadFile(filepath.Join(dir, strconv.Itoa(port)+".profile"))
	return strings.TrimSpace(string(data))
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, "$", "$$").Replace(s) + `"`
}

func UnitContent(r Runtime, path string) string {
	return fmt.Sprintf(`[Unit]
Description=Auriga Strata (%s)
After=network-online.target

[Service]
Type=simple
WorkingDirectory=%s
ExecStart=%s %s --engine strata --config %s --host %s --port %d
KillMode=control-group
TimeoutStopSec=45
LimitMEMLOCK=infinity
MemoryMax=70G
MemorySwapMax=0
UMask=0077
Restart=no

[Install]
WantedBy=default.target
`, r.Name, strings.NewReplacer(`\`, `\\`, "%", "%%", "\n", `\n`, "\r", `\r`).Replace(r.ModelDir),
		quote(r.Python), quote(r.Server), quote(path), quote(r.Host), r.Port)
}

// Start uses a cgroup for every mode so stopping the wrapper also stops its
// engine and vision children. Private runtime copies never modify pack files.
func Start(parent context.Context, r Runtime, persistent bool, ready func(context.Context) error) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, fmt.Sprintf("%d-%s.json", r.Port, r.Name))
	data, err := json.MarshalIndent(r.Config, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return err
	}
	snapshot, err := json.Marshal(r)
	if err != nil {
		return err
	}
	snapshotPath := filepath.Join(dir, fmt.Sprintf("%d-%s.runtime.json", r.Port, r.Name))
	if err := os.WriteFile(snapshotPath, snapshot, 0600); err != nil {
		return err
	}
	if err := os.Chmod(snapshotPath, 0600); err != nil {
		return err
	}
	{
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		units := filepath.Join(home, ".config", "systemd", "user")
		if err := os.MkdirAll(units, 0755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(units, Unit(r.Port)), []byte(UnitContent(r, path)), 0600); err != nil {
			return err
		}
		if err := control("daemon-reload"); err != nil {
			return err
		}
		if err := control("start", Unit(r.Port)); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !Active(r.Port) {
					cancel()
					return
				}
			}
		}
	}()
	if err := ready(ctx); err != nil {
		stopErr := Stop(r.Port)
		return fmt.Errorf("strata readiness failed: %w (cleanup: %v)", err, stopErr)
	}
	action := "disable"
	if persistent {
		action = "enable"
	}
	{
		if err := control(action, Unit(r.Port)); err != nil {
			_ = Stop(r.Port)
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(r.Port)+".profile"), []byte(r.Name), 0600); err != nil {
		_ = Stop(r.Port)
		return err
	}
	return nil
}
