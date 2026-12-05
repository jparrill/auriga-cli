package podman

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jparrill/auriga-cli/internal/inference"
)

const launchLabel = "io.auriga.launch"
const memberLabel = "io.auriga.member"

var imageID = regexp.MustCompile(`^(sha256:)?[0-9a-f]{64}$`)
var launchID = regexp.MustCompile(`^[0-9a-f]{24}$`)

type Launch struct {
	record
	restoreInactive bool
}

type record struct {
	Spec       Spec
	Profile    string
	Port       int
	ID         string
	Persistent bool
	Images     []string
	Containers []string
	Env        [][][]byte
}

type Container struct {
	ID, Name, Image, ImageDigest string
	Config                       struct{ Labels map[string]string }
	State                        struct {
		Running bool
		Pid     int
	}
	HostConfig      struct{ IpcMode string }
	NetworkSettings struct {
		Ports    map[string][]struct{ HostIP, HostPort string }
		Networks map[string]json.RawMessage
	}
	Mounts []struct{ Type, Source string }
}

type Observation struct {
	Profile, LaunchID, Unit string
	Publication, ImageRef   string
	Container               Container
	Port                    int
	Owned                   bool
	Endpoint                inference.Endpoint
}

func Prepare(ctx context.Context, spec Spec, name string, port int, persistent bool) (*Launch, error) {
	if port < 1 || port > 65535 {
		return nil, errors.New("invalid Podman host port")
	}
	if err := requireRootless(ctx); err != nil {
		return nil, err
	}
	if err := checkLocalAddress(spec.Address); err != nil {
		return nil, err
	}
	if persistent {
		if _, err := output(ctx, "systemctl", "--user", "show-environment"); err != nil {
			return nil, errors.New("persistent Podman launches require a running systemd user manager")
		}
	}
	env, err := spec.preflight()
	if err != nil {
		return nil, err
	}
	return &Launch{record: record{Spec: spec, Profile: name, Port: port, Persistent: persistent, Env: env}}, nil
}

func checkLocalAddress(address string) error {
	if address == BindHost || net.ParseIP(address).IsLoopback() {
		return nil
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return fmt.Errorf("cannot verify Podman bind address: %w", err)
	}
	for _, local := range addrs {
		host, _, err := net.ParseCIDR(local.String())
		if err == nil && host.String() == address {
			return nil
		}
	}
	return fmt.Errorf("bind address %s is not assigned on this host", address)
}

func requireRootless(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return errors.New("managed Podman workloads require local Linux")
	}
	local, err := output(ctx, "podman", "info", "--format", "{{.Host.Security.Rootless}}")
	if err != nil || local != "true" {
		return errors.New("managed Podman workloads require an accessible rootless Podman store")
	}
	return nil
}

func (s Spec) CheckFiles() error {
	_, err := s.preflight()
	return err
}

func (s Spec) preflight() ([][][]byte, error) {
	env := make([][][]byte, len(s.Members))
	for i, m := range s.Members {
		for _, path := range m.BindSources() {
			if _, err := os.Stat(path); err != nil {
				return nil, fmt.Errorf("service %q bind source: %w", m.Name, err)
			}
		}
		for _, device := range m.Devices {
			path, _, _ := strings.Cut(device, ":")
			if _, err := os.Stat(path); err != nil {
				return nil, fmt.Errorf("service %q device: %w", m.Name, err)
			}
		}
		for _, path := range m.EnvFiles {
			info, err := os.Stat(path)
			if err != nil {
				return nil, fmt.Errorf("service %q env_file: %w", m.Name, err)
			}
			if !info.Mode().IsRegular() || info.Size() > 1<<20 {
				return nil, fmt.Errorf("service %q env_file must be a regular file up to 1 MiB", m.Name)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("service %q env_file: %w", m.Name, err)
			}
			for line := range strings.SplitSeq(string(data), "\n") {
				line = strings.TrimSpace(line)
				if line != "" && !strings.HasPrefix(line, "#") && !validAssignment(line) {
					return nil, fmt.Errorf("service %q env_file requires explicit KEY=value entries", m.Name)
				}
			}
			env[i] = append(env[i], data)
		}
		if len(m.Environment) != 0 {
			env[i] = append(env[i], []byte(strings.Join(m.Environment, "\n")+"\n"))
		}
	}
	return env, nil
}

func (m Member) BindSources() []string {
	out := make([]string, 0, len(m.Volumes))
	for _, mount := range m.Volumes {
		path, _, _ := strings.Cut(mount, ":")
		out = append(out, path)
	}
	return out
}

