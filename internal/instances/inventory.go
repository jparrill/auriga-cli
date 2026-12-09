// Package instances reconciles observations from inference providers.
package instances

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/spf13/viper"
)

const probeTimeout = 2 * time.Second

type Instance struct {
	Backend, Profile, Type string
	Model, Binary          string
	Image                  string
	ImageRef, Publication  string
	ContainerName          string
	Port, PID, Context     int
	KV, Spec               string
	Vision                 *bool
	Adapters               Adapters
	Health, Management     string
	Endpoint               inference.Endpoint
	Owner                  *Owner
}

type Adapters struct {
	Projector    string
	DraftFile    string
	DraftRepo    string
	DraftTokens  int
	BuiltInDraft bool
	LoadedLoRAs  []inference.LoRAAdapter // nil when the runtime did not report a list
	LaunchLoRAs  []string
}

// Owner is evidence of a particular local launch, not merely a matching model.
type Owner struct {
	Unit, Container, Launch string
	PID                     int
	StartTime               string
}

type Inventory struct {
	Instances []Instance
	SlotPorts [2]int
}

type snapshot struct {
	profiles  []profilecatalog.Profile
	slotPorts [2]int
	ports     []int
	adapters  bool
}

type observer interface {
	observe(context.Context, snapshot) []Instance
}

func Observe(ctx context.Context) Inventory {
	return observe(ctx, false)
}

// ObserveWithAdapters includes adapter probes used by the interactive report.
func ObserveWithAdapters(ctx context.Context) Inventory {
	return observe(ctx, true)
}

func observe(ctx context.Context, adapters bool) Inventory {
	settings := viper.GetViper()
	s := snapshot{
		profiles: profilecatalog.List(settings),
		adapters: adapters,
		slotPorts: [2]int{
			config.ConfiguredSlotPort(settings, 1),
			config.ConfiguredSlotPort(settings, 2),
		},
	}
	s.ports = append(s.ports, s.slotPorts[:]...)
	for _, profile := range s.profiles {
		if profile.Port > 0 && !slices.Contains(s.ports, profile.Port) {
			s.ports = append(s.ports, profile.Port)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	providers := []observer{llamaObserver{}, vllmObserver{}, strataObserver{}, podmanObserver{}}
	results := make([]chan []Instance, len(providers))
	for i, provider := range providers {
		results[i] = make(chan []Instance, 1)
		go func(result chan<- []Instance, provider observer) { result <- provider.observe(ctx, s) }(results[i], provider)
	}
	inventory := Inventory{SlotPorts: s.slotPorts}
	for _, result := range results {
		inventory.Instances = append(inventory.Instances, <-result...)
	}
	var managedContainers []Instance
	for _, instance := range inventory.Instances {
		if instance.Backend == "podman" && instance.Owner != nil {
			managedContainers = append(managedContainers, instance)
		}
	}
	inventory.Instances = slices.DeleteFunc(inventory.Instances, func(candidate Instance) bool {
		if candidate.Backend != "vllm" && candidate.Backend != "llama-server" {
			return false
		}
		return slices.ContainsFunc(managedContainers, func(container Instance) bool {
			return (container.PID > 0 && container.PID == candidate.PID) || inContainer(candidate.PID, container.Owner.Container)
		})
	})
	slices.SortStableFunc(inventory.Instances, func(a, b Instance) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.Backend, b.Backend)
	})
	return inventory
}

func (i Inventory) Slot(port int) int {
	for slot, slotPort := range i.SlotPorts {
		if port > 0 && slotPort == port {
			return slot + 1
		}
	}
	return 0
}

func (i Inventory) ForSlot(slot int) (Instance, error) {
	if slot < 1 || slot > len(i.SlotPorts) {
		return Instance{}, fmt.Errorf("--slot must be 1 or 2, got %d", slot)
	}
	if i.SlotPorts[0] == i.SlotPorts[1] {
		return Instance{}, fmt.Errorf("inference slots must have distinct ports")
	}
	return i.ForPort(i.SlotPorts[slot-1])
}

func (i Inventory) ForPort(port int) (Instance, error) {
	return i.find(func(p Instance) bool { return p.Port == port }, fmt.Sprintf("port %d", port))
}

func (i Inventory) OnPort(port int) []Instance {
	var matches []Instance
	for _, instance := range i.Instances {
		if instance.Port == port {
			matches = append(matches, instance)
		}
	}
	return matches
}

func (i Inventory) ForProfile(name string) (Instance, error) {
	return i.find(func(p Instance) bool { return p.Profile == name }, fmt.Sprintf("profile %q", name))
}

func (i Inventory) find(matches func(Instance) bool, target string) (Instance, error) {
	var found []Instance
	for _, instance := range i.Instances {
		if matches(instance) {
			found = append(found, instance)
		}
	}
	switch len(found) {
	case 0:
		return Instance{}, fmt.Errorf("no identified inference instance for %s", target)
	case 1:
		return found[0], nil
	default:
		return Instance{}, fmt.Errorf("ambiguous inference instances for %s", target)
	}
}

func (p Instance) ReadyEndpoint() (inference.Endpoint, error) {
	if p.Health != "healthy" || p.Endpoint.Model == "" {
		return inference.Endpoint{}, fmt.Errorf("%s on port %d has no verified ready model (%s)", p.Backend, p.Port, p.Health)
	}
	return p.Endpoint, nil
}

// Flag accepts both forms and returns the last occurrence across aliases.
func Flag(args []string, names ...string) string {
	for i := len(args) - 1; i >= 0; i-- {
		for _, name := range names {
			if args[i] == name && i+1 < len(args) {
				return args[i+1]
			}
			if value, ok := strings.CutPrefix(args[i], name+"="); ok {
				return value
			}
		}
	}
	return ""
}

func positiveInt(text string) int {
	value, _ := strconv.Atoi(text)
	if value < 0 {
		return 0
	}
	return value
}

func (s snapshot) profileForLaunch(p Instance, name string, modelPath string, served string) (string, string) {
	var matches []profilecatalog.Profile
	for _, profile := range s.profiles {
		if profile.Backend != p.Backend || (name != "" && name != profile.Name) {
			continue
		}
		if modelPath != "" && profile.AssetPath != "" && filepath.Clean(modelPath) == filepath.Clean(profile.AssetPath) {
			if served == "" || profile.MatchesServed(served) {
				matches = append(matches, profile)
			}
		} else if name == "" && modelPath == "" && served != "" && profile.MatchesServed(served) {
			matches = append(matches, profile)
		}
	}
	if len(matches) == 1 {
		return matches[0].Name, matches[0].Type
	}
	if p.Backend == "llama-server" && p.Model != "" {
		return "", llamaserver.ModelTypeFromName(p.Model)
	}
	return "", ""
}
