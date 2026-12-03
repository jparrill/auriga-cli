// Package podman manages rootless container workloads for inference slots.
package podman

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const Backend = "podman"
const BindHost = "0.0.0.0"
const ProbeHost = "127.0.0.1"

type Settings struct {
	ModelID       string    `yaml:"model_id"`
	ContainerPort int       `yaml:"container_port"`
	PullPolicy    string    `yaml:"pull_policy"`
	HealthPath    string    `yaml:"health_path"`
	Address       string    `yaml:"address"`
	Inline        yaml.Node `yaml:"inline"`
	Compose       *struct {
		File    string `yaml:"file"`
		Service string `yaml:"service"`
	} `yaml:"compose"`
}

type Spec struct {
	Model, HealthPath, Address, Policy, Mode, Endpoint string
	ContainerPort                                      int
	Members                                            []Member // Dependencies first, endpoint last.
}

type Member struct {
	Name, Image, IPC                   string
	Devices, Groups, Volumes, EnvFiles []string
	Environment, Entrypoint, Command   []string
	Ulimits                            []string
}

type service struct {
	Image       string    `yaml:"image"`
	IPC         string    `yaml:"ipc"`
	Devices     []string  `yaml:"devices"`
	GroupAdd    []string  `yaml:"group_add"`
	Volumes     []string  `yaml:"volumes"`
	EnvFile     yaml.Node `yaml:"env_file"`
	Environment yaml.Node `yaml:"environment"`
	Entrypoint  []string  `yaml:"entrypoint"`
	Command     []string  `yaml:"command"`
	Ulimits     map[string]struct {
		Soft *int64 `yaml:"soft"`
		Hard *int64 `yaml:"hard"`
	} `yaml:"ulimits"`
	DependsOn yaml.Node `yaml:"depends_on"`
	Ports     yaml.Node `yaml:"ports"`
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var shellVariable = regexp.MustCompile(`\$\{[^}]*\}`)

// Load reads the raw YAML; Viper folds map keys, including container environment keys.
func Load(path, name string) (Settings, error) {
	var s Settings
	data, err := os.ReadFile(path)
	if err != nil {
		return s, fmt.Errorf("read Auriga YAML for Podman profile: %w", err)
	}
	var document struct {
		Profiles map[string]struct{ Podman yaml.Node } `yaml:"profiles"`
	}
	if err := yaml.Unmarshal(data, &document); err != nil {
		return s, errors.New("invalid Auriga YAML for Podman profile")
	}
	for key, profile := range document.Profiles {
		if !strings.EqualFold(name, key) {
			continue
		}
		if s.Inline.Kind != 0 || s.Compose != nil {
			return Settings{}, errors.New("ambiguous Podman profile name")
		}
		if err := decode(profile.Podman, &s); err != nil {
			return s, fmt.Errorf("podman: %w", err)
		}
	}
	if (s.Inline.Kind != 0) == (s.Compose != nil) {
		return s, errors.New("configure exactly one of podman.inline and podman.compose")
	}
	if s.ModelID == "" || s.ContainerPort < 1 || s.ContainerPort > 65535 {
		return s, errors.New("podman requires model_id and a valid container_port")
	}
	if s.HealthPath != "" && (!strings.HasPrefix(s.HealthPath, "/") || strings.ContainsAny(s.HealthPath, "?# \t\r\n")) {
		return s, errors.New("health_path must be an absolute HTTP path")
	}
	if s.PullPolicy == "" {
		s.PullPolicy = "missing"
	}
	if s.Address == "" {
		s.Address = BindHost
	} else if ip := net.ParseIP(s.Address); ip == nil || ip.To4() == nil || strings.Contains(s.Address, ":") {
		return s, errors.New("podman.address must be an IPv4 address")
	}
	switch s.PullPolicy {
	case "never", "missing", "always":
	default:
		return s, errors.New("pull_policy must be never, missing or always")
	}
	return s, nil
}

func (s Settings) Resolve(configPath string, hostPort int) (Spec, error) {
	spec := Spec{Model: s.ModelID, HealthPath: s.HealthPath, Policy: s.PullPolicy,
		ContainerPort: s.ContainerPort, Address: s.Address, Mode: "inline", Endpoint: "api"}
	if spec.Address == "" {
		spec.Address = BindHost
	}
	base := filepath.Dir(configPath)
	nodes := map[string]yaml.Node{"api": s.Inline}
	if s.Compose != nil {
		spec.Mode, spec.Endpoint = "compose", s.Compose.Service
		path, err := localPath(base, s.Compose.File)
		if err != nil {
			return spec, fmt.Errorf("compose.file: %w", err)
		}
		var project struct {
			Name     string               `yaml:"name"`
			Services map[string]yaml.Node `yaml:"services"`
			Podman   struct {
				InPod bool `yaml:"in_pod"`
			} `yaml:"x-podman"`
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return spec, err
		}
		if err := strict(data, &project); err != nil || project.Podman.InPod {
			if err == nil {
				err = errors.New("x-podman.in_pod must be false")
			}
			return spec, fmt.Errorf("compose %s: %w", path, err)
		}
		nodes, base = project.Services, filepath.Dir(path)
	} else if hasKey(s.Inline, "services") || hasKey(s.Inline, "service") {
		var graph struct {
			Service  string               `yaml:"service"`
			Services map[string]yaml.Node `yaml:"services"`
		}
		if err := decode(s.Inline, &graph); err != nil {
			return spec, fmt.Errorf("inline: %w", err)
		}
		spec.Endpoint, nodes = graph.Service, graph.Services
	}
	seen := map[string]bool{}
	stack := map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		if stack[name] {
			return fmt.Errorf("dependency cycle at service %q", name)
		}
		if seen[name] {
			return nil
		}
		if !identifier.MatchString(name) || nodes[name].Kind == 0 {
			return fmt.Errorf("missing or invalid service %q", name)
		}
		var input service
		if err := decode(nodes[name], &input); err != nil {
			return fmt.Errorf("service %q: %w", name, err)
		}
		deps, err := dependencies(input.DependsOn)
		if err != nil {
			return fmt.Errorf("service %q: %w", name, err)
		}
		stack[name] = true
		for _, dep := range deps {
			if err := visit(dep); err != nil {
				return err
			}
		}
		delete(stack, name)
		if err := publication(input.Ports, name == spec.Endpoint, spec.Address, hostPort, spec.ContainerPort); err != nil {
			return fmt.Errorf("service %q: %w", name, err)
		}
		member, err := input.resolve(base, name)
		if err != nil {
			return fmt.Errorf("service %q: %w", name, err)
		}
		spec.Members = append(spec.Members, member)
		seen[name] = true
		return nil
	}
	if err := visit(spec.Endpoint); err != nil {
		if s.Compose != nil {
			return spec, fmt.Errorf("compose %s: %w", s.Compose.File, err)
		}
		return spec, err
	}
	return spec, nil
}

