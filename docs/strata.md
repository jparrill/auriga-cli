# Edge0 Strata backend

Auriga manages the qualified **Edge0-AI/Edge0 `edge0-strata` wrapper**, not
stock Strata or the historical installation script. This integration expects
an existing local, complete 120B or 145B pack and a separately qualified
engine, Python environment, CPU vision executable, and isolated ROCm SDK.
It does not install or remove system ROCm packages.

## Configuration

Add these entries to the existing Auriga configuration. Paths below are
examples; use the actual qualified installation.

```yaml
strata:
  python: /data/infra/services/strata/venv/bin/python
  server: /data/infra/services/strata/source/serve/server.py

profiles:
  edge0-120b-strata:
    backend: strata
    type: moe
    repo: Edge0/Edge0-120B-q3k
    model_dir: /data/infra/ai/models/strata/edge0-120b-q3k
    ctx_size: 262144
    runtime_config: /data/infra/services/strata/120b/config.json
    api_key_file: /data/infra/services/strata/api-key
    inventory_file: /data/infra/services/strata/120b/inventory.json
```

`profile list` shows the pack's `repo` and the native engine from
`runtime_config.exe` in `BIN`, not the Python wrapper or a llama-server override.
The repository is descriptive metadata; Strata sync still verifies local files
without downloading them.

The 120B pack advertises a 262144-token (256K) context in its README and
`model.json`. Its published launch template uses `--max-context 131072`;
that is a launch default, not the model limit. The qualification results below
used 131072, so sustained inference and quality at 262144 remain unqualified.

`runtime_config` is the operator-qualified JSON wrapper configuration, **not**
the pack's published `model.json`. It must contain `model_name`, an explicit
private `host` (including Tailscale addresses), matching `cwd`, native `exe`,
and `args`. Preserve the qualified `env`, `lib_dirs`, `vision`, MTP files,
memory budgets, and concurrency settings there. The API key is loaded from
`api_key_file`, which must be nonempty and inaccessible to group/other users
(`chmod 600`). Never put keys in command-line arguments.

The qualified policy uses `--kv q4_0 --prefill auto --pool-workers 15 --spec 4
--spec-min-p 0.75 --max-context 131072`, `parallel: 1`,
`STRATA_IO_PREFETCH=0`, CPU vision, and no parked-conversation cache.
Keep the 120B Q4 or 145B Q8 latent dense table and the qualified memory
budgets: 12,000 GPU expert slots, 12 GiB resident host experts, 8 GiB GPU
reserve, and 32,768 resident KV cells. Auriga preserves these settings; it
does not derive them from GGUF estimates.

The inventory is generated from **all files of a pinned full Hugging Face
snapshot**, with the exact revision and expected byte counts:

```json
{
  "revision": "1111111111111111111111111111111111111111",
  "files": {
    "model.json": 1234,
    "dense.bin": 123456789
  }
}
```

The example is intentionally incomplete: populate it from the pinned
repository API inventory, not from whatever files happen to exist locally.
Auriga checks every listed file offline before starting and rejects missing
or truncated files. Sizes are not cryptographic integrity checks.
Model, MTP, latent-table, tokenizer, and configured vision dependencies are
also checked. Keep the pack immutable.

## Operations

```bash
auriga profile validate
auriga profile sync --name edge0-120b-strata   # verify only; no downloads
auriga model ensure --profile edge0-120b-strata
auriga profile serve edge0-120b-strata --slot 2 --daemon
auriga ps
auriga show config
auriga show perf edge0-120b-strata
auriga benchmark run --profile edge0-120b-strata --suite gsm8k
auriga profile switch edge0-145b-strata --slot 2
auriga profile stop edge0-145b-strata
```

Strata uses the same required `--slot 1|2` as llama-server and vLLM.
The selected slot supplies its configured port (8090/8091 by default), overriding
the qualified JSON's port without modifying that file. Without a launch slot,
profile inspection uses an optional profile port or the type-derived slot
(MoE uses slot 2). No separate Strata production port is needed. Do not run
memory-heavy backends together unless their combined memory has been
qualified. Stop the competing backend explicitly first, or replace it with
`auriga profile switch <profile> --slot <1|2> --force`.

Select a free slot: if Gemma already occupies slot 2, start Strata with
`--slot 1` instead. The MoE default does not reserve slot 2.

`switch --force` stops only Auriga's service, recorded daemon, or named vLLM
container on the selected slot, including when changing backends. It verifies
the replacement files first and aborts if stopping fails or the port remains
occupied. It does not kill unrelated listeners or touch the other slot.
Confirmation is still required unless `--yes` is supplied. Cross-backend
switches do not automatically restore the previous backend if startup fails.
Existing boot enablement is not changed for stopped competing services.

Every launch uses `auriga-strata-<port>.service` in a dedicated systemd user
cgroup, with `MemoryMax=70G`, no swap, and all engine/vision children stopped
together. `profile switch --persistent` enables startup at login/boot (subject to user
lingering); daemon/foreground launches do not enable it. Foreground mode
stops on SIGINT/SIGTERM and reports unexpected service exit.

