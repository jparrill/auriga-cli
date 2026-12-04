# Smoke tests

Functional checks for the installed Auriga CLI on the Auriga host. Run the
installed binary (`~/bin/auriga`) and record its version
and checksum. Use one already-provisioned model per managed backend.

## Run the standalone smoke runner

On Auriga, from the checkout, run against the locally installed CLI:

```bash
make smoke
make smoke SMOKE_ARGS=--live
```

To run the script directly:

```bash
python3 contrib/auriga-smoke.py --expect-commit "$(git rev-parse --short HEAD)"
python3 contrib/auriga-smoke.py --live
```

The runner uses Python 3.11+, PyYAML, the installed Auriga CLI, Ollama,
rootless Podman with Quadlet, and a locally provisioned
`docker.io/library/python:3.10-slim` fixture image.
It creates its own fixtures, including a small Hugging Face GGUF download
and a loopback Ollama instance. Use `--binary /path/to/auriga` to test an
isolated build. A failed assertion produces a nonzero exit; the case summary
is written to stdout/stderr. Redirect that output yourself if needed.

The default run leaves the live inference services running. `--live` also
switches slot 1 through native vLLM, Strata, and llama-server, exercises
rollback and JSON/CSV sweeps, interrupts a benchmark after three saved
successes, and tests resumption, retries, and daemon lifecycle. It assumes
slot 1 is either free with its native service disabled or running the
enabled Qwen service, and the existing llama-server in slot 2 is healthy.
Do not run other lifecycle or sweep commands against these slots during
the run. SM-PD-01 uses an isolated host port in both modes and checks the
published API, pull refusal, generated Quadlet, service restart and exact-image
rollback after a helper fails. Live SM-PD-02 qualifies the provisioned Halogen
image with text, vision and native/Podman transitions without restarting the
standalone Halogen service on port 8731.

Temporary configuration, logs, suites, model fixtures, and benchmark results
are removed on normal exit or a handled interruption. Live mode restores the
original unit files and runtime state, checks the other slot and YAML, and
removes only sweep reports identified as newly written by its own commands.
The existing Auriga slot lock is reused. The flag inventory below also
includes manual probes beyond the runner, such as foreground cancellation
and Hugging Face projector and drafter discovery.

The first live runner validation on Auriga passed 23 checks on the isolated
setup-fix build. The remaining check mistakenly included the `latest` symlink
among completed run directories. After excluding symlinks, `list`, `show`, and
`compare` passed against saved benchmark results. The live validation restored
both endpoints, preserved the slot 2 PID and YAML, and left no smoke workspace
or new sweep report behind. The default run on installed `6eb4323` correctly
reported the known `profile setup --dry-run` panic as a failure.

## Test cases

