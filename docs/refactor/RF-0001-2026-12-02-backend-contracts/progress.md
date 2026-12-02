# RF-0001 — Implementation progress

Status: **in progress**. These entries are evidence, not acceptance of the full refactor.

## Local validation

At `0cb622e`, the working tree passed `make test-all vet build cross-linux`, focused `-race` tests across the CLI, inventory, lifecycle, inference, benchmark and perf packages, and changed-code lint using `GOTOOLCHAIN=go1.26.11`. The global lint baseline still has pre-existing findings. Linux/amd64 builds use `CGO_ENABLED=0`.

The implementation adds configured profile descriptions, common observed-instance records, scoped managed lifecycle coordination, fixed measurement targets, non-mutating sweep overrides, and initial asset and config protections. Existing YAML remains the configuration source. The unwired `internal/cli/serve` package and superseded CLI lifecycle implementations were removed; the public `serve`, `switch`, and `stop` profile commands remain.

## Live tests on Auriga

Tests ran from isolated source/build directories under `~/infra/services/auriga-rf-0001.dNpxXp`; the installed CLI and default YAML were not replaced. The YAML and affected units were backed up before testing.

- Read-only `profile list` showed the configured/default port and effective vLLM launcher, and `ps` showed active ports without `draft:` in `DETAILS`.
- In slot 1, llama-server → native vLLM → Strata → llama-server replacement succeeded without `--force`. Each provider served the expected model and returned `42` to a direct arithmetic request; `ps` showed the matching healthy instance.
- One GSM8K fixture per backend passed (1/1) using a 1024-token limit. The earlier 128-token runs correctly recorded 0/1: generated answers were truncated before the required final marker. These are smoke tests, not model-quality evaluations.
- `show perf` measured all three providers. One llama-server sweep combination completed and restored the previous slot occupant; its temporary configuration remained byte-identical.
- After the runs, the original llama-server unit and enabled state were restored, slot 2 retained its original PID, and the default YAML was byte-identical to its backup. These observations refer to the end of those tests, not subsequent host activity.
- A forced replacement failure exposed a recovery timeout defect: the replacement's three-second timeout was also applied to the previous model, which was still loading when rollback timed out. The external test cleanup restored the original unit; slot 2 and the default YAML remained unchanged. A minimum recovery budget was added and verified in a second live failure injection: Auriga reported the replacement failure, restored the Qwen model, confirmed it healthy and kept its unit enabled. The other slot and default YAML remained unchanged.

## Remaining acceptance work

- Expand the failed-start rollback test to other provider pairs and management modes, and validate cancellation and failures between stopping, unit installation, enablement, readiness, and restoration.
- Finish consolidating model and profile asset operations so callers do not depend on sibling CLI packages; make destructive cleanup fail closed when active-asset discovery is incomplete, and verify nested/split references and legacy projectors end to end.
- Establish explicit unavailable/error handling for every provider in `profile validate`, `model` catalog, and optional measurements. `show config` still contains generic client examples, not proof that a particular provider listens on every displayed address.
- Complete lifecycle and discovery contract tests for native and container vLLM, daemon/PID reuse, competing listeners, equal/custom ports, and interrupted operations. Verify no-argument stop and config edits under concurrency.
- Run a final full test/race/lint/build and authorized live smoke against the exact release candidate, including reboot/persistence only if explicitly scheduled. Do not equate the current branch with completed RF-0001 or merge readiness.
