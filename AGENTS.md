# auriga-cli

Go CLI for managing local inference, models, benchmarks, and parameter sweeps.
`CLAUDE.md` points to this file; update the shared instructions here.

## Development

1. Trace the public Cobra entry point and identify the owning domain below. Put
   orchestration in the shared use case, backend mechanics in its adapter, and
   text, tables, confirmation and exit handling at the CLI boundary.
2. Keep configured profiles, observed instances, and operation targets distinct.
   Extend the relevant typed contract or adapter registry when adding a backend.
   Reuse existing provider transports and helpers. New core code must not import
   Cobra or depend on a sibling CLI command. Decode new settings at the boundary;
   do not introduce new global Viper dependencies into core or provider contracts.
3. Keep changes reviewable and compatible with existing flags, YAML, units,
   PID/marker files and reports. Test behavior through normal entry points.
   Use table-driven Go tests named `When X, it should Y`; use offline fixtures
   for processes/files/HTTP and cover refusal, rollback, and legacy data where
   the change touches those paths.
4. Run `make test-all vet build` for Go changes, focused `go test -race` for
   stateful or concurrent paths, and changed-code lint. Use `make cross-linux`
   for Linux compatibility. Check the [Smoke tests](docs/smoke-tests.md) when
   command behavior, flags, deployment, or live inference changes.
5. After validating an implementation, commit only the task's changes with
   `git commit -s` and push the working branch before reporting completion.
   Verify that the remote branch points to the new commit.

### Build, install, and smoke

| Target | Use |
| --- | --- |
| `make build`, `make install` | Build locally; install binary, config defaults, prompts and suites. |
| `make test`, `make test-all` | Run short or full Go tests. |
| `make fmt`, `make vet`, `make lint` | Format and validate Go code. `make all` also runs short tests and build. |
| `make smoke` | Run `contrib/auriga-smoke.py` **locally on the host under test** against its installed CLI. |
| `make smoke SMOKE_ARGS=--live` | Opt into slot 1 switches, rollback and sweep on the test host. |

Smoke tests **must always run in the checkout on the host under test**. The target
must invoke the runner directly, without SSH. The runner creates its fixtures,
cleans up only what it generates, and verifies restoration in live mode.
Record the installed commit and actual outcomes; fixtures and live checks
establish different behavior. Before live tests, capture the config, units,
enablement and other-slot PID, and confirm restoration afterward. Use one
provisioned model per managed backend for routine smoke coverage.

For regular deployment, sign off the commits, push, then update the checkout on
Auriga and run `make install` there. Use `make deploy-remote` only for quick
iterations; do not hand-copy cross-compiled binaries. Do not restart services
just to adopt read-path CLI changes.

## CLI domains and ownership

| CLI domain | Public commands and shared implementation |
| --- | --- |
| `profile` | `list`, `create`, `setup`, `delete`, `sync`, `prune`, `validate`, `serve`, `switch`, `stop`. Use `internal/profilecatalog` for configured metadata, `internal/modelassets` for GGUF operations, and `internal/lifecycle` for managed slots. `internal/cli/profile/managed.go` wires current launch and recovery adapters. |
| `model` | `list`, `create`, `ensure`, `prune`. `create` imports into Ollama; `ensure --profile` shares the sync path with `profile sync`. Ollama remains a separate service/catalog, outside managed inference slots. |
| `ps` | One-shot and `--watch`. `internal/instances` reconciles observed processes, units, containers and endpoints. Observation and ownership are separate; an external instance can be visible without being stoppable. |
| `show` | `config` presents configured connections and profiles. `perf [profile]` measures observed instances via `internal/inference` and `internal/perf`. Use `--ppl` to request uncached llama-server perplexity; ordinary perf can show cached results. |
| `benchmark` | `suites`, `download <suite>`, `run --slot N` or `run --profile NAME`, `list`, `show`, `compare`. `internal/benchmark` owns execution and saved results; `formats.FormatRunner` owns suite prompt construction and scoring. |
| `sweep` | `init`, `validate --config`, `run --config --format json\|csv`. Trials use in-memory llama-server overrides and the common slot lifecycle. Restore the prior occupant, or the empty slot, after the experiment. Return an explicit unsupported diagnostic for other providers. |