| ID | Exercise | Pass condition |
| --- | --- | --- |
| SM-01 | `version`, `ps`, `profile list`, `show config` | The installed commit matches the intended build. Both baseline instances are healthy. The profile list reports configured ports and effective binaries; `ps` reports observed slots and omits drafter filenames. |
| SM-02 | `model list --backend ollama`, `model list --backend llama-server`, `benchmark suites`, `profile validate` | Catalogs and suite registry are readable. Validation reports real configuration issues and explicitly marks unsupported estimates. Record validation findings even when serving works. |
| SM-03 | `profile prune --dry-run` and global `--dry-run profile switch` | The commands exit normally without removing assets, restarting instances, or changing the configuration or units. |
| SM-04 | Switch an explicitly pinned profile to the wrong slot; stop an inactive profile; benchmark an inactive profile | Each operation returns nonzero with the expected reason. Running instances and config are unchanged, and the inactive benchmark publishes no results. |
| SM-05 | `profile switch PROFILE --slot 1 --persistent --ctx-size 8192`, then `ps` | Replace the managed occupant without `--force`. The expected backend and profile become healthy on slot 1; slot 2 keeps its PID. |
| SM-06 | `benchmark run --profile PROFILE --suite smoke --timeout 120`; `show perf PROFILE` | Exactly one GSM8K fixture passes (1/1) using a 1024-token limit and an isolated result directory. Performance output identifies the same active profile and reports measured TTFT and generation throughput. |
| SM-07 | `benchmark list`, `benchmark show latest`, `benchmark compare RUN-A RUN-B` | Readers open the new artifacts. For comparison, pass two run names from `list`; confirm both runs are present in the comparison. |
| SM-08 | Set the replacement's binary to `/usr/bin/false` using a private config copy and switch slot 1 | Replacement returns nonzero and reports recovery. The previous profile is healthy again and retains its persistent enabled state. |
| SM-09 | `sweep validate --config SWEEP`, then `--yes sweep run --config SWEEP` with one combination | The JSON report has exactly one successful result with nonzero TTFT and generation rate. The previous occupant is healthy afterward, and the live YAML is byte-identical to its backup. |
| SM-10 | Restore original slot 1 state and inspect both slots | The original unit files and enabled state, both health endpoints, the slot 2 PID, and the live config match the baseline checks. |
| SM-11 | `profile create`, `delete`, `sync`, `setup`, `model ensure`, `create`, and `prune` with isolated files/configuration | Create/delete preserve unrelated settings, comments, and permissions. Existing files are recognized by sync/ensure. Prune removes an orphan fixture and preserves its configured neighbor. Check setup's already-present path and dry-run behavior separately. |
| SM-12 | `benchmark download` from a loopback fixture; `sweep init`; `completion zsh` | The suite is installed and listed as ready in an isolated registry. The sweep template is valid YAML for the chosen profile. Completion emits a script. |
| SM-13 | Run a multi-problem suite with `benchmark run --slot 1`; send SIGINT after three persisted successes; resume by run name | The first run stops before completion. Saved successes remain readable and are not rerun or overwritten by resume. Record whether `latest` and `summary.json` exist before resume. |
| SM-14 | Run `profile stop PROFILE` followed by `profile serve PROFILE --slot 1 --daemon` | A named stop releases slot 1. Serve brings the expected profile back as a healthy PID-file-managed instance. Slot 2 keeps its PID. |

## Run setup

- Capture the initial slot occupants, unit contents and enablement, process IDs,
  configuration, and binary version before any switches. On the host, store
  backups and logs in an owner-only run directory.
- Run the read-only and refusal checks first. Run the disruptive checks in an
  authorized window and on slot 1 only. Restore its original unit even if a
  case fails; differing slot 2 PID or YAML bytes are failures.
- Derive the benchmark and failure-injection configuration from a copy of the
  current configuration. Keep benchmark results private to the run. The sweep
  command uses the default Auriga configuration and writes its own report;
  verify the default configuration did not change.
- Record assertion outcomes as well as command exit codes. A successful command
  alone does not establish that the expected model was served, a fixture passed,
  or a previous instance was restored. Keep raw logs private.

The benchmark fixture lives under a private `benchmark.suites_dir` as
`smoke/suite.yaml` and `smoke/problems.jsonl`:

```yaml
name: smoke
format: gsm8k
language: text
problems: problems.jsonl
```

```jsonl
{"task_id":"addition","prompt":"What is 17 + 25? End with #### followed by the number.","test":"#### 42"}
```

The tested sweep varies only `threads`, with the existing Qwen profile:

```yaml
profile: qwen3.8-27b-dflash2-q4
slot: 1
iterations: 1
parameters:
  threads: ["16"]
```

## Installed build: 2026-12-03

- Host: Auriga, Linux/amd64. Installed binary: `~/bin/auriga`, `dev` commit
  `6eb4323`, SHA256
  `e50877154ed1149fd9f26ae9b0641f210f0bab3c78cefa4e592b1c23385f03cb`.
- Live evidence: `~/infra/services/auriga-smoke-2026-12-03.RN6qvC/`.
  Isolated configuration and asset evidence:
  `~/infra/services/auriga-smoke-config-2026-12-03.7mdlba/`.
- Slot 1 baseline: Qwen3.8 27B with DFlash2, port 8090. Slot 2 baseline:
  Gemma 4 26B, port 8091, PID `3042628`. Ollama stayed running separately.

