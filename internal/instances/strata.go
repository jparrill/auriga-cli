package instances

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/strata"
)

type strataObserver struct{}

func (strataObserver) observe(ctx context.Context, s snapshot) []Instance {
	var result []Instance
	for _, port := range s.ports {
		unit := strata.Unit(port)
		fields := unitFields(ctx, unit)
		if name := profileInUnit(fields["Description"], "Auriga Strata ("); name != "" &&
			fields["ActiveState"] == "active" && strata.ActiveProfile(port) == name {
			p := Instance{
				Backend: "strata", Port: port, PID: positiveInt(fields["MainPID"]),
				Profile: name, Management: "systemd", Health: "unverified",
			}
			if p.PID > 0 {
				p.Owner = &Owner{Unit: unit, PID: p.PID, StartTime: processStartTime(p.PID)}
			}
			for _, profile := range s.profiles {
				if profile.Name == name && profile.Backend == p.Backend {
					p.Type = profile.Type
					break
				}
			}
			if saved, err := strata.Previous(name, port); err == nil {
				p.Endpoint = inference.ForRuntime(saved)
				p.Model, p.Context, p.Spec = saved.Model(), saved.Context, saved.Spec()
				exe, _ := saved.Config["exe"].(string)
				if exe != "" {
					p.Binary = filepath.Base(exe)
				}
				rawArgs, _ := saved.Config["args"].([]any)
				args := make([]string, 0, len(rawArgs))
				for _, arg := range rawArgs {
					args = append(args, fmt.Sprint(arg))
				}
				p.KV = Flag(args, "--kv")
				vision := saved.Vision()
				p.Vision = &vision
				if visionConfig, ok := saved.Config["vision"].(map[string]any); ok {
					p.Adapters.Projector, _ = visionConfig["mmproj"].(string)
				}
				probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
				if p.Endpoint.Ready(probeCtx) == nil {
					p.Health = "healthy"
				}
				cancel()
			}
			result = append(result, p)
			continue
		}
		var matches []Instance
		for _, profile := range s.profiles {
			if profile.Backend != "strata" || profile.Port != port {
				continue
			}
			e, err := inference.ForConfiguredProfile(profile.Name, port)
			if err != nil {
				continue
			}
			probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
			err = e.Ready(probeCtx)
			cancel()
			if err != nil {
				continue
			}
			matches = append(matches, Instance{Backend: "strata", Profile: profile.Name, Type: profile.Type,
				Model: e.Model, Port: port, Endpoint: e, Health: "healthy", Management: "external"})
		}
		if len(matches) > 1 {
			p := matches[0]
			p.Profile, p.Type = "", ""
			result = append(result, p)
		} else {
			result = append(result, matches...)
		}
	}
	return result
}