`cmd/auriga` is the entry point; `internal/cli` registers the Cobra tree. There is
no standalone `serve` domain: lifecycle commands live under `profile`.
`internal/llamaserver`, `internal/vllm`, and `internal/strata` supply launch and
provider behavior; `internal/systemd` and `internal/exec` handle OS mechanics.
`internal/ui` provides shared table and confirmation rendering. Keep provider
special cases out of shared table layouts and measurement loops.

## Configuration and formats

- **Auriga config:** `~/.config/auriga/config.yaml` or explicit `--config`.
  Preserve existing defaults and environment aliases; reject malformed explicit
  config. See [`config.yaml.example`](config.yaml.example) and
  `internal/cli/root.go` for the supported inputs. YAML remains the source of
  truth; `profile create/delete` preserve unrelated values, comments, and
  permissions through the YAML writer. Sweeps never write this file.
- **Config keys:** `llama_server` holds shared slot ports, legacy llama-server
  defaults, GGUF/projector paths and perplexity settings; `vllm` holds launcher
  and container defaults; `ollama` holds its separate catalog and endpoint;
  `benchmark` holds limits, suite location and result storage; `profiles`
  contains named profiles. Common profile fields are `backend` (defaults to
  `llama-server`), `type`, `port`, `ctx_size`, `repo`, `bin`, and `flags` where
  supported.
- **Provider inputs:** llama-server uses `model`, optional `mmproj`,
  `mtp_drafter`/`dflash`, and optional drafter repo overrides. vLLM uses
  `model_dir` and resolves the launcher from profile `bin`, then `vllm.bin`,
  then `vllm` on `PATH`; a Podman wrapper is an explicit choice. Strata uses
  private qualified runtime JSON referenced by `runtime_config`; preserve
  auth, pack paths and qualified tuning. See [Strata operations](docs/strata.md)
  before changing its launch or recovery.
- **Assets:** preserve nested/split GGUF names, profile-specific and legacy flat
  projectors, and existing alternate local revisions. Drafter repos fall back
  to the profile repo. With drafters configured, reuse the existing
  `--model-draft` injection and honor an explicit flag. `create/setup --dflash`
  discover drafters in the supplied repo; vLLM/Strata use manual or
  provider-specific provisioning.
- **Benchmark suite and artifacts:** suites use `suite.yaml` plus the dataset
  declared by its `problems` field (commonly JSONL). Shipped suites live in
  `suites/`. Runs live in `benchmark.results_dir` with per-problem
  `metadata.json`, JSON `summary.json` on completion, and a `latest` symlink.
  Keep the fail-fast benchmark warmup before publishing a new run. Readers
  share summary loading; preserve legacy results without backend
  metadata. Keep resumable per-problem results on interruption, skip prior
  successes, and rerun failures only with `--retry-failed`. Code evaluation
  uses the existing Podman/Docker sandbox.
- **Sweep artifacts:** `sweep ... --config` selects the sweep YAML, not the
  main YAML. Preserve existing parameter syntax and JSON/CSV report layouts.
  Record failed trials and partial results honestly.
- **Presentation:** `profile list` keeps
  `PROFILE BACKEND TYPE PORT SPEC REPO MODEL VISION BIN`; `PORT` is
  configured/default and `BIN` is the effective executable. In both `ps`
  tables, `DETAILS` is `ctx:<tokens> kv:<type> vision:<bool> spec:<kind>`, with
  `-` for unknown values and no `draft:` field. `ps` uses observed ports,
  launch facts and health; `show config` shows configuration and suggested
  URLs, not evidence that a provider is listening. Use one schema per command
  across providers and keep missing metrics distinct from measured zero.

