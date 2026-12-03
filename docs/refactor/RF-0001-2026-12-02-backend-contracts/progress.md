# RF-0001 — Implementation progress

Status: **in progress**. These entries are evidence, not acceptance of the full refactor.

## Local validation

At `0cb622e`, the working tree passed `make test-all vet build cross-linux`, focused `-race` tests across the CLI, inventory, lifecycle, inference, benchmark and perf packages, and changed-code lint using `GOTOOLCHAIN=go1.26.11`. The global lint baseline still has pre-existing findings. Linux/amd64 builds use `CGO_ENABLED=0`.

The implementation adds configured profile descriptions, common observed-instance records, scoped managed lifecycle coordination, fixed measurement targets, non-mutating sweep overrides, and initial asset and config protections. Existing YAML remains the configuration source. The unwired `internal/cli/serve` package and superseded CLI lifecycle implementations were removed; the public `serve`, `switch`, and `stop` profile commands remain.

Through `60b5a93`, the lifecycle coordinator also recovers a vacant slot after a partial stop or cancellation. Local tests through `191a968` cover lock contention on the selected slot, persistent launch failures at install/start/enable, sweep recovery after a partial stop, and reaping a cancelled daemon launch. `profile sync` and `model ensure` use the shared `modelassets` package. Both prune commands recheck protection after confirmation and refuse managed GGUF deletion when process inspection fails. Fixtures cover nested split weights and symlinked legacy flat projectors. Full tests, focused race tests, vet, changed-code lint, and local and Linux/amd64 builds passed at `191a968`, which adds tests only to the `60b5a93` production code.

## Live tests on Auriga

Tests ran from isolated source/build directories under `~/infra/services/auriga-rf-0001.dNpxXp`; the installed CLI and default YAML were not replaced. The YAML and affected units were backed up before testing.

- Read-only `profile list` showed the configured/default port and effective vLLM launcher, and `ps` showed active ports without `draft:` in `DETAILS`.
- In slot 1, llama-server → native vLLM → Strata → llama-server replacement succeeded without `--force`. Each provider served the expected model and returned `42` to a direct arithmetic request; `ps` showed the matching healthy instance.
- One GSM8K fixture per backend passed (1/1) using a 1024-token limit. The earlier 128-token runs correctly recorded 0/1: generated answers were truncated before the required final marker. These are smoke tests, not model-quality evaluations.
- `show perf` measured all three providers. One llama-server sweep combination completed and restored the previous slot occupant; its temporary configuration remained byte-identical.
- After the runs, the original llama-server unit and enabled state were restored, slot 2 retained its original PID, and the default YAML was byte-identical to its backup. These observations refer to the end of those tests, not subsequent host activity.
- A forced replacement failure exposed a recovery timeout defect: the replacement's three-second timeout was also applied to the previous model, which was still loading when rollback timed out. The external test cleanup restored the original unit; slot 2 and the default YAML remained unchanged. A minimum recovery budget was added and verified in a second live failure injection: Auriga reported the replacement failure, restored the Qwen model, confirmed it healthy and kept its unit enabled. The other slot and default YAML remained unchanged.
- The isolated `60b5a93` build repeated the slot 1 transition across native vLLM, Strata and llama-server. Each model was healthy in `ps` and passed the same one-problem GSM8K suite. This build also passed `profile prune --dry-run` and restored persistent Qwen after an induced vLLM start failure. Both services were healthy after cleanup; the slot 2 PID and live YAML matched their pre-test state.
- The same build also switched Qwen to daemon mode, then recovered it as a healthy `pid-file` instance after the same persistent vLLM start failure, preserving the prior 8192-token context. Test cleanup stopped the daemon by profile name and restored the original enabled systemd unit; both slots were healthy and the slot 2 PID and live YAML were unchanged.
- The installed `dev` build `6eb4323` was checked separately using the [Smoke tests](../../smoke-tests.md). The run covered all five CLI domains and interrupted and resumed a multi-problem benchmark. A missing asset in `profile setup --dry-run` exposed a reproducible panic; the setup path for an already-present asset passed.

## Remaining acceptance work

- Exercise recovery from a live container launch and cover live cancellation across management modes. The daemon failure-injection test verifies recovery from a failed replacement, not asynchronous cancellation on the host.
- Finish extracting GGUF inspection and memory estimates from the CLI. Keep manual provider asset provisioning and verify reference protection against backend configurations that reference assets outside explicit llama-server model flags and Strata pack roots.
- Establish explicit unavailable/error handling for every provider in `profile validate`, `model` catalog, and optional measurements. `show config` still contains generic client examples, not proof that a particular provider listens on every displayed address.
- Complete lifecycle and discovery contract tests for native and container vLLM, daemon/PID reuse, competing listeners, equal/custom ports, and interrupted operations. Verify no-argument stop and config edits under concurrency.
- Run a final full test/race/lint/build and authorized live smoke against the exact release candidate, including reboot/persistence only if explicitly scheduled. Do not equate the current branch with completed RF-0001 or merge readiness.
