// Package strata manages the Edge0 Strata HTTP wrapper and its native engine.
package strata

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/spf13/viper"
)

type Runtime struct {
	Name, Python, Server, ModelDir, Host, KeyFile string
	Port, Context                                 int
	Config                                        map[string]any
}

func IsProfile(name string) bool {
	return viper.GetString("profiles."+name+".backend") == "strata"
}

// Resolve reads an operator-qualified runtime config, never the published pack
// template: the latter contains platform placeholders and unqualified defaults.
func Resolve(name string, context int) (Runtime, error) {
	return ResolveOnPort(name, context, 0)
}

func ProfilePort(name string) int {
	for _, slot := range []int{1, 2} {
		port := config.SlotPort(slot)
		if ActiveProfile(port) == name && Active(port) {
			return port
		}
	}
	if port := viper.GetInt("profiles." + name + ".port"); port > 0 {
		return port
	}
	if viper.GetString("profiles."+name+".type") == "moe" {
		return config.SlotPort(2)
	}
	return config.SlotPort(1)
}

// ResolveOnPort applies the selected slot without editing the qualified JSON.
func ResolveOnPort(name string, context, port int) (Runtime, error) {
	p := "profiles." + name + "."
	if filepath.Base(name) != name || strings.ContainsAny(name, "\r\n") {
		return Runtime{}, fmt.Errorf("invalid Strata profile name")
	}
	r := Runtime{Name: name, Python: config.ExpandHome(viper.GetString("strata.python")),
		Server:   config.ExpandHome(viper.GetString("strata.server")),
		ModelDir: config.ExpandHome(viper.GetString(p + "model_dir")),
		KeyFile:  config.ExpandHome(viper.GetString(p + "api_key_file")),
		Port:     port}
	if r.Port == 0 {
		r.Port = ProfilePort(name)
	}
	if !IsProfile(name) || r.ModelDir == "" || r.Port < 1 || r.Port > 65535 {
		return r, fmt.Errorf("strata profile %q requires model_dir and a valid port (1..65535)", name)
	}
	for _, path := range []string{r.Python, r.Server, filepath.Join(r.ModelDir, "model.json")} {
		if err := requireFile(path, r.ModelDir); err != nil {
			return r, err
		}
	}
	if err := verifyInventory(r.ModelDir, config.ExpandHome(viper.GetString(p+"inventory_file"))); err != nil {
		return r, err
	}
	path := config.ExpandHome(viper.GetString(p + "runtime_config"))
	data, err := os.ReadFile(path)
	if err != nil {
		return r, fmt.Errorf("strata runtime_config: %w", err)
	}
	if err := json.Unmarshal(data, &r.Config); err != nil {
		return r, fmt.Errorf("strata runtime_config: %w", err)
	}
	if r.Config == nil {
		return r, fmt.Errorf("strata runtime_config must be an object")
	}
	cwd, _ := r.Config["cwd"].(string)
	a, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return r, fmt.Errorf("strata cwd: %w", err)
	}
	b, err := filepath.EvalSymlinks(r.ModelDir)
	if err != nil || a != b {
		return r, fmt.Errorf("strata runtime cwd must match model_dir")
	}
	r.Host, _ = r.Config["host"].(string)
	if host := viper.GetString(p + "host"); host != "" {
		r.Host = host
	}
	ip := net.ParseIP(r.Host)
	_, tailscale, _ := net.ParseCIDR("100.64.0.0/10")
	if ip == nil || (!ip.IsPrivate() && !ip.IsLoopback() && !tailscale.Contains(ip)) {
		return r, fmt.Errorf("strata requires an explicit private listen host")
	}
	r.Context = viper.GetInt(p + "ctx_size")
	if context > 0 {
		r.Context = context
	}
	if r.Context <= 0 {
		r.Context = 131072
	}
	args, ok := r.Config["args"].([]any)
	if !ok {
		return r, fmt.Errorf("strata runtime_config requires args")
	}
	for _, arg := range args {
		if _, ok := arg.(string); !ok {
			return r, fmt.Errorf("strata args must be strings")
		}
	}
	found := false
	for i, arg := range args {
		if arg == "--max-context" && i+1 < len(args) {
			args[i+1] = strconv.Itoa(r.Context)
			found = true
		}
	}
	if !found {
		args = append(args, "--max-context", strconv.Itoa(r.Context))
	}
	r.Config["args"] = args
	var pack struct {
		Context int    `json:"context"`
		Model   string `json:"model_name"`
	}
	packData, err := os.ReadFile(filepath.Join(r.ModelDir, "model.json"))
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(packData, &pack); err != nil {
		return r, fmt.Errorf("strata pack metadata: %w", err)
	}
	if pack.Context <= 0 || r.Context > pack.Context {
		return r, fmt.Errorf("strata context %d exceeds pack maximum %d", r.Context, pack.Context)
	}
	if pack.Model != r.Model() {
		return r, fmt.Errorf("strata runtime model_name must match pack metadata")
	}
	r.Config["host"], r.Config["port"] = r.Host, r.Port
	exe, _ := r.Config["exe"].(string)
	if err := requireFile(exe, r.ModelDir); err != nil {
		return r, err
	}
	for _, file := range []string{"dense.bin", "experts.bin", "index.txt", "model-skeleton.gguf", "tokenizer/tokenizer.json"} {
		if err := requireFile(file, r.ModelDir); err != nil {
			return r, err
		}
	}
	// Validate every explicit engine file path (including MTP and PLE), without
	// assuming GGUF memory estimates apply to streamed expert packs.
	for _, arg := range args {
		s, ok := arg.(string)
		if !ok {
			return r, fmt.Errorf("strata args must be strings")
		}
		if strings.HasSuffix(s, ".gguf") || strings.HasSuffix(s, ".bin") {
			if err := requireFile(s, r.ModelDir); err != nil {
				return r, err
			}
		}
	}
	if env, ok := r.Config["env"].(map[string]any); ok {
		for _, value := range env {
			if s, ok := value.(string); ok && (strings.HasSuffix(s, ".bin") || strings.HasSuffix(s, ".gguf")) {
				if err := requireFile(s, r.ModelDir); err != nil {
					return r, err
				}
			}
		}
	}
	for _, value := range []string{"--mtp"} {
		for i, arg := range args {
			if arg == value {
				if i+1 >= len(args) {
					return r, fmt.Errorf("strata %s requires a directory", value)
				}
				for _, file := range []string{"dense.bin", "dense.txt", "draft_vocab.bin", "experts.bin"} {
					if err := requireFile(filepath.Join(args[i+1].(string), file), r.ModelDir); err != nil {
						return r, err
					}
				}
			}
		}
	}
	if dirs, ok := r.Config["lib_dirs"].([]any); ok {
		available := 0
		for _, value := range dirs {
			dir, ok := value.(string)
			if !ok {
				return r, fmt.Errorf("strata lib_dirs must contain directory paths")
			}
			info, err := os.Stat(dir)
			if err == nil && info.IsDir() {
				available++
			}
		}
		// The wrapper accepts optional lib64 alongside lib on single-lib SDKs.
		if len(dirs) > 0 && available == 0 {
			return r, fmt.Errorf("strata library directory is unavailable")
		}
	}
	if vision, ok := r.Config["vision"].(map[string]any); ok {
		for _, key := range []string{"exe", "model", "mmproj"} {
			path, _ := vision[key].(string)
			if err := requireFile(path, r.ModelDir); err != nil {
				return r, err
			}
		}
	}
	key, err := os.ReadFile(r.KeyFile)
	if err != nil || strings.TrimSpace(string(key)) == "" {
		return r, fmt.Errorf("strata requires a readable, non-empty api_key_file")
	}
	if info, err := os.Stat(r.KeyFile); err != nil || info.Mode().Perm()&0077 != 0 {
		return r, fmt.Errorf("strata api_key_file must not be group/world accessible")
	}
	r.Config["api_key"] = strings.TrimSpace(string(key))
	if r.Model() == "" {
		return r, fmt.Errorf("strata runtime_config requires model_name")
	}
	return r, nil
}

