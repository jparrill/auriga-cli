# RF-0001 — Current-state audit

## Observed on `0d55324`

| Probe | Result |
| --- | --- |
| Installed `auriga version`, `profile list`, and `ps` over read-only SSH | Live binary `0d55324`. `profile list` had 21 profiles; only Strata had an explicit port and only Strata showed a port. `gemma4-26b-ciru-vllm` displayed `BIN=-` although `vllm.bin: ~/infra/bin/vllm` resolved to an executable; the profile has no `bin` override. Both `ps` `DETAILS` columns printed `draft:<filename>`. |
| Read-only health and systemd identity | Both slots returned HTTP 200: 8090 served `qwen3.8-27b-dflash2-q4`, 8091 served `gemma4-26b-q4`. The profile names reported by `ps` matched the active unit descriptions in this snapshot. The model file was 17,659,407,264 bytes; this probe did not independently hash it. Strata was configured but not running during this audit. |
| Local binary and isolated YAML fixture with slot ports 18990/18991, dense, inferred MoE, vLLM with `model_dir`, and a profile pinned to 18994 | `profile list` showed `-` for the first three ports, 18994 for the pinned profile, and omitted `BIN` altogether. `show config` derived ports 18990/18991 for those same profiles, but the vLLM row had an empty model field. |
| Local binary with explicit malformed YAML (`profiles: [`) | `profile list` printed `No profiles configured` and exited 0. `root` ignores `ReadInConfig` errors. |
| `make test`; focused `go test` for `Force\|Strata\|Details\|Warmup\|SyncProfileRepairs` across profile, ps, inference, and benchmark | Passed. Existing regression tests are useful characterization for ownership, Strata rollback, inference endpoints, warmup errors, and sync repair. Tests are not evidence that every CLI producer uses the same policy. |
| `go list -f '{{.ImportPath}}: {{join .Imports " "}}' ./...` and root help | Confirmed command-to-command dependencies (`model` and `sweep` import `cli/profile`), provider leaks (`llamaserver` imports `strata`, `benchmark` imports `llamaserver`), and an unwired `internal/cli/serve` package absent from the public root. |

To reproduce the presentation mismatch without models or services, place this fixture in a temporary **`.yaml`** file and run `go run ./cmd/auriga --config <fixture.yaml> profile list` and `go run ./cmd/auriga --config <fixture.yaml> show config`:

```yaml
llama_server:
  slot_1_port: 18990
  slot_2_port: 18991
  bin: /example/llama-server
vllm:
  bin: /example/vllm
profiles:
  dense:
    model: Dense.gguf
  moe:
    model: Model-A3B.gguf
  vllm-moe:
    backend: vllm
    type: moe
    model_dir: /example/weights
  pinned:
    model: Pinned.gguf
    port: 18994
```

## Findings by domain

Unless labeled observed above, findings below are from code inspection. Destructive paths were not exercised on the live server.