// Stage resolves all images after confirmation, before the slot is disturbed.
func (l *Launch) Stage(ctx context.Context) error {
	images, err := stageImages(ctx, l.Spec, false)
	l.Images = images
	return err
}

func SyncImages(ctx context.Context, spec Spec) error {
	if err := requireRootless(ctx); err != nil {
		return err
	}
	_, err := stageImages(ctx, spec, true)
	return err
}

func stageImages(ctx context.Context, spec Spec, refresh bool) ([]string, error) {
	images := make([]string, len(spec.Members))
	cache := map[string]string{}
	for i, member := range spec.Members {
		if previous := cache[member.Image]; previous != "" {
			images[i] = previous
			continue
		}
		exists, err := exists(ctx, "image", member.Image)
		if err != nil {
			return nil, err
		}
		var id string
		if refresh || spec.Policy == "always" || (!exists && spec.Policy == "missing") {
			id, err = output(ctx, "podman", "pull", "--quiet", member.Image)
			if err != nil {
				return nil, fmt.Errorf("service %q: pull %s: %w", member.Name, member.Image, err)
			}
		} else if !exists {
			return nil, fmt.Errorf("service %q: image %s is not local (pull_policy: never)", member.Name, member.Image)
		} else {
			id, err = output(ctx, "podman", "image", "inspect", "--format", "{{.Id}}", member.Image)
		}
		if err != nil || !imageID.MatchString(id) {
			return nil, fmt.Errorf("service %q: could not resolve local image ID", member.Name)
		}
		images[i], cache[member.Image] = normalizeImageID(id), normalizeImageID(id)
	}
	return images, nil
}

func normalizeImageID(id string) string { return strings.TrimPrefix(id, "sha256:") }

// RefreshImages reuses the saved runtime and applies only new image references.
// The caller holds the slot lock and passes the verified running image IDs.
func (l *Launch) RefreshImages(ctx context.Context, desired Spec) (*Launch, error) {
	next := &Launch{record: l.record}
	next.Spec.Members = slices.Clone(l.Spec.Members)
	if l.Spec.Endpoint != desired.Endpoint || l.Spec.Model != desired.Model ||
		l.Spec.ContainerPort != desired.ContainerPort || len(l.Spec.Members) != len(desired.Members) {
		return nil, errors.New("service topology or endpoint changed; use profile switch")
	}
	for i, member := range desired.Members {
		if next.Spec.Members[i].Name != member.Name {
			return nil, errors.New("service topology changed; use profile switch")
		}
		next.Spec.Members[i].Image = member.Image
	}
	images, err := stageImages(ctx, next.Spec, true)
	if err != nil {
		return nil, err
	}
	if slices.Equal(images, l.Images) {
		return nil, nil
	}
	next.Images = images
	return next, nil
}

