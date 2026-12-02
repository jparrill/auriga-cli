package profile

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/spf13/viper"
	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

type ProfileConfig struct {
	Backend  string   `yaml:"backend,omitempty"`
	Repo     string   `yaml:"repo,omitempty"`
	Model    string   `yaml:"model,omitempty"`
	ModelDir string   `yaml:"model_dir,omitempty"`
	MMProj   string   `yaml:"mmproj,omitempty"`
	DFlash   string   `yaml:"dflash,omitempty"`
	Type     string   `yaml:"type,omitempty"`
	Port     int      `yaml:"port,omitempty"`
	Flags    []string `yaml:"flags,omitempty"`
}

func addProfileToConfig(name string, pc ProfileConfig) error {
	unlock, err := lockConfig()
	if err != nil {
		return err
	}
	defer unlock()
	doc, err := ReadConfigDoc()
	if err != nil {
		return err
	}

	root := doc.Content[0] // mapping node

	profilesNode := FindMappingKey(root, "profiles")
	if profilesNode == nil {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "profiles"},
			&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"},
		)
		profilesNode = root.Content[len(root.Content)-1]
	}
	if profilesNode.Kind != yaml.MappingNode {
		return fmt.Errorf("profiles must be a YAML mapping")
	}
	if FindMappingKey(profilesNode, name) != nil {
		return fmt.Errorf("profile %q already exists", name)
	}

	profileValueNode := buildProfileNode(pc)
	profilesNode.Content = append(profilesNode.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: name},
		profileValueNode,
	)

	return WriteConfigDoc(doc)
}

func removeProfileFromConfig(name string) error {
	unlock, err := lockConfig()
	if err != nil {
		return err
	}
	defer unlock()
	doc, err := ReadConfigDoc()
	if err != nil {
		return err
	}

	root := doc.Content[0]
	profilesNode := FindMappingKey(root, "profiles")
	if profilesNode == nil {
		return nil
	}
	if profilesNode.Kind != yaml.MappingNode {
		return fmt.Errorf("profiles must be a YAML mapping")
	}

	var filtered []*yaml.Node
	for i := 0; i+1 < len(profilesNode.Content); i += 2 {
		if profilesNode.Content[i].Value != name {
			filtered = append(filtered, profilesNode.Content[i], profilesNode.Content[i+1])
		}
	}
	profilesNode.Content = filtered

	return WriteConfigDoc(doc)
}

func buildProfileBlock(name string, pc ProfileConfig) []string {
	var lines []string
	lines = append(lines, fmt.Sprintf("  %s:", name))
	if pc.Backend != "" {
		lines = append(lines, fmt.Sprintf("    backend: %s", pc.Backend))
	}
	if pc.Repo != "" {
		lines = append(lines, fmt.Sprintf("    repo: %s", pc.Repo))
	}
	if pc.Model != "" {
		lines = append(lines, fmt.Sprintf("    model: %s", pc.Model))
	}
	if pc.ModelDir != "" {
		lines = append(lines, fmt.Sprintf("    model_dir: %s", pc.ModelDir))
	}
	if pc.MMProj != "" {
		lines = append(lines, fmt.Sprintf("    mmproj: %s", pc.MMProj))
	}
	if pc.DFlash != "" {
		lines = append(lines, fmt.Sprintf("    dflash: %s", pc.DFlash))
	}
	if pc.Type != "" {
		lines = append(lines, fmt.Sprintf("    type: %s", pc.Type))
	}
	if pc.Port > 0 {
		lines = append(lines, fmt.Sprintf("    port: %d", pc.Port))
	}
	if len(pc.Flags) > 0 {
		var flagNodes string
		for i, f := range pc.Flags {
			if i > 0 {
				flagNodes += ", "
			}
			flagNodes += f
		}
		lines = append(lines, fmt.Sprintf("    flags: [%s]", flagNodes))
	}
	return lines
}

func buildProfileNode(pc ProfileConfig) *yaml.Node {
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}

	if pc.Backend != "" {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "backend"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: pc.Backend},
		)
	}

	if pc.Repo != "" {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "repo"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: pc.Repo},
		)
	}

	if pc.Model != "" {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "model"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: pc.Model},
		)
	}

	if pc.ModelDir != "" {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "model_dir"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: pc.ModelDir},
		)
	}

	if pc.MMProj != "" {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "mmproj"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: pc.MMProj},
		)
	}

	if pc.DFlash != "" {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "dflash"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: pc.DFlash},
		)
	}

	if pc.Type != "" {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "type"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: pc.Type},
		)
	}

	if pc.Port > 0 {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "port"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: fmt.Sprintf("%d", pc.Port)},
		)
	}

	if len(pc.Flags) > 0 {
		flagSeq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, f := range pc.Flags {
			flagSeq.Content = append(flagSeq.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Value: f},
			)
		}
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "flags"},
			flagSeq,
		)
	}

	return node
}

func FindMappingKey(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func ReadConfigDoc() (*yaml.Node, error) {
	cfgPath := ConfigPath()
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("cannot read config: %w", err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("cannot parse config: %w", err)
	}

	if len(doc.Content) == 0 {
		doc.Content = append(doc.Content, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("configuration must be a YAML mapping")
	}

	return &doc, nil
}

func WriteConfigDoc(doc *yaml.Node) error {
	data, err := yaml.Marshal(doc)
	if err != nil {
		return fmt.Errorf("cannot marshal config: %w", err)
	}
	path, err := filepath.EvalSymlinks(ConfigPath())
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".auriga-config-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	defer func() { _ = temp.Close() }()
	if err := temp.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func lockConfig() (func(), error) {
	path, err := filepath.EvalSymlinks(ConfigPath())
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("configuration is being edited: %w", err)
	}
	return func() { _ = lock.Close() }, nil
}

func ConfigPath() string {
	p := viper.ConfigFileUsed()
	if p == "" {
		p = config.ExpandHome("~/.config/auriga/config.yaml")
	}
	return p
}