Runtime JSON and rollback snapshots are private files under
`~/.local/state/auriga/strata/`; the systemd unit contains paths, never the API
key. Readiness requires a loaded `/health` and authenticated `/v1/models`
with matching model identity. Startup has a five-minute deadline. A failed
Strata-to-Strata switch attempts to restore the previous saved launch and persistence
mode, independent of edited profile defaults; failures are reported rather
than silently hidden. An occupied unmanaged port is never adopted or killed.
With `--force`, a managed Strata service without usable rollback state can
still be replaced, but cannot be restored automatically.

```bash
journalctl --user -u auriga-strata-8091.service
systemctl --user status auriga-strata-8091.service
```

Benchmarks and performance probes use the served model ID and authentication.
Warmup failures abort benchmarks; result metadata records the backend and
resume rejects incompatible model/backend results. TTFT measures the first
nonempty streamed content delta, not response headers or role-only events.
Perplexity is not supported for Strata packs.

## Live qualification (2026-12-01)

A reversible Auriga matrix passed on the actual server:

| Backend | Profile | Checks |
|---|---|---|
| Strata | Edge0 120B Q3_K | Serve, discovery, performance, arithmetic benchmark, stop |
| llama-server | Qwen3.8 27B Q4 | Serve on slot 1 / 65,536 context, discovery, performance, arithmetic benchmark, stop |
| vLLM | Gemma4 26B | Serve on slot 2 / 4,096 context, discovery, performance, arithmetic benchmark |

Strata also passed 120B → 145B → 120B switches and rollback after a deliberately
failed replacement launch. The benchmark used one arithmetic problem, temperature
zero, a 512-token budget, and a 120-second generation deadline. An earlier
128-token run truncated llama-server's final answer marker; this was a test-budget
failure, not a launch or HTTP failure.

After the final error-reporting and private-state permission fixes, the latest
candidate passed a targeted managed-Strata launch, benchmark, authenticated tools,
and CPU vision check. Tool arguments selected Madrid; vision identified the red
shape on the left and blue shape on the right. Draft counters reported 12/16
accepted tool-call tokens and 14/14 accepted vision tokens: MTP was active, but no
speedup comparison was performed.

Both test runs restored the original 120B validation service and the llama-server
service on 8091, leaving 8090 inactive. The default configuration was unchanged;
tests used a private integration configuration. Authenticated Mac-to-Tailscale
model discovery and SSE passed after restoration; unauthenticated discovery
returned 401. The candidate Auriga binary remains installed for further testing.

### Published deployment and expanded smoke

Commit `8d7956a` was pushed to `main` and built on Auriga with `make install`
from a separate clean deployment checkout. The existing dirty checkout was
preserved. All seven profiles passed serve, `ps`, explicit-profile `show perf`,
three arithmetic problems, and completed SSE streaming:

| Profile | Context | TTFT | No-think generation median (min–max), tok/s |
|---|---:|---:|---:|
| Edge0 120B Q3_K / Strata | 131,072 | 883 ms | 32.3 (28.7–33.8) |
| Edge0 145B Q3_K / Strata | 131,072 | 1,272 ms | 26.0 (25.4–28.4) |
| Qwen3.8 27B Q4 / llama-server | 65,536 | 468 ms | 20.0 (18.6–23.5) |
| Qwen3.8 27B Q8 / llama-server | 65,536 | 710 ms | 12.4 (11.4–12.5) |
| Gemma4 12B vision / llama-server | 65,536 | 178 ms | 54.5 (52.9–56.3) |
| Gemma4 26B Q8 / llama-server | 131,072 | 114 ms | 56.8 (52.9–58.4) |
| Gemma4 26B / native vLLM | 4,096 | 71 ms | 39.7 (39.5–39.7) |

The expanded benchmark passed **21/21** problems with temperature zero,
1,024 max tokens, one attempt, and a 120-second generation deadline. Managed
Strata 120B also passed authentication rejection, structured tools, CPU vision,
and preserved MTP configuration; failed-start rollback and both size switches
passed again. The Gemma12 vision profile was tested for text, not image input.

Performance uses five measured samples after warmup. These are short-prompt
observations, not a controlled quality or backend comparison; vLLM generation
uses completion tokens divided by total request wall time when native timing
fields are unavailable. Inspection found two display defects: vLLM was
unconditionally labeled `container`, and unavailable prompt timing appeared as
`0.0 tok/s`. The display now uses `vllm` and `-`, respectively.

Private evidence is under
`~/infra/services/ROCm/validation/10.2.0/auriga-integration/smoke-8d7956a/`.
The installed deployment binary SHA256 was
`776fa1467ed10c862b087e6b093fd81371ceb59f9d77019ad316dd15cdd2cd88`.
After the run, the default config was byte-identical, original Strata 120B and
llama-server 8091 services were active and healthy, and 8090 plus managed Strata
8094 were inactive.

These are bounded integration checks, not long-context, sustained-load,
concurrency, reboot, or model-quality qualification.

## Deferred operations

Pack download, profile create/setup, parameter sweeps, and Home Assistant
integration are deferred. `sync` verifies existing files only; pruning never
deletes files inside configured Strata packs, including GGUF symlinks.

Engine updates belong to the external scripts under `~/.customized/scripts/`.
Select the latest published stable GitHub release, inspect upstream first,
qualify a candidate, and activate only after validation; do not track moving
`main`. Global Fedora ROCm migration/removal requires separate approval.
