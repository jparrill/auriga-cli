# Managed Podman inference

`backend: podman` runs any compatible prebuilt inference image on local Linux
using rootless Podman. Set `podman.model_id` to the exact ID returned by
`/v1/models`. The endpoint must expose a single model and support OpenAI-compatible
chat completions for benchmarks and performance measurements.

The shared slot defines the **host port** (default `8090` or `8091`).
`profiles.<name>.port` optionally pins a profile to that port.
`podman.container_port` sets the **container** side. By default Podman
publishes on `0.0.0.0` (all IPv4 interfaces). For a local-only workload
set `podman.address: 127.0.0.1`; an IPv4 address assigned on the host
restricts publication to that address. For example, a vLLM image serving
internally on `8000` can be reached through host port `8091`.
To use `18090` on the host instead of `8090`, set
`llama_server.slot_1_port: 18090` and adjust or omit the profile's port pin.
Only the selected API is published. The bind address does not configure
authentication in the workload.

## Launch recipes

Use exactly one mode. The [example configuration](../config.yaml.example)
has a standalone Inline Halogen recipe. For an image with an existing
entrypoint, `command` replaces its arguments. `entrypoint` and `command` are
argv arrays; set the model path, context and served name using the image's
own CLI or environment. For a multi-container Inline workload use
`inline: {service: api, services: {...}}`.

For Compose, put `compose: {file: halogen.compose.yaml, service: halogen}`
under `podman`. The file path is relative to the Auriga configuration.
A minimal `halogen.compose.yaml` uses the same service fields as Inline:

```yaml
services:
  halogen:
    image: ghcr.io/peonist-ai/halogen-flash-server:0.21.0
    ipc: host
    devices: [/dev/kfd, /dev/dri]
    group_add: [keep-groups]
    ulimits: {memlock: {soft: -1, hard: -1}}
    volumes: ["${HOME}/infra/ai/models/halogen/qwen3.8-27b:/models:ro"]
    environment:
      HALOGEN_CHECKPOINT: /models/qwen38-27b-ht4.hgn
      HALOGEN_VISION_TOWER: "1"
      HALOGEN_CTX: "32768"
      HALOGEN_KV_POOL_POSITIONS: "32768"
```

Both modes support `image`, `entrypoint`, `command`, `ipc`, `devices`,
`group_add`, `ulimits`, bind-mount `volumes`, explicit scalar `environment`
or a list of `KEY=value`, and local `env_file` paths with explicit assignments.
Relative service files and bind paths resolve relative to their containing
YAML. `${HOME}` and `~/` are supported in paths. Use read-only mounts for
preprovisioned weights. Device access and IPC are image/host-specific;
for Halogen on Auriga, `ipc: host` must reach Podman explicitly.

`depends_on` includes transitive dependencies on a private launch network
with service-name aliases. Use a list or `condition: service_started`.
An API should retry its helpers until ready; optionally set `podman.health_path`
for a workload readiness check. Only the API may declare `ports`, and the
declaration must exactly match Auriga's configured address and TCP mapping. Leave it out
to use an unpinned recipe on either slot. Fixed names, builds, host networking,
external Compose resources and other dependency conditions are unsupported.
Auriga imports the selected graph; unrelated services in the Compose file
and existing Compose deployments stay independent.

## Manage and observe

```sh
auriga profile validate
auriga --dry-run profile switch halogen-qwen3.8-27b --slot 1 --persistent
auriga profile serve halogen-qwen3.8-27b --slot 1 --daemon
auriga profile switch halogen-qwen3.8-27b --slot 1 --persistent
auriga show perf halogen-qwen3.8-27b
auriga profile sync --name halogen-qwen3.8-27b
auriga profile stop halogen-qwen3.8-27b
```

`pull_policy` is `never`, `missing` (default), or `always`. `always` follows
the configured tag on each start; it does not select a different tag or
update a running service. A digest stays pinned. During a switch Auriga
stages all candidate images before stopping the occupant and can restore the
previous image IDs without re-pulling. An explicit `profile sync` checks
the registry by pulling each configured reference regardless of `pull_policy`.
It restarts an active service only if an image ID changes. It preserves
the running mode, bind, and other service settings; use `profile switch`
to apply recipe changes. Inactive profiles stay stopped. `--dry-run`
previews the sync without pulling or restarting.

`--persistent` installs rootless Quadlet sources under the user's containers
systemd configuration. Quadlet generates a `.service` unit, then
`systemd --user` starts and supervises it. `ps` shows `MANAGED=quadlet` for
that case, together with the generated unit, publication, and image.
The endpoint unit is linked to the user default target and starts its
dependency units. Unattended boot also needs the systemd user
manager to start at boot (typically via linger). `profile stop` removes only
the owned sources and containers, including the verified workload's private
network. The images and mounted assets remain. `profile sync` does not
download the container's weights; provision those separately. `--ctx-size`,
llama-server sweeps and perplexity are not supported for Podman profiles.