func (l *Launch) Start(ctx context.Context) (result error) {
	if len(l.Images) != len(l.Spec.Members) || len(l.Images) == 0 {
		return errors.New("no staged images for the Podman launch")
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	l.ID = hex.EncodeToString(nonce[:])
	l.Containers = make([]string, len(l.Images))
	dir, err := l.dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	defer func() {
		if result == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cancel()
		if err := l.stop(cleanup, true); err != nil {
			result = errors.Join(result, fmt.Errorf("clean up Podman candidate: %w", err))
		}
	}()
	if err := l.save(); err != nil {
		return err
	}
	for i, files := range l.Env {
		for j, data := range files {
			if err := atomicWrite(filepath.Join(dir, envName(i, j)), data); err != nil {
				return err
			}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if l.restoreInactive {
		// Restore boot activation, not a workload that was already down.
		if err := l.writeUnits(true); err != nil {
			return err
		}
		if err := l.writeUnits(false); err != nil {
			return err
		}
		if _, err := systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
		return l.verifyUnits(ctx)
	}
	if l.Persistent {
		if err := l.startUnits(ctx); err != nil {
			return err
		}
	} else if err := l.startDetached(ctx); err != nil {
		return err
	}
	for {
		probe, done := context.WithTimeout(ctx, 3*time.Second)
		_, inspectErr := l.verify(probe, true)
		readyErr := l.endpoint().Ready(probe)
		done()
		if inspectErr == nil && readyErr == nil {
			break
		}
		if inspectErr != nil && !errors.Is(inspectErr, context.DeadlineExceeded) {
			return fmt.Errorf("cannot verify Podman launch: %w", inspectErr)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("endpoint for Podman profile %s did not become ready: %w", l.Profile, ctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
	}
	if l.Persistent {
		// Start and qualify the exact staged images. Future systemd starts use
		// the configured references and pull policy; daemon-reload does not restart.
		if err := l.writeUnits(false); err != nil {
			return err
		}
		if _, err := systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
	}
	return nil
}

func (l *Launch) startDetached(ctx context.Context) error {
	if len(l.Images) > 1 {
		if _, err := output(ctx, "podman", "network", "create", "--label", launchLabel+"="+l.ID, l.network()); err != nil {
			return err
		}
	}
	for i, member := range l.Spec.Members {
		args := []string{"run", "--detach", "--pull=never", "--name", l.name(i)}
		args = append(args, "--label", launchLabel+"="+l.ID, "--label", memberLabel+"="+member.Name)
		if member.Name == l.Spec.Endpoint {
			args = append(args, "--publish", l.publish())
		}
		if len(l.Images) > 1 {
			args = append(args, "--network", l.network(), "--network-alias", member.Name)
		}
		args = append(args, l.options(i)...)
		if len(member.Entrypoint) != 0 {
			entrypoint, _ := json.Marshal(member.Entrypoint)
			args = append(args, "--entrypoint", string(entrypoint))
		}
		args = append(args, l.Images[i])
		id, err := output(ctx, "podman", append(args, member.Command...)...)
		if err != nil || !imageID.MatchString(id) {
			return fmt.Errorf("start Podman service %q failed: %v", member.Name, err)
		}
		l.Containers[i] = id
		if err := l.save(); err != nil {
			return err
		}
	}
	return nil
}

func (l *Launch) options(i int) []string {
	m := l.Spec.Members[i]
	var args []string
	if m.IPC != "" {
		args = append(args, "--ipc", m.IPC)
	}
	for _, device := range m.Devices {
		args = append(args, "--device", device)
	}
	for _, group := range m.Groups {
		args = append(args, "--group-add", group)
	}
	for _, mount := range m.Volumes {
		args = append(args, "--volume", mount)
	}
	for _, limit := range m.Ulimits {
		args = append(args, "--ulimit", limit)
	}
	dir, _ := l.dir()
	for j := range l.Env[i] {
		args = append(args, "--env-file", filepath.Join(dir, envName(i, j)))
	}
	return args
}

func envName(i, j int) string      { return fmt.Sprintf("env-%d-%d", i, j) }
func (r record) name(i int) string { return fmt.Sprintf("auriga-podman-%d-%s-%d", r.Port, r.ID, i) }
func (r record) network() string   { return fmt.Sprintf("auriga-podman-%d-%s", r.Port, r.ID) }
func (r record) publish() string {
	return fmt.Sprintf("%s:%d:%d/tcp", r.bindHost(), r.Port, r.Spec.ContainerPort)
}

func (r record) bindHost() string {
	if r.Spec.Address == "" {
		return ProbeHost // Existing launch records used loopback publication.
	}
	return r.Spec.Address
}

func (r record) endpoint() inference.Endpoint {
	host := r.bindHost()
	if host == BindHost {
		host = ProbeHost
	}
	return inference.Endpoint{Backend: Backend, Model: r.Spec.Model, HealthPath: r.Spec.HealthPath,
		URL: "http://" + net.JoinHostPort(host, strconv.Itoa(r.Port))}
}

func stateRoot() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "auriga", "podman"), err
}

func (r record) dir() (string, error) {
	if !launchID.MatchString(r.ID) {
		return "", errors.New("invalid Podman launch ID")
	}
	root, err := stateRoot()
	return filepath.Join(root, r.ID), err
}

func (r record) save() error {
	dir, err := r.dir()
	if err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, "launch.json"), data)
}

func readRecord(id string) (record, error) {
	r := record{ID: id}
	dir, err := r.dir()
	if err != nil {
		return r, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "launch.json"))
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil || r.ID != id || len(r.Images) == 0 ||
		len(r.Images) != len(r.Spec.Members) || len(r.Env) != len(r.Images) || len(r.Containers) != len(r.Images) {
		return record{}, errors.New("invalid Podman launch record")
	}
	return r, nil
}