// Inventory is recorded from a qualified, pinned full snapshot, not inferred
// from its skeleton GGUF. Sizes catch interrupted/truncated downloads offline.
type Inventory struct {
	Revision string           `json:"revision"`
	Files    map[string]int64 `json:"files"`
}

func verifyInventory(dir, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("strata inventory_file: %w", err)
	}
	var inventory Inventory
	if err := json.Unmarshal(data, &inventory); err != nil {
		return fmt.Errorf("strata inventory: %w", err)
	}
	sha, err := hex.DecodeString(inventory.Revision)
	if err != nil || len(sha) != 20 || len(inventory.Files) == 0 {
		return fmt.Errorf("strata inventory requires a pinned commit and non-empty files")
	}
	for file, size := range inventory.Files {
		if !filepath.IsLocal(file) || size <= 0 {
			return fmt.Errorf("invalid Strata inventory entry %q", file)
		}
		info, err := os.Stat(filepath.Join(dir, file))
		if err != nil || !info.Mode().IsRegular() || info.Size() != size {
			return fmt.Errorf("strata snapshot file %q is missing or has the wrong size", file)
		}
	}
	return nil
}

func requireFile(path, dir string) error {
	if path == "" {
		return fmt.Errorf("strata required file path is empty")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("strata required file %q: %w", path, err)
	}
	if info.IsDir() || info.Size() == 0 {
		return fmt.Errorf("strata required file %q is empty or a directory", path)
	}
	return nil
}

