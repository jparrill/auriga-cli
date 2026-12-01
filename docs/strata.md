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
    model_dir: /data/infra/ai/models/strata/edge0-120b-q3k
    port: 8094
    ctx_size: 131072
    runtime_config: /data/infra/services/strata/120b/config.json
    api_key_file: /data/infra/services/strata/api-key
    inventory_file: /data/infra/services/strata/120b/inventory.json
```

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
auriga profile serve edge0-120b-strata --daemon
auriga ps
auriga show config
auriga show perf edge0-120b-strata
auriga benchmark run --profile edge0-120b-strata --suite gsm8k
auriga profile switch edge0-145b-strata
auriga profile stop edge0-145b-strata
```

Strata requires an explicit profile port and does not accept `--slot`.
Existing llama-server and vLLM slot selection remains unchanged. Do not run
memory-heavy backends together unless their combined memory has been
qualified. Stop the competing backend explicitly first.

Every launch uses `auriga-strata-<port>.service` in a dedicated systemd user
cgroup, with `MemoryMax=70G`, no swap, and all engine/vision children stopped
together. `profile switch --persistent` enables startup at login/boot (subject to user
lingering); daemon/foreground launches do not enable it. Foreground mode
stops on SIGINT/SIGTERM and reports unexpected service exit.

Runtime JSON and rollback snapshots are private files under
`~/.local/state/auriga/strata/`; the systemd unit contains paths, never the API
key. Readiness requires a loaded `/health` and authenticated `/v1/models`
with matching model identity. Startup has a five-minute deadline. A failed
switch attempts to restore the previous effective launch and persistence
mode, independent of edited profile defaults; failures are reported rather
than silently hidden. An occupied unmanaged port is never adopted or killed.

```bash
journalctl --user -u auriga-strata-8094.service
systemctl --user status auriga-strata-8094.service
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