func (s service) resolve(base, name string) (Member, error) {
	m := Member{Name: name, Image: s.Image, IPC: s.IPC, Groups: s.GroupAdd, Entrypoint: s.Entrypoint, Command: s.Command}
	registry, image, ok := strings.Cut(s.Image, "/")
	if !ok || (registry != "localhost" && !strings.ContainsAny(registry, ".:")) ||
		!strings.ContainsAny(filepath.Base(image), ":@") || strings.ContainsAny(s.Image, " \t\r\n$%") {
		return m, errors.New("image must be a fully qualified reference with an explicit tag or digest")
	}
	switch s.IPC {
	case "", "host", "private", "shareable", "none":
	default:
		return m, errors.New("unsupported ipc mode")
	}
	for _, mount := range s.Volumes {
		source, target, ok := strings.Cut(mount, ":")
		if !ok || !strings.HasPrefix(target, "/") {
			return m, errors.New("volumes must be host bind mounts with absolute container targets")
		}
		source, err := localPath(base, source)
		if err != nil {
			return m, fmt.Errorf("volume: %w", err)
		}
		m.Volumes = append(m.Volumes, source+":"+target)
	}
	for _, device := range s.Devices {
		if !strings.HasPrefix(device, "/dev/") {
			return m, errors.New("devices must name absolute paths under /dev")
		}
		m.Devices = append(m.Devices, device)
	}
	var names []string
	for name := range s.Ulimits {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		limit := s.Ulimits[name]
		if !identifier.MatchString(name) || limit.Soft == nil || limit.Hard == nil ||
			*limit.Soft < -1 || *limit.Hard < -1 || (*limit.Hard != -1 && (*limit.Soft == -1 || *limit.Soft > *limit.Hard)) {
			return m, errors.New("ulimits require valid soft and hard limits")
		}
		m.Ulimits = append(m.Ulimits, fmt.Sprintf("%s=%d:%d", name, *limit.Soft, *limit.Hard))
	}
	switch s.EnvFile.Kind {
	case 0:
	case yaml.ScalarNode:
		m.EnvFiles = []string{s.EnvFile.Value}
	default:
		if err := s.EnvFile.Decode(&m.EnvFiles); err != nil {
			return m, errors.New("env_file must be a path or a list of paths")
		}
	}
	for i, path := range m.EnvFiles {
		resolved, err := localPath(base, path)
		if err != nil {
			return m, fmt.Errorf("env_file: %w", err)
		}
		m.EnvFiles[i] = resolved
	}
	switch s.Environment.Kind {
	case 0:
	case yaml.MappingNode:
		var values map[string]*string
		if err := s.Environment.Decode(&values); err != nil {
			return m, errors.New("environment requires explicit scalar values")
		}
		var keys []string
		for key := range values {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			if values[key] == nil {
				return m, errors.New("environment requires explicit values")
			}
			m.Environment = append(m.Environment, key+"="+*values[key])
		}
	default:
		if err := s.Environment.Decode(&m.Environment); err != nil {
			return m, errors.New("environment must be an object or KEY=value list")
		}
	}
	for _, assignment := range m.Environment {
		if !validAssignment(assignment) {
			return m, errors.New("environment requires single-line KEY=value entries")
		}
	}
	for _, list := range [][]string{m.Entrypoint, m.Command, m.Devices, m.Volumes, m.Groups, m.EnvFiles} {
		for _, value := range list {
			if strings.ContainsAny(value, "\x00\r\n") || shellVariable.MatchString(value) {
				return m, errors.New("runtime argument contains an unsupported control character or interpolation")
			}
		}
	}
	return m, nil
}

