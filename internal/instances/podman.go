package instances

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/jparrill/auriga-cli/internal/podman"
)

type podmanObserver struct{}

func (podmanObserver) observe(ctx context.Context, s snapshot) []Instance {
	var out []Instance
	for _, o := range podman.Observe(ctx) {
		p := Instance{Backend: podman.Backend, Profile: o.Profile, Model: o.Endpoint.Model,
			Binary: "podman", Image: o.Container.ImageDigest, Port: o.Port, PID: o.Container.State.Pid,
			Management: "container", Health: "unverified", Endpoint: o.Endpoint,
			ContainerName: o.Container.Name, ImageRef: o.ImageRef, Publication: o.Publication}
		if p.Image == "" {
			p.Image = o.Container.Image
		}
		for _, configured := range s.profiles {
			if configured.Name == o.Profile && configured.Backend == podman.Backend {
				p.Type = configured.Type
			}
		}
		if o.Owned {
			p.Owner = &Owner{Container: o.Container.ID, Launch: o.LaunchID, PID: p.PID, Unit: o.Unit}
			if o.Unit != "" {
				p.Management = "quadlet"
			}
			if o.Container.ID == "" {
				p.Health = "inactive"
				out = append(out, p)
				continue
			}
			probe, cancel := context.WithTimeout(ctx, probeTimeout)
			if err := p.Endpoint.Ready(probe); err == nil {
				p.Health = "healthy"
				if p.Endpoint.HealthPath != "" {
					readContainerHealth(probe, &p)
				}
			}
			cancel()
		}
		out = append(out, p)
	}
	return out
}

func readContainerHealth(ctx context.Context, p *Instance) {
	resp, err := p.Endpoint.Request(ctx, "GET", p.Endpoint.HealthPath, nil)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	var status struct {
		Context       int             `json:"context"`
		KV            json.RawMessage `json:"kv_cache"`
		Drafter       string          `json:"drafter_default"`
		DrafterLoaded bool            `json:"drafter_weights_loaded"`
		Vision        struct {
			Enabled *bool `json:"enabled"`
		} `json:"vision"`
	}
	if json.NewDecoder(resp.Body).Decode(&status) == nil {
		p.Context, p.Vision = max(status.Context, 0), status.Vision.Enabled
		var kv string
		if json.Unmarshal(status.KV, &kv) == nil {
			p.KV = kv
		}
		if status.DrafterLoaded && (status.Drafter == "mtp" || status.Drafter == "dflash") {
			p.Spec = status.Drafter
		}
	}
}

func inContainer(pid int, id string) bool {
	if pid <= 0 || id == "" {
		return false
	}
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	return strings.Contains(string(data), "/libpod-"+id+".scope/")
}