| Case | Result |
| --- | --- |
| SM-01–04 | Pass. Build and table checks passed; `show config` also honored custom ports and redacted both credential flag forms in a private fixture. Catalogs and configuration validation passed; validation stated that vLLM and Strata memory fit is not estimated. Dry-run and refusal cases left the live services and configuration unchanged. |
| SM-05–06 | Pass. The installed binary switched slot 1 from llama-server to native vLLM to Strata and back to llama-server without `--force`. Each provider showed the expected healthy profile, passed GSM8K 1/1, and returned TTFT and generation throughput. vLLM prompt throughput was displayed as unavailable. |
| SM-07 | Pass. List, show latest, and compare opened the recorded artifacts. Compare requires run names, not absolute directories. |
| SM-08 | Pass. The deliberate vLLM startup failure returned nonzero, and Auriga recovered an enabled, healthy Qwen service. |
| SM-09 | Pass. The one-combination sweep produced a complete JSON report with measured TTFT and generation rate and restored Qwen. The live YAML was byte-identical to the backup and slot 2 kept its PID. |
| SM-10 | Pass after both the cross-provider sequence and the daemon test. The original unit files and enabled state, both health endpoints, the slot 2 PID, and the live YAML matched their baseline checks. |
| SM-11 | **Fail in `profile setup --dry-run`** when the asset is missing. Create/delete, sync/ensure, selective prune of fixture files, invalid YAML refusal, and the already-present setup path passed. Ollama creation was exercised as a dry run. |
| SM-12 | Pass. A loopback dataset was installed and reported ready in an isolated registry. Sweep init produced valid YAML, and Zsh completion emitted a nonempty script. |
| SM-13 | Pass. SIGINT stopped the 12-problem benchmark after **3 successes**. `latest` pointed at the interrupted run, and the three per-problem records survived; no `summary.json` was published. Resume skipped those three with identical metadata and saved one additional success before the second SIGINT. |
| SM-14 | Pass. Named stop released slot 1; `profile serve --daemon` brought Qwen back with `pid-file` ownership. Test cleanup then restored the original enabled systemd service. |

The initial shell assertions for table rows, inactive-profile errors, and
comparison arguments were too strict or used the wrong argument form. The
recorded rows and errors were rechecked with ANSI/whitespace normalization, and
comparison was rerun with the supported run names. The table above reflects
those corrected checks.

Coverage was one model per managed backend. Container vLLM, reboot persistence,
Ollama model import, and downloading full model weights were outside this run.

### Findings

- `profile setup --dry-run` with an absent model panics after the simulated
  download. It dereferences the result of a failed `os.Stat` in
  `internal/cli/profile/setup.go:164`. The private configuration remained
  unchanged. Reproduce with `--yes --dry-run profile setup setup-preview
  --repo unsloth/Qwen3.8-27B-GGUF --quant Q4_K_XL` and a private
  `--config` pointing at an empty GGUF directory.
- `sweep run --help` still describes editing and restoring the YAML. The tested
  sweep applied overrides without changing the live file.
- Qwen's DFlash2 drafter still reports the previously known same-size
  SHA256 mismatch with the upstream artifact. The benchmark and performance
  checks passed with the installed revision.

### Follow-up checks

- The installed build ran `profile sync --name qwen3.8-27b-dflash2-q4`
  successfully. It verified the model and projector, reported the DFlash2
  SHA256 mismatch, and downloaded nothing. The live YAML was byte-identical.
  The summary's `0 warnings` counts profile outcomes; it did not include the
  per-file warning. Evidence: `live-profile-sync.log` in the live run directory.
- A local fix for the setup panic returns after rendering the dry-run preview,
  before any asset or profile writes. The regression test covers both missing
  and existing GGUFs. An isolated build on Auriga repeated the missing-GGUF
  case without `--yes`, returned successfully, left the weights directory
  empty, and preserved the YAML byte for byte. Evidence:
  `~/infra/services/auriga-smoke-setup-fix.Z6IZzj/`. The installed build
  remained `6eb4323`.

## Installed CLI flag inventory: 2026-12-03

The inventory was extracted from the installed `6eb4323` binary by invoking
`--help` on the root and recursively on its public command tree. The inherited
`--help` flag is listed once below. The same-named flags on different commands
are separate entries: **54 non-help flag bindings across 31 functional leaf
commands**, plus the built-in `help` command. Evidence:
`~/infra/services/auriga-smoke-flags-2026-12-03.46V72D/`
(`flags.tsv`, command output, fixtures, and reports).

