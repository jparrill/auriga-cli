<p align="center">
  <img src="assets/logo.svg" alt="AURIGA" width="600"/>
</p>

<p align="center">
  <strong>AI server management CLI for local LLM inference on AMD Strix Halo</strong>
</p>

<p align="center">
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go" alt="Go"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-green?style=flat-square" alt="License"></a>
</p>

---

## What

`auriga` is a unified CLI for managing LLM models, benchmarks, and development workflows on a local AI server (Framework Desktop, AMD Ryzen AI Max+ 395 + Radeon 8060S iGPU, 128 GiB RAM of which 125.07 GiB usable, Fedora 44).

It consolidates model management (Ollama + llama-server), vision-enabled inference (multimodal projectors), and meta-benchmarks into a single binary.

## Install

```bash
# Build from source
make build

# Install to ~/bin/
make install

# Cross-compile for Linux (auriga server) and deploy
make deploy
```

## Commands

```
auriga version                                    # Build info
auriga model list [--backend ollama|llama-server]  # List installed models + GGUFs
auriga model ensure [--backend ...]               # Download missing models
auriga model create --name X [--gguf|--modelfile]  # Create Ollama model from GGUF/Modelfile
auriga model prune                                # Interactive model cleanup (all backends)
auriga profile list                               # List configured profiles with port, spec, and executable
auriga profile create <name> --repo X [--dflash]  # Create profile from HuggingFace repo
auriga profile setup <name> --repo X [--dflash]   # Resolve + download + create profile
auriga profile sync [PROFILE] [--force]           # Download missing GGUF/mmproj/drafters
auriga profile prune [--dry-run]                  # Delete orphaned model files
auriga profile serve <name> --slot N [--daemon]   # Start a profile in an empty slot
auriga profile switch <name> --slot N [--persistent] # Switch to a different profile
auriga profile stop [name]                        # Stop verified Auriga-managed instances
auriga profile validate                           # Validate configs vs model caps + GTT memory
auriga benchmark list [--failed]                  # List meta-benchmark results
auriga benchmark compare <run-A> <run-B>          # Compare benchmark runs
```

## Configuration

Config file: `~/.config/auriga/config.yaml`

```yaml
ollama:
  host: http://localhost:11434

llama_server:
  host: http://localhost:8090
  bin: ~/infra/bin/llama-server
  gguf_dir: ~/infra/ai/models/gguf
  mmproj_dir: ~/infra/ai/models/mmproj
  quant: Q4_K_M
  slot_1_port: 8090
  slot_2_port: 8091
  ctx_size: 131072          # global default, overridden per-profile

  reasoning_budget: 4096

profiles:
  qwen3.6-27b:
    type: dense
    ctx_size: 65536           # dense: conserve memory for MoE on other port
    repo: unsloth/Qwen3.6-27B-MTP-GGUF
    model: Qwen3.6-27B-Q8_0.gguf
    mmproj: mmproj-BF16.gguf
    flags: [--jinja, --cache-type-k, q8_0, --cache-type-v, q8_0,
            --spec-type, draft-mtp, --spec-draft-n-max, "2"]
  qwen3.6-vision:
    type: moe
    ctx_size: 262144          # Qwen3.6 MoE supports 262K, fits in dual
    repo: unsloth/Qwen3.6-35B-A3B-MTP-GGUF
    model: Qwen3.6-35B-A3B-Q8_0.gguf
    mmproj: mmproj-BF16.gguf
    flags: [--jinja, --cache-type-k, q8_0, --cache-type-v, q8_0,
            --spec-type, draft-mtp, --spec-draft-n-max, "2"]
  gemma4-12b-vision:
    type: dense
    ctx_size: 65536
    repo: unsloth/gemma-4-12b-it-GGUF
    model: gemma-4-12b-it-Q8_0.gguf
    mmproj: mmproj-BF16.gguf
    mtp_drafter: mtp-gemma-4-12b-it.gguf
    flags: [--spec-type, draft-mtp, --spec-draft-n-max, "2"]
  muse-glimmer-30b:
    type: dense
    ctx_size: 65536
    repo: meta-models/Muse-Glimmer-30B-GGUF
    model: muse-glimmer-30B-kquant-17gb.gguf
    mmproj: mmproj-kquant.gguf
    dflash: dflash-kquant.gguf
    flags: [--jinja, --cache-type-k, q8_0, --cache-type-v, q8_0,
            --batch-size, "2048", --ubatch-size, "512", --threads, "16"]

benchmark:
  results_dir: ~/Projects/auriga-lab/results

```

### Environment Variables

Compatible with the Python scripts `.envrc` — same env vars work:

