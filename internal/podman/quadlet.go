package podman

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func systemctl(ctx context.Context, args ...string) (string, error) {
	return output(ctx, "systemctl", append([]string{"--user"}, args...)...)
}

func quadletDir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "containers", "systemd"), nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".config", "containers", "systemd"), err
}

func (r record) endpointUnit() string { return r.name(len(r.Images)-1) + ".service" }

type unitFile struct {
	file, unit, content string
}

func (r record) units(exact bool) []unitFile {
	files := make([]unitFile, 0, len(r.Images)+1)
	if len(r.Images) > 1 {
		body := fmt.Sprintf("[Unit]\nPartOf=%s\n\n[Network]\nGlobalArgs=--remote=false\nNetworkName=%s\nLabel=%s=%s\n",
			r.endpointUnit(), r.network(), launchLabel, r.ID)
		files = append(files, unitFile{r.network() + ".network", r.network() + "-network.service", body})
	}
	dir, _ := r.dir()
	for i, m := range r.Spec.Members {
		name := r.name(i)
		endpoint := m.Name == r.Spec.Endpoint
		var b strings.Builder
		b.WriteString("[Unit]\nDescription=Auriga managed inference container\n")
		if !endpoint {
			fmt.Fprintf(&b, "PartOf=%s\n", r.endpointUnit())
		}
		// The graph is already topologically sorted. A linear dependency chain
		// preserves the same start/stop order as direct Podman without extra units.
		if i > 0 {
			fmt.Fprintf(&b, "Requires=%s.service\nAfter=%s.service\n", r.name(i-1), r.name(i-1))
		}
		b.WriteString("\n[Service]\nTimeoutStartSec=180\n\n[Container]\nGlobalArgs=--remote=false\n")
		image, policy := m.Image, r.Spec.Policy
		if exact {
			image, policy = strings.TrimPrefix(r.Images[i], "sha256:"), "never"
		}
		fmt.Fprintf(&b, "ContainerName=%s\nImage=%s\nPull=%s\nLabel=%s=%s\nLabel=%s=%s\n",
			name, image, policy, launchLabel, r.ID, memberLabel, m.Name)
		if endpoint {
			fmt.Fprintf(&b, "PublishPort=%s\n", r.publish())
		}
		if len(r.Images) > 1 {
			fmt.Fprintf(&b, "Network=%s.network\nNetworkAlias=%s\n", r.network(), m.Name)
		}
		if m.IPC != "" {
			fmt.Fprintf(&b, "PodmanArgs=--ipc=%s\n", m.IPC)
		}
		for _, option := range []struct {
			key    string
			values []string
		}{{"AddDevice", m.Devices}, {"GroupAdd", m.Groups}, {"Volume", m.Volumes}, {"Ulimit", m.Ulimits}} {
			for _, value := range option.values {
				fmt.Fprintf(&b, "%s=%s\n", option.key, quadletValue(value))
			}
		}
		for j := range r.Env[i] {
			fmt.Fprintf(&b, "EnvironmentFile=%s\n", quadletValue(filepath.Join(dir, envName(i, j))))
		}
		if len(m.Entrypoint) != 0 {
			encoded, _ := json.Marshal(m.Entrypoint)
			fmt.Fprintf(&b, "Entrypoint=%s\n", escapeUnit(string(encoded)))
		}
		if len(m.Command) != 0 {
			b.WriteString("Exec=")
			for i, arg := range m.Command {
				if i != 0 {
					b.WriteByte(' ')
				}
				b.WriteString(strconv.Quote(escapeUnit(arg)))
			}
			b.WriteByte('\n')
		}
		if endpoint && !exact {
			b.WriteString("\n[Install]\nWantedBy=default.target\n")
		}
		files = append(files, unitFile{name + ".container", name + ".service", b.String()})
	}
	return files
}

func escapeUnit(s string) string { return strings.NewReplacer("%", "%%", "$", "$$").Replace(s) }

// Quadlet's single-value fields do not strip surrounding quotes.
func quadletValue(s string) string {
	return escapeUnit(strings.ReplaceAll(s, "\\", "\\\\"))
}

func (r record) startUnits(ctx context.Context) error {
	if err := r.writeUnits(true); err != nil {
		return err
	}
	if _, err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := r.verifyUnits(ctx); err != nil {
		return err
	}
	_, err := systemctl(ctx, "start", r.endpointUnit())
	return err
}

func (r record) writeUnits(exact bool) error {
	dir, err := quadletDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for i, file := range r.units(exact) {
		path := filepath.Join(dir, file.file)
		data, err := os.ReadFile(path)
		if exact {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("source for Quadlet already exists or is inaccessible: %s", path)
			}
		} else if err != nil || string(data) != r.units(true)[i].content {
			return fmt.Errorf("source for Quadlet has changed: %s", path)
		}
		if err := atomicWrite(path, []byte(file.content)); err != nil {
			return err
		}
	}
	return nil
}

func (r record) verifyUnits(ctx context.Context) error {
	dir, err := quadletDir()
	if err != nil {
		return err
	}
	for _, file := range r.units(false) {
		path := filepath.Join(dir, file.file)
		source, err := systemctl(ctx, "show", "-p", "SourcePath", "--value", file.unit)
		if err != nil || source != path {
			return fmt.Errorf("could not verify generated Quadlet %s (expected %s)", file.unit, path)
		}
	}
	return nil
}

func (r record) stopUnits(ctx context.Context, partial bool) error {
	dir, err := quadletDir()
	if err != nil {
		return err
	}
	canonical, exact := r.units(false), r.units(true)
	var installed []unitFile
	for i, file := range canonical {
		path := filepath.Join(dir, file.file)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) && partial {
			continue
		}
		if err != nil || (string(data) != file.content && (!partial || string(data) != exact[i].content)) {
			return fmt.Errorf("cannot verify Quadlet source %s", path)
		}
		installed = append(installed, file)
	}
	for i := range r.Images {
		found, err := exists(ctx, "container", r.name(i))
		if err != nil {
			return err
		}
		if found {
			container, err := inspect(ctx, r.name(i))
			if err != nil || !r.matches(container, i) {
				return fmt.Errorf("cannot verify container for %s", r.name(i))
			}
		}
	}
	for i := len(installed) - 1; i >= 0; i-- {
		file := installed[i]
		path := filepath.Join(dir, file.file)
		source, err := systemctl(ctx, "show", "-p", "SourcePath", "--value", file.unit)
		switch {
		case err == nil && source == path:
			if _, err := systemctl(ctx, "stop", file.unit); err != nil {
				return err
			}
		case partial && source == "":
			// A failure before daemon-reload can leave an unregistered source.
		default:
			return fmt.Errorf("cannot verify generated Quadlet %s", file.unit)
		}
	}
	for _, file := range installed {
		if err := os.Remove(filepath.Join(dir, file.file)); err != nil {
			return err
		}
	}
	if len(installed) != 0 {
		_, err = systemctl(ctx, "daemon-reload")
	}
	return err
}
