# RF-0001 — Backend contracts and a consistent CLI

- **Status:** In progress
- **Opened:** 2026-12-02
- **Baseline:** `0d55324`
- **Scope of this proposal:** Investigation and implementation plan. No code, configuration, storage, or deployment changes.

## Summary

Give Auriga one way to resolve a profile, identify the instance actually running, manage a slot, and render command results. llama-server, vLLM (native or Podman), and Strata implement the same small Go interfaces where they serve the same purpose. Provider implementations own their own launch, inspection, and protocol details. Commands own formatting and user interaction. A slot usable by a provider remains usable by any other provider.

The current failure mode is distributed policy: each command decides which fields to read, which defaults to infer, and what qualifies as the active profile. Adding an interface to the existing backend-specific CLI branches would leave that problem in place. Start with one shared read path and prove it with the requested `PORT`, `BIN`, and `DETAILS` changes. Then move lifecycle policy and measurement consumers, reusing working provider code and deleting superseded paths.

## Confirmed product decisions

| Subject | Decision |
| --- | --- |
| Profile `PORT` | Explicit `profiles.<name>.port`, otherwise the intended slot's configured port. `auriga-prime` is slot 1 (normally dense); `auriga-lite` is slot 2 (normally lighter MoE). The default ports are 8090 and 8091. `profile list` is configuration; `ps` shows the observed runtime port, even when it differs. |
| Start and switch | Continue requiring `--slot 1` or `--slot 2`. If an explicit profile port disagrees with that slot, reject the request before touching any instance. A type-derived default is a preference; an unpinned profile can explicitly use either slot. Legacy non-slot ports remain visible and discoverable but are not valid lifecycle targets in this proposal. |
| Slot replacement | Normal `profile switch` can replace any Auriga-managed occupant after confirmation, regardless of provider. Discovery determines ownership. External or ambiguous occupants are never stopped by the managed workflow. Preserve `--force` as an accepted compatibility flag, without making it a requirement for cross-provider switches or letting it override ownership, preflight, or stop failures. |
| Rollback inputs | Reconstruct the prior launch from the configured profile and provider defaults, reconciled with the active unit or process for launch-time overrides and mode. Reuse an existing verified saved launch when available; a new snapshot format is unnecessary. |
| Profile `BIN` | Effective configured executable: llama-server binary, vLLM native launcher or configured wrapper, Strata engine executable. `ps` reports observed process or launch evidence. |
| Presentation | Retain the current look and command-specific tables. Each command has one output contract across providers. Remove `draft:` from both `ps` `DETAILS` cells; retain `spec:`. Drafter configuration and provisioning are unaffected. |
| Ollama | Keep its separate service and model catalog role. Share observation and presentation conventions without adding managed slot lifecycle. |
| Storage | Evaluate YAML, SQLite, and hybrid. Retain YAML and existing data formats for this refactor. See [storage evaluation](storage.md). |

Compatibility working assumption: retain public commands, existing flags, scripts' input and artifact formats, and familiar output, except the requested fields and the safety/error corrections explicitly inventoried in the plan. Exact incidental spaces and map iteration order are not contracts. No new public output format or flag is needed.

## Read the proposal

1. [Current-state audit and reproducible evidence](audit.md) — symptoms, domain-by-domain assessment, and priorities.
2. [Target design and contracts](design.md) — resolved profile versus running instance, Go seams, provider responsibilities, lifecycle and presentation.
3. [Delivery and verification plan](implementation.md) — independently reviewable slices and acceptance gates.
4. [Storage evaluation](storage.md) — ownership of existing data, options, recommendation, and grounds to reconsider.
5. [Implementation progress](progress.md) — tests completed, evidence, and outstanding acceptance work.

Success means adding a provider changes its implementation, registration, configuration decoding where necessary, and conformance fixtures. It does not require adding provider branches or new table layouts to `ps`, `profile list`, `benchmark run`, or `show perf`. Existing providers remain fully usable during migration.

## Implementation progress

The `dev` branch contains initial configured metadata, runtime discovery, managed lifecycle, measurement, sweep, and asset-safety changes. It is not yet a completed implementation of every acceptance gate above. In particular, preserve existing runtime formats and validate recovery, safety, and reporting independently before promoting it to `main`. The baseline audit describes `0d55324`, not the current behavior.
