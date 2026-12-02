package systemd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jparrill/auriga-cli/internal/exec"
)

type ServiceConfig struct {
	ProfileName string
	ExecStart   string
	Environment []string
}

// QuoteExecArg keeps an argument intact in a systemd ExecStart line.
func QuoteExecArg(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$", "\n", `\n`, "\r", `\r`).Replace(value) + `"`
}

func UnitNameForPort(port int) string {
	return fmt.Sprintf("auriga-llama-server-%d.service", port)
}

func GenerateUnit(cfg ServiceConfig) string {
	var sb strings.Builder
	sb.WriteString("[Unit]\n")
	fmt.Fprintf(&sb, "Description=Auriga llama-server (profile: %s)\n", cfg.ProfileName)
	sb.WriteString("After=network.target\n\n")

	sb.WriteString("[Service]\n")
	sb.WriteString("Type=simple\n")
	fmt.Fprintf(&sb, "ExecStart=%s\n", cfg.ExecStart)
	for _, env := range cfg.Environment {
		fmt.Fprintf(&sb, "Environment=%s\n", env)
	}
	sb.WriteString("Restart=on-failure\n")
	sb.WriteString("RestartSec=30\n")
	sb.WriteString("StartLimitIntervalSec=600\n")
	sb.WriteString("StartLimitBurst=3\n")
	sb.WriteString("StandardOutput=journal\n")
	sb.WriteString("StandardError=journal\n\n")

	sb.WriteString("[Install]\n")
	sb.WriteString("WantedBy=default.target\n")

	return sb.String()
}

func UnitDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".config", "systemd", "user"), nil
}

func UnitPathForPort(port int) (string, error) {
	dir, err := UnitDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, UnitNameForPort(port)), nil
}

func Install(ctx context.Context, port int, content string) error {
	dir, err := UnitDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("cannot create systemd user dir: %w", err)
	}
	path := filepath.Join(dir, UnitNameForPort(port))
	temp, err := os.CreateTemp(dir, ".auriga-unit-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	defer func() { _ = temp.Close() }()
	if _, err := temp.WriteString(content); err != nil {
		return fmt.Errorf("cannot write service file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return err
	}
	return DaemonReload(ctx)
}

func DaemonReload(ctx context.Context) error {
	_, err := exec.RunCapture(ctx, "systemctl", []string{"--user", "daemon-reload"}, exec.RunOpts{})
	return err
}

func Enable(ctx context.Context, port int) error {
	_, err := exec.RunCapture(ctx, "systemctl", []string{"--user", "enable", UnitNameForPort(port)}, exec.RunOpts{})
	return err
}

func Start(ctx context.Context, port int) error {
	_, err := exec.RunCapture(ctx, "systemctl", []string{"--user", "start", UnitNameForPort(port)}, exec.RunOpts{})
	return err
}

func Stop(ctx context.Context, port int) error {
	_, err := exec.RunCapture(ctx, "systemctl", []string{"--user", "stop", UnitNameForPort(port)}, exec.RunOpts{})
	return err
}

func Disable(ctx context.Context, port int) error {
	_, err := exec.RunCapture(ctx, "systemctl", []string{"--user", "disable", UnitNameForPort(port)}, exec.RunOpts{})
	return err
}

func IsActiveOnPort(port int) bool {
	ctx := context.Background()
	out, err := exec.RunCapture(ctx, "systemctl", []string{"--user", "is-active", UnitNameForPort(port)}, exec.RunOpts{})
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) == "active"
}

func EnableLinger() error {
	user := os.Getenv("USER")
	if user == "" {
		return fmt.Errorf("USER environment variable not set")
	}
	ctx := context.Background()
	_, err := exec.RunCapture(ctx, "loginctl", []string{"enable-linger", user}, exec.RunOpts{})
	return err
}