func atomicWrite(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".auriga-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func output(ctx context.Context, binary string, args ...string) (string, error) {
	operation := args[0]
	if binary == "podman" {
		// Even an empty CONTAINER_HOST selects the remote client in Podman.
		args = append([]string{"--remote=false"}, args...)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		// stderr and argv can contain workload credentials.
		return "", fmt.Errorf("%s %s: %w", binary, operation, err)
	}
	return strings.TrimSpace(string(raw)), nil
}

func exists(ctx context.Context, kind, name string) (bool, error) {
	_, err := output(ctx, "podman", kind, "exists", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

func inspect(ctx context.Context, name string) (Container, error) {
	data, err := output(ctx, "podman", "container", "inspect", name)
	if err != nil {
		return Container{}, err
	}
	var list []Container
	if json.Unmarshal([]byte(data), &list) != nil || len(list) != 1 || !imageID.MatchString(list[0].ID) {
		return Container{}, errors.New("unexpected Podman container metadata")
	}
	list[0].Name = strings.TrimPrefix(list[0].Name, "/")
	return list[0], nil
}

func (r record) verify(ctx context.Context, exact bool) ([]Container, error) {
	containers := make([]Container, 0, len(r.Images))
	for i, member := range r.Spec.Members {
		c, err := inspect(ctx, r.name(i))
		if err != nil {
			return nil, err
		}
		if !r.matches(c, i) || !c.State.Running || (exact && normalizeImageID(c.Image) != normalizeImageID(r.Images[i])) {
			return nil, fmt.Errorf("service %q is not running with its verified launch identity", member.Name)
		}
		if member.IPC != "" && c.HostConfig.IpcMode != member.IPC {
			return nil, fmt.Errorf("service %q has unexpected IPC mode", member.Name)
		}
		if member.Name == r.Spec.Endpoint {
			mapping := c.NetworkSettings.Ports[fmt.Sprintf("%d/tcp", r.Spec.ContainerPort)]
			if len(mapping) != 1 || mapping[0].HostIP != r.bindHost() || mapping[0].HostPort != strconv.Itoa(r.Port) {
				return nil, errors.New("unexpected API port mapping")
			}
		}
		for port, published := range c.NetworkSettings.Ports {
			if len(published) != 0 && (member.Name != r.Spec.Endpoint || port != fmt.Sprintf("%d/tcp", r.Spec.ContainerPort)) {
				return nil, fmt.Errorf("service %q has an extra published port", member.Name)
			}
		}
		if len(r.Images) > 1 {
			if _, ok := c.NetworkSettings.Networks[r.network()]; !ok || len(c.NetworkSettings.Networks) != 1 {
				return nil, fmt.Errorf("service %q is not attached to its private network", member.Name)
			}
		}
		containers = append(containers, c)
	}
	return containers, nil
}

func (r record) matches(c Container, i int) bool {
	return c.Name == r.name(i) && c.Config.Labels[launchLabel] == r.ID &&
		c.Config.Labels[memberLabel] == r.Spec.Members[i].Name &&
		(r.Persistent || r.Containers[i] == "" || c.ID == r.Containers[i])
}

func (r record) stop(ctx context.Context, partial bool) error {
	if r.Persistent {
		if err := r.stopUnits(ctx, partial); err != nil {
			return err
		}
	} else {
		var verified []Container
		for i := range r.Images {
			found, err := exists(ctx, "container", r.name(i))
			if err != nil {
				return err
			}
			if !found {
				if !partial {
					return errors.New("a Podman launch member disappeared")
				}
				continue
			}
			c, err := inspect(ctx, r.name(i))
			if err != nil || !r.matches(c, i) {
				return fmt.Errorf("cannot verify Podman service %q for removal", r.Spec.Members[i].Name)
			}
			verified = append(verified, c)
		}
		slices.Reverse(verified)
		for _, c := range verified {
			if _, err := output(ctx, "podman", "rm", "--force", "--time", "10", c.ID); err != nil {
				return err
			}
		}
	}
	if len(r.Images) > 1 {
		if found, err := exists(ctx, "network", r.network()); err != nil {
			return err
		} else if found {
			label, err := output(ctx, "podman", "network", "inspect", "--format", `{{index .Labels "`+launchLabel+`"}}`, r.network())
			if err != nil || label != r.ID {
				return errors.New("cannot verify ownership of Podman network")
			}
			if _, err := output(ctx, "podman", "network", "rm", r.network()); err != nil {
				return err
			}
		}
	}
	dir, err := r.dir()
	if err != nil {
		return err
	}
	// This is an adapter-owned launch directory with a generated ID.
	return os.RemoveAll(dir)
}