| Variable | Config key | Default |
|----------|-----------|---------|
| `OLLAMA_HOST` | `ollama.host` | `http://localhost:11434` |
| `OLLAMA_MODELS` | `ollama.models` | — |
| `LLAMA_SERVER_HOST` | `llama_server.host` | `http://localhost:8090` |
| `LLAMA_SERVER_BIN` | `llama_server.bin` | `~/infra/bin/llama-server` |
| `LLAMA_SERVER_GGUF_DIR` | `llama_server.gguf_dir` | `~/infra/ai/models/gguf` |
| `LLAMA_SERVER_QUANT` | `llama_server.quant` | `Q4_K_M` |
| `BENCH_RESULTS_DIR` | `benchmark.results_dir` | `~/Projects/auriga-lab/results` |
| `BENCH_MAX_TOKENS` | `benchmark.max_tokens` | `32768` |
| `BENCH_MAX_RETRIES` | `benchmark.max_retries` | `5` |
| `BENCH_GEN_TIMEOUT` | `benchmark.gen_timeout` | `900` |

Precedence: CLI flag > env var > config file > default.

## Benchmark Comparison

Compare two benchmark runs with:

```bash
auriga benchmark compare <run-A> <run-B>
```

Results are matched by benchmark suite, task, and backend, so the same task is
shown once even when runs use different models. The comparison displays:

- `BENCHMARK` — benchmark suite name.
- `TASK` — individual benchmark task.
- Profile result columns — pass/fail status and elapsed time for each profile.
- `WINNER` — profile with better correctness; when correctness ties, the faster profile wins.
- Winner delta — time difference from winner perspective. Negative means winner used less time; positive means it won on correctness despite taking longer.

Elapsed time uses compact units: `15s`, `2m15s`, or `2h54m`.

Summary output aligns pass rate, passed count, total time, and deltas:

```text
Summary
  PROFILE                 PASS RATE       PASSED        TIME
  qwen3.8-27b-q4              95.1%    156/164       2h54m
  qwen3.8-flash-next-q4       98.8%    162/164      10h25m
  DELTA                       +3.7pp       +6/0       +7h31m

  Improved: 8  Regressed: 2  Compared: 164 tasks
```

## Multi-Instance (Dense + MoE)

Auriga supports running a dense and MoE model simultaneously on separate ports. MoE models MUST NOT run on the same port as dense models.

```bash
# Start dense model on port 8090
auriga profile serve qwen3.6-27b --slot 1 --daemon

# Start MoE model on port 8091
auriga profile serve qwen3.6-vision --slot 1 --daemon

# Check both instances
auriga ps

# Stop specific profile
auriga profile stop qwen3.6-27b

# Stop all instances
auriga profile stop
```

Model type is auto-detected from the model name (`-A3B`, `-A4B` patterns indicate MoE) or can be set explicitly with `--type` or the `type:` field in config.

Port selection for `profile serve` and `profile switch` comes from required `--slot`, using `slot_1_port` or `slot_2_port`.

## Vision Support

Auriga supports multimodal inference via llama-server with `--mmproj` projectors:

```bash
# Start with vision profile
auriga profile serve qwen3.6-vision --slot 1

# Use with OpenCode or other clients
LLAMA_SERVER_HOST=http://localhost:8090 opencode
```

## Speculative Decoding

Auriga profiles support three types of speculative decoding for faster inference on Strix Halo:

```yaml
# Built-in MTP (model includes draft heads) — ~2x speedup
flags: [--spec-type, draft-mtp, --spec-draft-n-max, "2"]

# External MTP drafter (separate GGUF)
mtp_drafter: mtp-gemma-4-12b-it.gguf
mtp_drafter_repo: unsloth/gemma-4-12b-it-GGUF  # for sync
flags: [--spec-type, draft-mtp, --spec-draft-n-max, "2"]

# DFlash drafter (Muse Glimmer)
dflash: dflash-kquant.gguf
dflash_repo: meta-models/Muse-Glimmer-30B-GGUF  # optional, falls back to repo
```

The `--model-draft` flag is auto-injected at serve/switch time when `mtp_drafter` or `dflash` is configured and the file exists on disk.

### Auto-Discovery

DFlash drafters can be auto-discovered from HuggingFace repos:

```bash
# Create profile with dflash auto-discovery
auriga profile create muse-glimmer --repo meta-models/Muse-Glimmer-30B-GGUF --vision --dflash

# Full setup (resolve + download + configure) with dflash
auriga profile setup muse-glimmer --repo meta-models/Muse-Glimmer-30B-GGUF --vision --dflash
```

### SPEC Column

