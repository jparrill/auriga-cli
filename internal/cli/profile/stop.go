package profile

import (
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/systemd"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newProfileStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop [profile-name]",
		Short: "Stop a named profile or all Auriga-managed slots",
		Long: `Stop verified Auriga-managed instances in the configured slots.
With a profile name, stop only that profile's running instance.

Examples:
  auriga profile stop                    # Stop all llama-server instances
  auriga profile stop qwen3.6-vision     # Stop only the MoE instance`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var name string
			if len(args) == 1 {
				name = args[0]
			}
			return runManagedStop(cmd.Context(), name)
		},
	}
}

// portForProfileName resolves the port a profile would run on: an explicit
// port wins, otherwise it comes from its type (dense -> slot 1, moe -> slot 2).
func portForProfileName(name string) int {
	profileKey := fmt.Sprintf("profiles.%s", name)
	if viper.Get(profileKey+".model") == nil && viper.Get(profileKey+".model_dir") == nil {
		return 0
	}
	return llamaserver.ProfilePort(name)
}

func runProfileStopAll() error {
	ports := allProfilePorts()

	for _, port := range ports {
		if err := stopOnPort(port); err != nil {
			return err
		}
	}

	ctx := context.Background()
	out, _ := exec.RunCapture(ctx, "pgrep", []string{"-f", "llama-server"}, exec.RunOpts{})
	if strings.TrimSpace(out) != "" {
		ui.Info("Cleaning up remaining llama-server processes...")
		exec.RunCapture(ctx, "pkill", []string{"-f", "llama-server"}, exec.RunOpts{})
	}

	for _, port := range ports {
		llamaserver.StopVLLMOnPort(port)
	}

	time.Sleep(2 * time.Second)
	return nil
}

func stopOnPort(port int) error {
	if strata.Active(port) {
		return strata.Stop(port)
	}
	stopped := false

	if systemd.IsActiveOnPort(port) {
		ui.Info(fmt.Sprintf("Stopping systemd-managed server on port %d...", port))
		if err := systemd.Stop(port); err != nil {
			ui.Warn(fmt.Sprintf("systemctl stop failed on port %d: %v", port, err))
		} else {
			stopped = true
		}
	}

	if !stopped {
		pf := pidFileForPort(port)
		if pid := readPIDForPort(port); pid > 0 {
			if processExists(pid) {
				ui.Info(fmt.Sprintf("Stopping server (PID %d) on port %d...", pid, port))
				proc, err := os.FindProcess(pid)
				if err == nil {
					proc.Signal(syscall.SIGTERM)
					time.Sleep(2 * time.Second)
					proc.Kill()
					stopped = true
				}
			}
			os.Remove(pf)
		}
	}

	// vLLM may run natively or in the podman adapter; neither shows up in the
	// pid file when it was started outside auriga.
	if llamaserver.StopVLLMOnPort(port) {
		stopped = true
	}

	llamaserver.RemoveActiveProfile(port)

	if stopped {
		ui.Ok(fmt.Sprintf("stopped on port %d", port))
	}
	return nil
}

func allProfilePorts() []int {
	seen := map[int]bool{}
	for _, port := range llamaserver.AllSlotPorts() {
		seen[port] = true
	}

	profiles := viper.GetStringMap("profiles")
	for name := range profiles {
		if p := viper.GetInt(fmt.Sprintf("profiles.%s.port", name)); p > 0 {
			seen[p] = true
		}
	}

	ports := make([]int, 0, len(seen))
	for p := range seen {
		ports = append(ports, p)
	}
	return ports
}