| Domain | Current design and weakness | Work item |
| --- | --- | --- |
| **Root, config, version** | [Root](../../../internal/cli/root.go#L18-L114) combines composition, package-global Viper and interaction flags. Invalid explicit YAML looks like an empty catalog. Read and write paths have different representations; [config writes](../../../internal/cli/profile/configwriter.go#L197-L230) replace live bytes directly. Keep Cobra and current version/build reporting. | Typed per-invocation settings; preserve env aliases and config lookup, distinguish first run from invalid input, and keep YAML mutations in one module. |
| **Profile metadata and validation** — `list`, `validate` | [`list`](../../../internal/cli/profile/list.go#L23-L104) renders raw config, conditionally changes the schema, and uses Strata full preflight as metadata lookup. [`validate`](../../../internal/cli/profile/validate.go#L107-L239) owns schema checks, GGUF metadata parsing, and pairwise GTT estimates; its labels can diverge from list and runtime. [Tracked vLLM gap](../../tasks.md#p2---profile-validate-skips-vllm-profiles) is an estimate limitation, not evidence of zero memory or unsupported serving. | Shared configured metadata; typed provider diagnostics. Keep GGUF estimates and GTT math; report missing estimates with a reason and do not assign impossible slot pairs. |
| **Profile lifecycle** — `serve`, `switch`, `stop` | [`serve`](../../../internal/cli/profile/serve.go#L130-L231), [`switch`](../../../internal/cli/profile/switch.go#L82-L206), and [Strata](../../../internal/cli/profile/strata.go#L17-L90) repeat launch/confirm/readiness logic with different defaults. `Quiet` skips model verification in llama-server switch. [`stop <name>`](../../../internal/cli/profile/stop.go#L30-L78) can select a default port without confirming the actual profile; no-arg stop and [legacy switch](../../../internal/cli/profile/switch.go#L294-L326) have `pkill` paths. [`--force`](../../../internal/cli/profile/force.go#L20-L76) already has scoped protections worth retaining. [vLLM](../../../internal/cli/profile/preflight.go#L105-L131) reuses the llama-server resolver to infer which binary to use; executable preflight on switch is gated by `Force`. | Highest operational priority: shared planner/executor, ownership, readiness and rollback. Validate pinned-slot conflicts and missing executables before stopping anything; output options do not control safety. |
| **Profile assets** — `create`, `setup`, `sync`, `prune`, `delete` | [`create`](../../../internal/cli/profile/create.go) and [`setup`](../../../internal/cli/profile/setup.go) primarily provision GGUF profiles; [`sync`](../../../internal/cli/profile/sync.go) has independent discovery/download logic, skips GGUF sync for vLLM and validates a local Strata pack. Launch preflight accepts a legacy flat projector path; sync looks at a per-profile path. [`prune`](../../../internal/cli/profile/prune.go#L117-L152) checks top-level filenames/references and protects Strata packs; it does not enumerate every shard or nested dependency. `delete` edits the config. | Keep provisioning separate from launch. Share asset references and verification, add safe retention checks, and make unsupported/manual provisioning explicit. No automated vLLM snapshot acquisition or Strata pack deletion assumed. |
| **`model`** — `list`, `create`, `ensure`, `prune` | [`list`](../../../internal/cli/model/list.go#L41-L114) mixes Ollama HTTP and GGUF filesystem work with distinct renderers. [`ensure --profile`](../../../internal/cli/model/ensure.go#L38-L51) calls a CLI sibling; bulk ensure logs failures and returns success and may sync unrelated provider profiles. [`create`](../../../internal/cli/model/create.go#L40-L90) is Ollama-specific and uses the constant GGUF path for relative input. [`prune`](../../../internal/cli/model/prune.go#L54-L140) can list all weights for selection (including all via `--yes`); unlike `profile prune`, its candidate list is not limited to orphans. | Share catalog and asset use cases, preserve Ollama pull/create, distinguish explicit deletion from orphan collection, and gate any destructive or exit-status behavior changes individually. |
| **`ps`** | [`gatherStatus`](../../../internal/cli/ps/ps.go#L122-L200) explicitly enumerates backends and builds already-formatted strings; vLLM uses distinct native/container paths. llama-server matches model files, while [legacy endpoint discovery](../../../internal/llamaserver/server.go#L267-L340) can guess a profile solely by port. `ps --watch` mixes live probes, terminal redraw, GPU and disk scans. | Separate discovery/identity from rendering; reuse one observed instance in both tables and other commands. Preserve host summaries; isolate optional failures; make watch cancellable and avoid overlapping snapshots. |
| **`benchmark`** — `run`, `list`, `show`, `compare`, `suites`, `download` | [`run`](../../../internal/cli/benchmark/run.go#L63-L149) resolves through llama-server helpers even for other providers. `--profile` can report `Slot 0`; where no expected served ID is populated, it can select by configured port while another profile is running. [`RunAll`](../../../internal/benchmark/runner.go#L61-L178) mixes HTTP dialect, suite execution, warmup, and persistence; it updates `latest` before validating resume compatibility. Readers separately load run results. [`download`](../../../internal/cli/benchmark/download.go#L55-L168) persists registry entries ahead of confirmation and writes directly into the final suite directory. | Use verified target plus shared inference; preserve format registry and sandbox. Consolidate run reading/writing and keep legacy results readable; publish runs/suites at a verified commit point and preserve explicit error causes. |
| **`show config` / `show perf`** | [`show config`](../../../internal/cli/show/config.go#L43-L158) labels shared ports as llama-server and shows predictive connections that may not reflect a backend's bind/auth. [`show perf`](../../../internal/cli/show/perf.go#L90-L259) resolves metadata independently and calls [`perf`](../../../internal/perf/bench.go) by port, which re-resolves the endpoint throughout one measurement. Raw localhost probes bypass configured hosts/auth. Perplexity is local llama.cpp tooling. | Configured versus observed views; use one identity/endpoint snapshot per measurement, keep PPL capability-specific and show unavailable metrics distinctly from zero. |
| **`sweep`** — `init`, `validate`, `run` | [`run`](../../../internal/cli/sweep/run.go#L124-L294) temporarily rewrites the global YAML, uses a fixed backup, invokes CLI `RunProfileSwitch` with `Quiet`, then relaunches the sweep profile rather than restoring the original occupying instance. [Port selection](../../../internal/cli/sweep/run.go#L542-L552) honors profile port even when the invoked switch chooses a different slot. `init` and `validate` know llama.cpp flag vocabulary; reports already have JSON/CSV writers. | Highest data-integrity priority. Apply typed overrides to an in-memory launch plan, use common lifecycle and measurements, retain reports, and explicitly limit supported tuning to capabilities actually implemented. |
| **Unwired `serve`; operations consumers** | [`internal/cli/serve`](../../../internal/cli/serve/serve.go) is source, but not a root command; tests assert obsolete commands are unregistered. [Stats server and Home Assistant](../../../contrib) have separate service/API contracts, including hard-coded slot metrics endpoints. `make install` ships example YAML, prompts and suites. | Keep public command tree stable. Check references before removing dead code; preserve metrics, paths, build/installation and existing endpoint behavior. No integration rewrite. |
| **Infrastructure** | [`inference`](../../../internal/inference/endpoint.go) already shares request/error handling but also resolves config, scans profiles, and embeds Strata protocol branches. [`exec`](../../../internal/exec/download.go) prints directly and the generic downloader treats HTTP 416 as success; post-download verification currently protects the `profile sync` path, not every caller. | Reuse shared request and process mechanics; move identity, protocol choices, and asset policy to their owning modules. Exercise failures through public operations before changing generic behavior. |

## Priority

1. Unify metadata and observation first so there is a trusted target to mutate. Correct `PORT`, `BIN`, and `DETAILS` at the user entry points in that slice.
2. Eliminate port-only ownership decisions and global sweep rewrites before expanding lifecycle or sweep support.
3. Route benchmark/perf through the same verified target. Improve storage consistency where the existing files or commands expose a specific problem.
4. Preserve working provider quirks. A matching table, successful HTTP response, or present file alone does not establish a correct profile, binary, or model identity.