## Musts

- **Slots are shared.** Configured defaults are slot 1 for dense/unknown
  (8090) and slot 2 for MoE (8091), using `llama_server.slot_1_port` and
  `slot_2_port`. `profiles.<name>.port` pins the profile. Require explicit `--slot` for
  serve/switch; unpinned profiles can run in either slot. Reject a pin mismatch,
  invalid/equal slot ports, and raw flags that override the approved bind before
  touching services. A legacy port such as 8094 is not an implicit third slot.
- **Ownership before mutation.** Validate assets, executable and recovery
  before stopping anything; recheck the occupant under the effective port
  lock. `serve` requires an empty slot. `switch` can replace any verified
  managed backend without `--force`; `--force` is compatibility only.
  `--yes` bypasses prompts, never checks. Stop only the verified selected
  occupant; named stop cannot fall back to a different profile and no-arg
  stop is scoped to managed slots. Preserve unrelated slots and reject
  unmanaged, stale, or ambiguous ownership.
- **Readiness and recovery.** Verify readiness and served identity together.
  Capture the previous launch with active overrides, mode and enablement;
  reuse Strata's verified saved runtime. On partial stop, failed start or
  cancellation, use bounded cleanup/recovery independent of the cancelled
  context. Restore only when safe and report both the original and recovery
  errors. Do not infer ownership solely from a configured port or model name.
- **Pin measurement targets.** Resolve one observed endpoint and model for a
  benchmark or perf operation. Explicit inactive or ambiguous profiles must
  fail instead of measuring a different service. Keep auth private and redact
  credentials from previews, output, and artifacts. Report unavailable
  provider metrics and estimates explicitly.
- **Dry run and deletion.** Preview without downloads, writes, or service
  changes. Recheck configured and active references before pruning; fail closed
  when active asset inspection is incomplete. Protect split shards, projectors,
  drafters and Strata packs. Use staged writes for downloads/config updates;
  preserve verification and retries, and never report incomplete files as ready.

## Model and service conventions

- Prefer trusted Q8_0/Q8_K_XL GGUFs (for example, Unsloth or bartowski)
  with MTP where available. Use Q4 when Q8
  cannot fit the intended concurrent setup. MTP built into the model, external
  MTP drafters, and DFlash are distinct. Use qualified binaries and runtime
  flags rather than assuming all provider builds have the same capabilities.
- Size context against the model limit and measured GTT budget for both active
  profiles. For direct launches, `--ctx-size` overrides profile `ctx_size`,
  then `llama_server.ctx_size` (default 131072); Strata uses profile/provider
  defaults when no CLI override is supplied. Typical starting points are
  65536 for dense and 131072 for MoE; validate larger contexts on the host.
- Preserve `auriga-llama-server-{port}.service` (also used by direct vLLM),
  `auriga-strata-{port}.service`, and `/tmp/auriga-llama-server-{port}.pid`
  compatibility. A unit name alone does not establish backend or ownership.

## References to open when the task touches them

- **Refactor and new providers:** [RF-0001 design](docs/refactor/RF-0001-2026-12-02-backend-contracts/design.md)
  for contracts and intended seams, [delivery matrix](docs/refactor/RF-0001-2026-12-02-backend-contracts/implementation.md)
  for acceptance criteria, and [progress](docs/refactor/RF-0001-2026-12-02-backend-contracts/progress.md)
  for known gaps. Check current code before treating the target design as implemented.
- **Server operations and deployments:** [server guide](docs/server.md),
  including AI Services for deployment conventions; [measured hardware](docs/server-hardware.md)
  for memory and device limits.
- **Functional checks:** [Smoke tests](docs/smoke-tests.md) for invocation,
  cleanup requirements, the flag inventory and live evidence.