`profile list`, `profile validate`, and `ps` show a SPEC column indicating speculative decoding type:
- `mtp` — built-in MTP heads, external MTP drafter, or `--spec-type draft-mtp` in flags
- `dflash` — DFlash drafter configured
- `-` — no speculative decoding

For running instances, `ps` reports observed settings rather than the desired
profile. The **Instance details** panel shows the vision projector, the
speculative decoding mode and drafter, and the LoRA adapters. For llama-server
it reads the projector and drafter from the running process, and the LoRA IDs
and default scales from `/lora-adapters`. A default scale of `0` means the LoRA
is loaded but not applied by default. If the endpoint is unavailable, adapters
found in the launch arguments are marked unverified. `none` is a confirmed
empty LoRA list; `-` means the runtime did not provide the detail.

MTP + vision (mmproj) works on llama-server b9601+: text turns get MTP acceleration, vision turns auto-fallback.

## Inference slots

`profile list` shows the configured port and effective launcher. If no port is
configured, dense profiles prefer auriga-prime (slot 1) and MoE profiles prefer
auriga-lite (slot 2). The explicit `--slot` selects where to launch; an explicit
profile port must match. A legacy port outside both slots remains visible for
inspection. `ps` shows the actual port and observed context, KV cache, vision,
and speculative decoding.

`profile switch` can replace an Auriga-managed instance regardless of provider.
It validates the replacement and prepares recovery before stopping the
occupant. `--force` is accepted for compatibility and does not permit stopping
an external instance. `profile stop <name>` targets the verified running profile.

## Profile Sync Verification

`profile sync` resumes incomplete model files, split shards, projectors, and
drafters, then checks the downloaded size and upstream SHA256 when available.
If verification fails, sync exits with an error and moves the invalid download
to a sibling `.invalid-*` file for inspection. Run sync again for a fresh download;
an old local revision cannot necessarily be resumed against updated upstream weights.
After verification, interactive sync lists files with a confirmed SHA256 mismatch
and asks once whether to replace them. Use `--force` to approve those replacements
without a prompt; non-interactive sync without `--force` reports the warnings.
`--name PROFILE` is also supported.

Sync stages and verifies the replacements before restarting any affected
managed `llama-server` instances. It changes only the mismatched files and keeps
the previous files as backups. If it cannot verify an active consumer's ownership,
it refuses the replacement. `--dry-run` previews the changes without downloading
replacements or restarting instances.

For native `llama-server` profiles, sync verifies that local Jinja files
configured with `--chat-template-file` are readable and non-empty. Correct a
missing path in the profile configuration; the template must be provisioned
locally. `serve` and `switch` also check the template before starting an instance.

### LoRA adapters

Add one `lora` file relative to `llama_server.gguf_dir` on a native
`llama-server` profile. Set `lora_repo` to the adapter's Hugging Face model
repository, or omit it for an already provisioned local file. For example,
with a compatible Qwen3.8-27B base GGUF:

```yaml
lora: Qwen3.8-27B-opencode-lora-F16.gguf
lora_repo: harness-hub/Qwen3.8-27B-opencode-adapted-GGUF
```

`auriga profile sync --name <profile>` (or `auriga model ensure --profile
<profile>`) verifies the adapter's size and SHA-256 and publishes it only
after verification. It refuses to overwrite a different existing file.
`profile validate` checks the local file and includes its size in the memory
estimate. `profile serve` and `profile switch` check the asset before launch
and require it to appear in `/lora-adapters` before reporting readiness.
An adapter with `lora_repo` configured is checked against Hugging Face again
before launch; omit `lora_repo` for offline use with a preverified file.

Auriga passes `--lora` for the configured file. Add
`--lora-init-without-apply` to `flags` to load it at scale zero for
per-request selection. Existing raw `--lora` and `--lora-scaled` flags still
work on profiles without the managed `lora` field.

## Profile Cleanup

```bash
# Preview orphaned files (not referenced by any profile)
auriga profile prune --dry-run

# Delete orphaned files
auriga profile prune
```

Scans `gguf_dir` and `mmproj_dir` for orphaned `.gguf` files. Configured or
active references protect model weights, projectors, drafters, and LoRA adapters.

## Hardware

Designed for AMD Ryzen AI Max+ 395 (Radeon 8060S iGPU, gfx1151, 40 CU) with 128 GiB LPDDR5-8000 (125.07 GiB usable, 105.5 GiB GTT) and configured or dynamically detected GTT capacity. With MTP enabled: dense Q8 models at ~30-44 tok/s, MoE models at ~50-90 tok/s.

Measured hardware details: [docs/server-hardware.md](docs/server-hardware.md).

## License

MIT