| Command | Flags exercised | Evidence and scope |
| --- | --- | --- |
| Root / `help` | `--config`, `--dry-run`, `--help` / `-h`, `--verbose` / `-v`, `--yes` / `-y` | Explicit config, invalid YAML refusal, no-write previews, help output, subprocess debug logging, non-interactive mutation of fixtures. |
| `version` | None | Installed commit and binary checksum recorded. `--version` is not a public flag. |
| `ps` | `--watch` | Two refreshes at the requested interval, then clean exit on SIGINT. The one-shot command also checked actual healthy slots. |
| `profile create` | `--repo`, `--model`, `--vision`, `--dflash`, `--type`, `--port` | Explicit model and automatic Hugging Face model selection; projector and drafter discovery used appropriate repos. Checked the resulting type, port, and asset fields in isolated YAML. |
| `profile setup` | `--repo`, `--vision`, `--dflash`, `--quant`, `--type`, `--port` | Installed binary registered profiles against already-present sparse fixtures; checked projector, drafter, type, and port. A separate setup downloaded the real 1.2 MB Stories260K GGUF. Missing assets with root `--dry-run` still fail on installed `6eb4323`; the fixed candidate passed. |
| `profile serve` | `--daemon` / `-d`, `--slot`, `--ctx-size` | Started a real Qwen daemon with an 8192-token context. Foreground serving also became healthy and shut down on SIGINT. The short alias was used against an unmanaged listener and refused the occupied port. |
| `profile switch` | `--slot`, `--ctx-size`, `--persistent`, `--force` | Cross-provider replacement and rollback; a live same-profile restart succeeded with `--force`, and that flag did not override the unmanaged-listener refusal. |
| `profile stop`, `delete`, `list`, `validate` | None | Verified named live stop, private YAML delete, configured metadata, and validation. No-argument stop shut down Qwen in the selected fixture's slot and left the out-of-scope live service and unmanaged listeners intact. |
| `profile sync` | `--name` | Named Qwen sync, bulk sync of a private fixture, and a real download of the missing Stories260K GGUF into a second private directory. The downloaded file was verified and byte-identical to the setup copy. |
| `profile prune` | `--dry-run` | Live preview; deleted only an orphan fixture during an isolated write test. |
| `model list`, `ensure`, `prune` | `--backend` on all three, `--profile` on `ensure` | `ollama`, `llama-server`, and `all` selectors exercised across all three commands. Named ensure used a private profile. An isolated real Ollama daemon confirmed both imported models were present and that prune removed them. |
| `model create` | `--name`, `--gguf`, `--modelfile` | Imported both a real small GGUF and a Modelfile derived from that model into an isolated Ollama daemon; verified both catalog entries. |
| `benchmark download` | `--url`, `--description`, `--language`, `--format`, `--runner`, `--compressed` | Downloaded a gzip JSONL fixture over loopback, verified decompression and all manifest fields in a private suite registry. |
| `benchmark run` | `--profile`, `--slot`, `--suite`, `--timeout`, `--temperature`, `--resume`, `--retry-failed` | Real backend benchmarks, selection by name and slot, SIGINT/resume, and explicit temperature/timeout. Resume alone skipped a deliberately failed item; explicit retry reran it and passed with the corrected fixture. |
| `benchmark suites`, `list`, `show`, `compare` | None | Registry, saved summaries, `latest`, and comparison by run name. |
| `show config` | None | Live output and custom slots/credential redaction using synthetic config. |
| `show perf` | `--ppl` | Measured real Qwen throughput; with an empty private cache, the flag invoked the configured perplexity subprocess, displayed its fixture result, and cached it. |
| `sweep init`, `validate`, `run` | `--config` on `validate` and `run`; `--format` on `run` | YAML template generation, explicit sweep input, and JSON/CSV result checks. |
| `completion bash`, `fish`, `powershell`, `zsh` | `--no-descriptions` on each | Both forms emitted different nonempty scripts; Bash and Zsh also passed syntax checks. |

This is CLI smoke coverage, not exhaustive coverage of every argument
combination and backend. Generation from the three sampled native backends is
live. The download checks cover a small real model; large production downloads,
actual perplexity computation, container vLLM recovery, and reboot persistence
are not qualified by these tests.

The isolated Ollama run also exposed a failure mode: `OLLAMA_HOST=host:port`
worked for the Ollama CLI but not for Auriga's HTTP lookup. `model ensure`
attempted to pull already-present models, reported failures, and exited zero.
An explicit `http://host:port` worked in the same fixture. Keep that failure
distinct from the successful flag coverage with an explicit URL.
