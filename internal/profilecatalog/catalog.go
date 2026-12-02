// Package profilecatalog resolves configured profiles without inspecting live instances.
package profilecatalog

import (
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/vllm"
	"github.com/spf13/viper"
)

type Profile struct {
	Name, Backend, Type, Repo string
	Port                      int
	Flags                     []string
	Metadata
	Diagnostics []error
}

type Metadata struct {
	Model, Binary, Spec string
	Vision              *bool
	RequiresAuth        bool
	BindHost            string
}

type profileSettings struct {
	Model, ModelDir, Bin, MMProj, DFlash, MTP string
	RuntimeConfig, Host                       string
	Flags                                     []string
}

type describer interface {
	describe(profileSettings) (Metadata, error)
}

func List(settings *viper.Viper) []Profile {
	providers := map[string]describer{
		"llama-server": llamaDescriber{defaultBin: settings.GetString("llama_server.bin")},
		"vllm":         vllmDescriber{defaultBin: settings.GetString("vllm.bin")},
		"strata":       strataDescriber{},
	}
	names := make([]string, 0)
	for name := range settings.GetStringMap("profiles") {
		names = append(names, name)
	}
	slices.Sort(names)
	profiles := make([]Profile, 0, len(names))
	for _, name := range names {
		key := "profiles." + name + "."
		input := profileSettings{
			Model: settings.GetString(key + "model"), ModelDir: settings.GetString(key + "model_dir"),
			Bin: settings.GetString(key + "bin"), MMProj: settings.GetString(key + "mmproj"),
			DFlash: settings.GetString(key + "dflash"), MTP: settings.GetString(key + "mtp_drafter"),
			RuntimeConfig: settings.GetString(key + "runtime_config"),
			Host:          settings.GetString(key + "host"),
			Flags:         settings.GetStringSlice(key + "flags"),
		}
		p := Profile{
			Name: name, Backend: settings.GetString(key + "backend"), Type: settings.GetString(key + "type"),
			Repo: settings.GetString(key + "repo"), Flags: input.Flags,
		}
		if p.Backend == "" {
			p.Backend = "llama-server"
		}
		if p.Type == "" && input.Model != "" {
			p.Type = llamaserver.ModelTypeFromName(input.Model)
		}
		switch {
		case settings.IsSet(key + "port"):
			port, err := strconv.Atoi(settings.GetString(key + "port"))
			if err != nil || port < 1 || port > 65535 {
				p.Diagnostics = append(p.Diagnostics, fmt.Errorf("profile %q: port must be an integer from 1 to 65535", name))
			} else {
				p.Port = port
			}
		case p.Type == "moe":
			p.Port = config.ConfiguredSlotPort(settings, 2)
		default:
			p.Port = config.ConfiguredSlotPort(settings, 1)
		}
		if adapter := providers[p.Backend]; adapter != nil {
			var err error
			p.Metadata, err = adapter.describe(input)
			if err != nil {
				p.Diagnostics = append(p.Diagnostics, fmt.Errorf("profile %q: %w", name, err))
			}
		} else {
			p.Diagnostics = append(p.Diagnostics, fmt.Errorf("profile %q: unknown backend %q", name, p.Backend))
		}
		if p.Model == "" {
			p.Model = input.Model
			if p.Model == "" && input.ModelDir != "" {
				p.Model = filepath.Base(input.ModelDir)
			}
		}
		profiles = append(profiles, p)
	}
	return profiles
}

type llamaDescriber struct{ defaultBin string }

func (d llamaDescriber) describe(p profileSettings) (Metadata, error) {
	vision := p.MMProj != ""
	metadata := Metadata{Binary: llamaserver.ResolveBinary(p.Bin, d.defaultBin), Vision: &vision}
	for i, arg := range p.Flags {
		if arg == "--spec-type" && i+1 < len(p.Flags) {
			metadata.Spec = llamaserver.SpecLabel(p.Flags[i+1])
		} else if value, ok := strings.CutPrefix(arg, "--spec-type="); ok {
			metadata.Spec = llamaserver.SpecLabel(value)
		}
	}
	if metadata.Spec == "" {
		switch {
		case p.MTP != "" || slices.Contains(p.Flags, "draft-mtp"):
			metadata.Spec = "mtp"
		case p.DFlash != "":
			metadata.Spec = "dflash"
		}
	}
	return metadata, nil
}

type vllmDescriber struct{ defaultBin string }

func (d vllmDescriber) describe(p profileSettings) (Metadata, error) {
	return Metadata{Binary: vllm.ResolveBinary(p.Bin, d.defaultBin)}, nil
}

type strataDescriber struct{}

func (strataDescriber) describe(p profileSettings) (Metadata, error) {
	runtime, err := strata.DescribeRuntime(config.ExpandHome(p.RuntimeConfig), config.ExpandHome(p.ModelDir))
	host := p.Host
	if host == "" {
		host = runtime.Host
	}
	metadata := Metadata{RequiresAuth: true}
	if net.ParseIP(host) != nil {
		metadata.BindHost = host
	}
	if err != nil {
		return metadata, fmt.Errorf("unable to read Strata runtime metadata: %w", err)
	}
	metadata.Model, metadata.Binary, metadata.Spec = runtime.Model, runtime.Binary, runtime.Spec
	metadata.Vision = &runtime.Vision
	if host != "" && metadata.BindHost == "" {
		return metadata, fmt.Errorf("invalid Strata bind address: expected an IP")
	}
	return metadata, nil
}