func validAssignment(value string) bool {
	key, _, ok := strings.Cut(value, "=")
	return ok && envKey.MatchString(key) && !strings.ContainsAny(value, "\x00\r\n") && !shellVariable.MatchString(value)
}

func localPath(base, raw string) (string, error) {
	if raw == "" {
		return "", errors.New("empty path")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if after, ok := strings.CutPrefix(raw, "~/"); ok {
		raw = filepath.Join(home, after)
	}
	raw = strings.ReplaceAll(raw, "${HOME}", home)
	if strings.ContainsAny(raw, "$\x00\r\n:") {
		return "", errors.New("unsupported path or interpolation")
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(base, raw)
	}
	return filepath.Abs(raw)
}

func dependencies(node yaml.Node) ([]string, error) {
	var deps []string
	switch node.Kind {
	case 0:
	case yaml.SequenceNode:
		if err := node.Decode(&deps); err != nil {
			return nil, errors.New("invalid depends_on list")
		}
	case yaml.MappingNode:
		var input map[string]struct {
			Condition string `yaml:"condition"`
		}
		if err := decode(node, &input); err != nil {
			return nil, fmt.Errorf("depends_on: %w", err)
		}
		for name, dep := range input {
			if dep.Condition != "service_started" {
				return nil, fmt.Errorf("dependency %q: only service_started is supported", name)
			}
			deps = append(deps, name)
		}
		slices.Sort(deps)
	default:
		return nil, errors.New("invalid depends_on")
	}
	return deps, nil
}

func publication(node yaml.Node, endpoint bool, address string, host, target int) error {
	if node.Kind == 0 {
		return nil
	}
	if node.Kind == yaml.SequenceNode && len(node.Content) == 0 {
		return nil
	}
	expected := fmt.Sprintf("%s:%d:%d", address, host, target)
	if endpoint && node.Kind == yaml.SequenceNode && len(node.Content) == 1 {
		entry := *node.Content[0]
		if entry.Kind == yaml.ScalarNode {
			value := strings.TrimSuffix(entry.Value, "/tcp")
			if value == expected || (address == BindHost && value == fmt.Sprintf("%d:%d", host, target)) {
				return nil
			}
		}
		var long struct {
			HostIP    string `yaml:"host_ip"`
			Published string `yaml:"published"`
			Target    int    `yaml:"target"`
			Protocol  string `yaml:"protocol"`
		}
		if entry.Kind == yaml.MappingNode && decode(entry, &long) == nil &&
			(long.HostIP == address || (long.HostIP == "" && address == BindHost)) &&
			long.Published == strconv.Itoa(host) && long.Target == target &&
			(long.Protocol == "" || long.Protocol == "tcp") {
			return nil
		}
	}
	return fmt.Errorf("ports must be omitted or match the sole endpoint publication %s/tcp", expected)
}

func hasKey(node yaml.Node, key string) bool {
	if node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			if node.Content[i].Value == key {
				return true
			}
		}
	}
	return false
}

func decode(node yaml.Node, dst any) error {
	if node.Kind != yaml.MappingNode && node.Kind != yaml.AliasNode {
		return errors.New("expected a YAML mapping")
	}
	// Compose service aliases may refer to anchors defined outside this node.
	node = expandAliases(&node, map[*yaml.Node]bool{})
	data, err := yaml.Marshal(node)
	if err != nil {
		return errors.New("invalid YAML mapping")
	}
	return strict(data, dst)
}

func expandAliases(node *yaml.Node, stack map[*yaml.Node]bool) yaml.Node {
	if stack[node] {
		return yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	stack[node] = true
	defer delete(stack, node)
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		return expandAliases(node.Alias, stack)
	}
	copy := *node
	copy.Anchor, copy.Content = "", nil
	for _, child := range node.Content {
		expanded := expandAliases(child, stack)
		copy.Content = append(copy.Content, &expanded)
	}
	return copy
}

func strict(data []byte, dst any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(dst); err != nil {
		// yaml type errors can embed environment values. Only report unknown keys.
		var typeErr *yaml.TypeError
		if errors.As(err, &typeErr) {
			for _, line := range typeErr.Errors {
				if _, field, ok := strings.Cut(line, "field "); ok && strings.Contains(field, " not found") {
					return fmt.Errorf("unsupported field %s", strings.SplitN(field, " not found", 2)[0])
				}
			}
		}
		return errors.New("invalid or duplicate YAML fields")
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("expected one YAML document")
	}
	return nil
}