func (r Runtime) Model() string { s, _ := r.Config["model_name"].(string); return s }
func (r Runtime) Spec() string {
	args, _ := r.Config["args"].([]any)
	return runtimeSpec(args)
}

func runtimeSpec(args []any) string {
	for i, a := range args {
		if a == "--mtp" || (a == "--spec" && i+1 < len(args) && args[i+1] != "0") {
			return "mtp"
		}
	}
	return "-"
}
func (r Runtime) Vision() bool { return r.Config["vision"] != nil }

type RuntimeDescription struct {
	Model, Binary, Host, Spec string
	Vision                    bool
}

// DescribeRuntime reads display metadata without validating the pack or reading the key file.
func DescribeRuntime(path, modelDir string) (RuntimeDescription, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return RuntimeDescription{}, err
	}
	var runtime struct {
		Model  string `json:"model_name"`
		Binary string `json:"exe"`
		Host   string `json:"host"`
		Args   []any  `json:"args"`
		Vision *struct{}
	}
	if err := json.Unmarshal(data, &runtime); err != nil {
		return RuntimeDescription{}, err
	}
	if runtime.Binary != "" && !filepath.IsAbs(runtime.Binary) {
		runtime.Binary = filepath.Join(modelDir, runtime.Binary)
	}
	return RuntimeDescription{
		Model: runtime.Model, Binary: runtime.Binary, Host: runtime.Host,
		Spec: runtimeSpec(runtime.Args), Vision: runtime.Vision != nil,
	}, nil
}

// Protect pack files even when a GGUF directory contains symlinks into a pack.
func ContainsFile(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real, _ = filepath.Abs(path)
	}
	for name := range viper.GetStringMap("profiles") {
		if !IsProfile(name) {
			continue
		}
		dir := config.ExpandHome(viper.GetString("profiles." + name + ".model_dir"))
		if dir == "" {
			continue
		}
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			root, _ = filepath.Abs(dir)
		}
		rel, err := filepath.Rel(root, real)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return true
		}
	}
	return false
}
