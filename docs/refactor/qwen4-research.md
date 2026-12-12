# Qwen4-35B-A3B vision on Auriga

Snapshot: 2026-12-04. HF byte counts come from revision-pinned Hub manifests; the GGUF pairs were also checked against Hub file metadata.

**Start with OpenUncensored Q4_K_M for the requested abliterated deployment.** Its checkpoint, matching vision projector and optional draft are single files with distinct names that Auriga can sync and verify. Compare against its Q8_0 if the dual-slot memory budget allows. Unsloth `UD-Q4_K_XL` is the stock-weight alternative; its nested GGUF shards need separate handling. Start with llama-server; the release-day vLLM AMD recipe targets MI350X/MI355X.

## Files available

[Qwen's card][qwen] and [config][config] identify `Qwen4MoeForConditionalGeneration` (`qwen4_moe`), with vision, 35B total/3B active language parameters **plus** 20B n-gram embeddings (Engram/PLE) and a 2B MTP module. Its native 1,048,576-token limit is not a startup target for a shared-memory desktop. All sizes below are bytes; GGUF totals include the projector and exclude optional external drafts.

| Published revision | Target weights | Vision projector | Total |
|---|---|---|---:|
| [Unsloth `85a51187`][unsloth-tree] `UD-Q4_K_XL` | `UD-Q4_K_XL/Qwen4-35B-A3B-UD-Q4_K_XL-00001-of-00002.gguf` (24,719,106,144) and `-00002-of-00002.gguf` (11,520,258,240) | `mmproj-BF16.gguf` (902,822,144) | 37,142,186,528 (34.59 GiB) |
| [Unsloth `85a51187`][unsloth-tree] `Q8_0` | `Q8_0/Qwen4-35B-A3B-Q8_0-00001-of-00002.gguf` (38,232,743,776) and `-00002-of-00002.gguf` (21,760,487,616) | Same | 60,896,053,536 (56.71 GiB) |
| [OpenUncensored `81a0b3d8`][openuncensored] `Q4_K_M` | `Qwen4-35B-A3B-Uncensored-Q4_K_M.gguf` (36,007,915,296) | `mmproj-Qwen4-35B-A3B-Uncensored-BF16.gguf` (902,822,528) | 36,910,737,824 (34.38 GiB) |
| [OpenUncensored `81a0b3d8`][openuncensored] `Q6_K` | `Qwen4-35B-A3B-Uncensored-Q6_K.gguf` (51,009,596,992) | Same | 51,912,419,520 (48.35 GiB) |
| [OpenUncensored `81a0b3d8`][openuncensored] `Q8_0` | `Qwen4-35B-A3B-Uncensored-Q8_0.gguf` (59,402,710,592) | Same | 60,305,533,120 (56.16 GiB) |
| [Abiray `f9ebb3e9`][abiray-tree], abliterated Q4 | `Qwen4-35B-A3B-Uncensored-i1-Q4_K_M.gguf` (36,010,059,616) | `mmproj-Qwen4-35B-A3B-Uncensored-BF16.gguf` (902,822,656) | 36,912,882,272 (34.38 GiB) |
| [miaomiao1233 `d71f65df`][miaomiao-tree], abliterated Q8 | `Qwen4-35B-A3B-Q8_0.gguf` (59,402,710,432) | `mmproj-Qwen4-35B-A3B-BF16.gguf` (902,822,368) | 60,305,532,800 (56.16 GiB) |
| [ggml-org `13973011`][ggml-tree], stock Q8 control | `Qwen4-35B-A3B-Q8_0.gguf` (59,402,710,432) | `mmproj-Qwen4-35B-A3B-BF16.gguf` (902,822,368) | 60,305,532,800 (56.16 GiB) |

- Provision both Unsloth shards by pinned revision, keep them together with their original filenames, and pass shard `00001` to `-m`. The last shard is the Engram. Auriga's [sync][sync] constructs the split filenames, but its [HF client][hf-client] lists the repository root without recursion; it cannot discover or strictly verify these nested files. Stock ggml-org and abliterated miaomiao1233 have identical filenames and sizes but different target hashes. Use distinct directories; their projector and both MTP drafts have identical hashes.
- [Unsloth][unsloth-guide] and [Abiray][abiray-card] document embedded MTP. Unsloth also lists a separate `MTP/mtp-Qwen4-35B-A3B-Q8_0.gguf` (2,006,805,984 bytes), which its documented embedded-MTP launch does not need. ggml-org and [miaomiao1233][miaomiao-card] publish external `mtp-Qwen4-35B-A3B-Q4_K_M.gguf` (1,288,913,120 bytes) and `mtp-Qwen4-35B-A3B-Q8_0.gguf` (2,018,664,448 bytes); use one only when testing MTP on those builds.
- [OpenUncensored][openuncensored] publishes a separate Q8 draft (2,018,664,608 bytes) and says the vision encoder and MTP weights were unchanged by abliteration. Its card reports 70% MMLU for both Q4_K_M and Q8_0 on 300 questions; that is maintainer evidence, not an independent quality test or proof of equivalence at long context.
- [Quat3rnion's GGUF repo][quat-gguf] had no GGUFs or projector; its [BF16 manifest][quat-bf16] had 33 SafeTensors shards totaling 113,646,722,552 bytes. [AtomicChat's preview][atomic] had a 107,287,424-byte LoRA and two standalone mixed Q8/BF16 shards totaling 70,894,162,656 bytes, with no projector in that revision. Image support and editing quality need independent checks even where a projector is present.
- For vLLM, the official [BF16][qwen-tree] and [FP8][fp8-tree] manifests each had 33 SafeTensors shards, totaling 113,646,722,552 and 60,165,780,266 bytes respectively. These include the vision weights; no GGUF projector is used. Even the smaller FP8 checkpoint is about 56 GiB of files before runtime allocations.

## Runtime and first smoke test

**llama-server:** [Qwen4 support landed in #33626][llama-pr] on Dec 3. [Stable `v1.1.0`][llama-stable] predates the merge; the [`v1.1.1` version bump][llama-bump] was merged but the release API still returned 404 at the snapshot. [Build `b12974`][llama-release] contains the merge and publishes Ubuntu x64 ROCm 10.0 and Vulkan archives. For native HIP, build a verified post-merge revision with `-DGGML_HIP=ON -DGPU_TARGETS=gfx1151` against the intended ROCm stack, per the [upstream build guide][llama-build]. Auriga's [hardware audit][auriga-hw] measured 105.5 GiB GTT and working HIP 7.2 PyTorch kernels; the tested 7.0/7.1 wheels detected the GPU but crashed on compute. Those measurements do not certify another llama.cpp/ROCm combination.

**Podman:** the verified `ghcr.io/ggml-org/llama.cpp:server-rocm-b12973` manifest resolves to `sha256:32356e0f98fa0a6112469c791a98973a80ea97c72bc79f672f49bd4673390ad3` and the amd64 image identifies itself as `b12973` (`59b716523`), also post-merge. The [image build][llama-rocm-image] defaults to ROCm **7.2.1** and explicitly targets `gfx1151`; this is distinct from the **10.0** native archive. `server-vulkan-b12973` also resolves if HIP fails. For rootless ROCm, pass `/dev/kfd` and `/dev/dri` with `--group-add=keep-groups` under `crun`; mount both shards and the projector read-only, let the container listen on `0.0.0.0`, publish to the intended host address/port, and match the `--alias` in Auriga's `podman.model_id`. See the [Podman manual][podman] and [Auriga recipe][auriga-podman].

```sh
llama-server -m "$MODEL_SHARD_1" --mmproj "$MMPROJ_BF16" \
  --alias qwen4-35b-a3b --host 127.0.0.1 --port 8091 \
  --gpu-layers all --ctx-size 8192 --parallel 1 \
  --load-mode mmap --lazy-mode on -ot per_layer_token_embd=CPU
```

Use the [documented server API][llama-server] to check `/v1/models`, then run text and an `image_url` request with a small local image encoded as a data URI. Ask about a detail that is only present in the image. Confirm GPU offload and GTT headroom with the other slot active. Then try `--spec-type draft-mtp --spec-draft-n-max 2` and compare both request types again; Unsloth's published speedups are on other hardware. If GPU projector initialization fails, retry with `--no-mmproj-offload` to isolate the vision backend. Lazy Engram reads reduce resident memory; benchmark prefill separately before pinning the setting. The [upstream UMA report][uma-issue] shows auto-fit overestimating available KV space on a Radeon 8060S when Engram is resident (`--lazy-mode off`), so keep context explicit.

**vLLM:** generic [ROCm installation docs][vllm-rocm] list `gfx1151`, but the [model PR][vllm-pr] was still open and the normal stable release was [`v0.34.0`][vllm-stable]. The [Qwen4 recipe][vllm-recipe] directs AMD users to `vllm/vllm-openai-rocm:qwen4`; its [published manifest][vllm-image] was live at `sha256:f0b1907a237ba8c7b62e537297ed8944944cb94c97496500107182318c57ad5a`. The recipe's AMD configurations are for MI350X/MI355X and use AITER/MXFP4; it does not validate those settings on Strix Halo. Neither the pre-existing `Qwen4Exp` class nor successful ROCm device detection proves `qwen4_moe` vision works. The [reference Qwen tokenizer][qwen] also requires `--trust-remote-code` in that recipe, so pin the model and review its tokenizer/processor code before running it. Podman changes packaging and runtime libraries, not kernel coverage.

## Auriga measurements

The existing Gemma4 Q4 service on Vulkan, with MTP and 131,072 context, answered both image fixtures correctly. Median of three single-stream requests per length, each with a fresh prefix and 128 generated tokens:

| Model / runtime | Short TTFT | Short decode | Long TTFT | Long decode |
|---|---:|---:|---:|---:|
| Gemma4 Q4 / native Vulkan + MTP | 0.488 s | 69.71 tok/s | 3.729 s | 54.01 tok/s |
| Qwen4 abliterated Q4 / native ROCm + MTP | 0.755 s | 53.42 tok/s | 5.102 s | 50.43 tok/s |
| Qwen4 abliterated Q4 / native Vulkan + MTP | 0.924 s | 54.94 tok/s | 5.955 s | 54.25 tok/s |
| Qwen4 abliterated Q4 / Podman ROCm + MTP | 0.758 s | 53.47 tok/s | 5.150 s | 52.90 tok/s |
| Qwen4 abliterated Q4 / native ROCm without MTP | 0.720 s | 44.55 tok/s | 4.812 s | 42.92 tok/s |
| Qwen4 abliterated Q4 / native ROCm + MTP at 262,144 context | 0.770 s | 54.43 tok/s | 5.176 s | 52.80 tok/s |

The short and long inputs contained 658/4,953 Gemma tokens and 668/4,963 Qwen4 tokens. Every Qwen4 runner answered both image fixtures correctly. Qwen4 used llama.cpp [`1579b025`][llama-auriga-build], 8,192 context, one slot, identical Q4/MTP/projector files, batch 512, microbatch 256, reasoning disabled, and lazy CPU Engram. Native and container ROCm used the same binary and ROCm 7.14 SDK. Slot 1 Halogen stayed active; Gemma was stopped during each Qwen4 comparison and restarted between tests. Combined GTT at readiness: 56.45 GiB for native and container ROCm, 56.01 GiB for Vulkan (105.5 GiB total). Logs and JSONL are in `~/infra/services/qwen4-eval.GDNTqj/`.

Native ROCm gave the shortest time to first token and completed the fixed 128-token responses sooner than Vulkan at both input lengths. Vulkan decoded a little faster after prefill; running ROCm in Podman produced similar results. Gemma remained faster overall on this small test; this is a runtime comparison and a vision smoke test, not a coding or general quality benchmark.

On native ROCm, keeping the Q8 MTP draft raised median decode from 44.55 to 53.42 tok/s at short input (+20%) and from 42.92 to 50.43 tok/s at longer input (+17%), with a small increase in TTFT. The separate 262,144-context run passed both image fixtures and did not lose throughput on the shorter test prompts; those results do not qualify a full-length 262,144-token input.

## Slot Lite deployment

`qwen4-35b-abliterated-q4` is the persistent Auriga profile on `8091`, replacing Gemma4. It uses `~/infra/bin/llama-server-qwen4`, native ROCm, the BF16 projector, Q8 MTP draft, lazy Engram and an explicit 262,144 context. `auriga profile sync` downloaded and SHA-256-verified all three files. The deployed service passed both image fixtures and produced a structured `lookup_weather` call for Madrid. A separate request processed 14,777 prompt tokens and made its first text available in 16.17 seconds, then decoded at 46.95 tok/s. Halogen remained available on `8090`; both services used 63.81 GiB GTT at the post-deploy check.

The local client route is `http://127.0.0.1:8788/lite/v1` through the shared Headroom proxy; the former `/gemma` prefix still resolves to slot 2. OpenCode and Hermes on Auriga use `qwen4-35b-abliterated-q4` at `/lite/v1`; Mac OpenCode uses `http://100.77.65.108:8091/v1`. Both OpenCode installations and the Hermes CLI completed a live prompt; Mac OpenCode also correctly classified the image attachment. Halogen is still the OpenCode default and the first Hermes fallback; Qwen4 is Hermes's primary.

The first Q8 resume collided with the still-running original download after its SSH command timed out. Auriga rejected the resulting 59,403,383,297-byte file against the expected 59,402,710,592 bytes and quarantined it. Recovery reused a 56,000,000,000-byte prefix after matching its boundary against the pinned HF revision; the completed Q8 matched the pinned SHA-256 `5bfd1e957ebb901c1737ba6253f1fa1aa4bf1047355a06c4903d48028eb3580f`. Auriga also verified its projector and reused the verified Q8 draft.

Q8 did not qualify for Lite. With the same ROCm, MTP, and 262,144-context settings, llama-server stayed at `loading model` until both the 120-second and 360-second readiness checks returned HTTP 503. During the second attempt, the process was alive and had read 30.94 GB at 3:56, with 67.95 GiB combined GTT reported earlier and substantial host swap already in use. The log shows no fatal load error, and no Q8 inference, throughput, or vision result was obtained. Both slots returned the original model IDs after cleanup; Q4 Lite remained enabled, with 63.54 GiB combined GTT at the final check. The verified Q8 stays on disk for an isolated follow-up.

## vLLM startup qualification

The installed native vLLM `0.34.0rc1.dev1195+g5cfdcabb2.rocm715` failed at model configuration: its Transformers did not recognize `qwen4_moe`. The pinned Qwen4 ROCm image under Podman (`0.35.0.dev0+g683f0b06219e`, HIP 7.15) identified `gfx1151`, completed a BF16 GPU matrix multiply, resolved `Qwen4MoeForConditionalGeneration`, and initialized its FP8 embedding. Neither AITER setting reached readiness during the dummy-weight startup probe. The host OOM killer stopped the neighboring Halogen during the first probe; its Quadlet was restarted and `/v1/models` confirmed the original profile. A repeat with Gemma stopped, one sequence, an 8,192-token context and a 65 GiB container limit was aborted before readiness when host `MemAvailable` fell below 12 GiB; both slots returned HTTP 200 after cleanup. No vLLM inference throughput or image result was obtained.

The tested vLLM image's `vllm/config/engram.py` rejects Engram disk offload outside CUDA (`disk_offload requires a Qwen4Exp model on CUDA`). Its AMD startup did enable CPU offload, which still draws on the same physical RAM on this host. This differs from llama.cpp's on-demand reading of the mapped Engram table.

[qwen]: https://huggingface.co/Qwen/Qwen4-35B-A3B/blob/849378c8db0d4537b7c6731738147378729d8920/README.md
[config]: https://huggingface.co/Qwen/Qwen4-35B-A3B/blob/849378c8db0d4537b7c6731738147378729d8920/config.json
[openuncensored]: https://huggingface.co/OpenUncensored/Qwen4-35B-A3B-Uncensored-GGUF/tree/81a0b3d826fcfb27cdc3a04ee91df94218a451d7
[unsloth-tree]: https://huggingface.co/api/models/unsloth/Qwen4-35B-A3B-GGUF/revision/85a51187d937d87d799be9a10fa30732ee31432c?blobs=true
[abiray-tree]: https://huggingface.co/api/models/Abiray/Qwen4-35B-A3B-Uncensored-abliterated-i1-GGUF/revision/f9ebb3e9b658c49927a4b7b45891cf0bc307ef2c?blobs=true
[miaomiao-tree]: https://huggingface.co/api/models/miaomiao1233/Qwen4-35B-A3B-Uncensored-Q8-GGUF/revision/d71f65dffdd81f15cb69b83d56e99e8c9b1b3405?blobs=true
[ggml-tree]: https://huggingface.co/api/models/ggml-org/Qwen4-35B-A3B-GGUF/revision/139730111990ae9f6dee8c4660d15a3b7a127c95?blobs=true
[sync]: ../../internal/modelassets/sync.go
[hf-client]: ../../internal/huggingface/client.go
[unsloth-guide]: https://unsloth.ai/docs/models/qwen4#run-qwen4-in-llama-cpp
[abiray-card]: https://huggingface.co/Abiray/Qwen4-35B-A3B-Uncensored-abliterated-i1-GGUF/blob/f9ebb3e9b658c49927a4b7b45891cf0bc307ef2c/README.md
[miaomiao-card]: https://huggingface.co/miaomiao1233/Qwen4-35B-A3B-Uncensored-Q8-GGUF/blob/d71f65dffdd81f15cb69b83d56e99e8c9b1b3405/README.md
[quat-gguf]: https://huggingface.co/api/models/Quat3rnion/Qwen4-35B-A3B-abliterated-GGUF/revision/b5d1a851e165a3890064e2c9d37b546003d4ca58?blobs=true
[quat-bf16]: https://huggingface.co/api/models/Quat3rnion/Qwen4-35B-A3B-BF16-abliterated/revision/ef7fef290f00f6ee7677fd324508a32acf41d4d1?blobs=true
[atomic]: https://huggingface.co/AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF/tree/ff0d9dbe035ebd8ce3741c5cd4c04ce4a5bdc13e
[qwen-tree]: https://huggingface.co/api/models/Qwen/Qwen4-35B-A3B/revision/849378c8db0d4537b7c6731738147378729d8920?blobs=true
[fp8-tree]: https://huggingface.co/api/models/Qwen/Qwen4-35B-A3B-FP8/revision/4d35041fcd017a5608bd83bb65388757919d029c?blobs=true
[llama-pr]: https://github.com/ggml-org/llama.cpp/pull/33626
[llama-stable]: https://github.com/ggml-org/llama.cpp/releases/tag/v1.1.0
[llama-bump]: https://github.com/ggml-org/llama.cpp/pull/33672
[llama-auriga-build]: https://github.com/ggml-org/llama.cpp/commit/1579b02545274244eb159d204218d8dfab37baf0
[llama-release]: https://github.com/ggml-org/llama.cpp/releases/tag/b12974
[llama-build]: https://github.com/ggml-org/llama.cpp/blob/b12974/docs/build.md#hip
[llama-rocm-image]: https://github.com/ggml-org/llama.cpp/blob/b12973/.devops/rocm.Dockerfile
[llama-server]: https://github.com/ggml-org/llama.cpp/blob/b12974/tools/server/README.md
[auriga-hw]: ../server-hardware.md
[auriga-podman]: ../podman.md
[podman]: https://docs.podman.io/en/latest/markdown/podman-run.1.html#group-add-group-keep-groups
[uma-issue]: https://github.com/ggml-org/llama.cpp/issues/33662
[vllm-pr]: https://github.com/vllm-project/vllm/pull/71659
[vllm-stable]: https://github.com/vllm-project/vllm/releases/tag/v0.34.0
[vllm-rocm]: https://docs.vllm.ai/en/latest/getting_started/installation/gpu.html#amd-rocm
[vllm-recipe]: https://recipes.vllm.ai/Qwen/Qwen4-35B-A3B
[vllm-image]: https://hub.docker.com/v2/repositories/vllm/vllm-openai-rocm/tags/qwen4
