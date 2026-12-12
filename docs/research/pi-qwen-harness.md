# Coding harnesses for local Qwen on Auriga

Research snapshot: 2026-12-09. A *harness* is the agent runtime that gives the
model instructions and tools, executes calls, and decides what history to
send on the next turn. Pi and OpenCode both fill this role. A *harness
adapter* is a separately trained LoRA weight update for a base checkpoint
used inside a particular harness. It is loaded by the inference server.
The [Auriga observations](#auriga-observations) record the live inventory
and compatibility checks.

## Recommendation

**Keep OpenCode V2 at the observed 262,144-token context and use upstream Pi as
the first challenger.** Use the same Qwen3.8-27B checkpoint and Chat
Completions endpoint on slot 1. Pi is the lean comparison: four default coding
tools and little workflow policy. Add official Qwen Code as the first
model-family comparison: Qwen built it with Coder-specific prompts and
function-calling adaptations and documents local providers. Try Oh My Pi next
if traces show that edit retries, navigation, or context management are a
material part of the cost.

**The first model-tuning experiment should be OpenCode with and without its
published Qwen3.8-27B LoRA.** This isolates the weight change and preserves
Factory's existing tool loop. Hugging Face reported gains within each
harness. Its evaluated setup used vLLM; Auriga's GGUF, runtime, tasks, and
versions need their own results. The local compatibility smokes do not
establish a winning combination.

## Harness shortlist

| Harness | What the primary sources establish | Why test it |
| --- | --- | --- |
| **OpenCode V2** | [Official V2 docs][oc] cover custom OpenAI-compatible providers, one-shot `opencode run`, `--standalone`, tool permissions, and automatic compaction. V2 normally gives Qwen-class/non-GPT models `edit` and `write`; its `patch` tool is for supported GPT models. See [tools][oc-tools] and [compaction][oc-compaction]. | It is the incumbent. Tune and measure it on the same endpoint before attributing a problem to the harness. |
| **Upstream Pi** (`pi`) | [earendil-works/pi][pi] is the current upstream of Mario Zechner's Pi, formerly linked as `badlogic/pi-mono`. It defaults to `read`, `bash`, `edit`, and `write`; `edit` is exact replacement. It provides JSONL/RPC and extensions, with no built-in subagent or plan-mode workflow. [Pi CLI][pi-cli] · [local models][pi-models]. | First alternative for fewer tool schemas and a simple loop. Lower prefill cost and better reliability are hypotheses to measure. |
| **Qwen Code** (`qwen`) | [Qwen's official CLI][qwen-code], derived from Gemini CLI. The [Qwen3-Coder launch][qwen-launch] describes adapted prompts and function calling. Its [provider docs][qwen-providers] support local OpenAI-compatible Chat Completions; a custom alias can require explicit reasoning and context metadata. The repo distinguishes the Qoder-backed 1.0 preview from its main version; pin which line is under test. | First model-family alternative. Supports headless runs. Keep built-in memory, side-model calls, and extra tools visible in the measurements. |
| **Oh My Pi** (`omp`) | A separately maintained [coding-first fork][omp] of Pi. Its [edit tool][omp-edit] defaults to hashline, using tagged file snapshots and line-anchored changes; it also supports exact replacement and other formats. Adds LSP, subagents, and richer tool/context behavior. Its [models.yml docs][omp-models] cover keyless local Chat Completions and Qwen-specific request/response compatibility. | Test when edit failures show up. More tools can help navigation or add prefill and call overhead. Compare hashline with `replace` inside OMP to isolate their effect before crediting the whole fork. |
| **mini-SWE-agent / OpenHands** | The [Coder-Next report][next-report] measures both, plus SWE-agent. Current [mini-SWE-agent V2][mini-v2] defaults to one native `bash` tool, supports [local endpoints][mini-local], and retains a separate text-parsing mode. [OpenHands][openhands-local] documents local models, recommends Qwen3.6-35B-A3B as a starting point, and publishes a [SWE-bench runner][openhands-eval]. | Use `mini` as a small research control; use OpenHands if its workspace/evaluation workflow is valuable. The Coder-Next scores apply to the authors' scaffolds, not automatically to current releases. |
| **Aider / Cline** | [Aider][aider-api] works with compatible servers and has [text-based edit formats][aider-edit] such as whole-file and search/replace blocks. [Cline][cline-local] recommends Qwen3.8-27B and Coder-Next among its local options, supports [custom compatible endpoints][cline-api], and documents a [compact prompt][cline-compact]. | Aider is a useful editing control when native tool calls are suspected; its edit path parses model text. Cline is an IDE option if that workflow matters. Neither is needed for the first CLI comparison. |

[Qwen-Agent][qwen-agent] is Qwen's Python framework, separate from Qwen Code.
Its docs recommend server-side parsing for Qwen3-Coder and expose an alternate
client parser for some model families. It is useful as a reference for a
custom agent loop; it is not the first choice for a drop-in coding CLI.

**Oh My OpenAgent** (formerly Oh My OpenCode) is separate from Oh My Pi.
Its [v5.1.101 OpenCode V2 entry point][omo-v2] registers the plugin but
does not enable its agents, tools, or hooks; the [startup notice][omo-notice]
directs users to the standalone native edition for those features. This
release is not a functional OpenCode V2 enhancement for the experiment.

## Models worth testing separately

- **Qwen3.8-27B:** start with the Q4_K_XL build observed on slot 1.
  Qwen's [model card][qwen38] describes a dense 27B vision-language
  checkpoint with 262,144 native context and default-on thinking. It documents
  `enable_thinking`, `reasoning_effort` (`low`, `medium`, `xhigh`) and
  `preserve_thinking`. Qwen reports 73.0 on Terminal-Bench 2.1 using Terminus
  and 61.7 on its refined SWE-bench Pro using Claude Code, so those numbers
  do not measure Pi or OpenCode.
- **Qwen3-Coder-Next:** the [model card][next] specifies 80B total / 3B active,
  262,144 native context, non-thinking only, and recommended sampling
  `temperature=1.0`, `top_p=0.95`, `top_k=40`. It lists integrations including
  Qwen Code and Cline; that is compatibility evidence. The [technical
  report][next-report] reports SWE-bench Verified at **70.6% SWE-agent,
  71.1% mini-SWE-agent, and 71.3% OpenHands** (300-turn cap), plus SWE-bench
  Multilingual at 62.8%, 56.2%, and 64.3% respectively. These are Qwen's
  measurements; the three Verified scores are too close to select a daily
  CLI from this table, and the ordering changes on Multilingual. Three
   billion active parameters does not imply a 3B memory footprint. Auriga's
   `/api/tags` reports a local Ollama copy, `hf.co/unsloth/Qwen3-Coder-Next-GGUF:Q4_K_M`,
   at 48.5 GB on disk; it was not loaded. Qualify the full weights, KV cache,
   runtime buffers, and simultaneous slot load against the
   [Auriga hardware inventory](../server-hardware.md).
- **Qwen3.6-35B-A3B** and **Qwen3-Coder-30B-A3B-Instruct:** practical
  lower-total-weight alternatives if already available. The [Qwen3.6
  card][qwen36] and [OpenHands local guide][openhands-local] support the
  former as an agentic candidate. The [30B Coder card][coder30] documents a
  smaller non-thinking Coder checkpoint and its function-call format.
  Neither result transfers from a similarly named Auriga profile without
  verifying its served checkpoint.
- **Qwen4-35B-A3B:** a later model candidate, not required for this comparison.
  The [official card][qwen4] specifies 35B with 3B active **plus** 20B n-gram
  embeddings and a 2B MTP module, a distinct reference tokenizer, and different
  effort levels. [Artificial Analysis's original measurements][aa-qwen4]
  cover agentic coding on its own setup, not local Strix Halo. Native 1M
  context and compatibility Jinja do not establish usable context, memory
  headroom, or correct tokenizer/parser behavior on Auriga.

## Native tool calls: verify the entire round trip

1. **Harness:** chooses messages, system instructions, tool schemas, history
   and generation settings. It validates and executes the tool and returns
   the result. A prompt asking for XML or markdown commands is a different
   interface from sending a `tools` array.
2. **Server and checkpoint:** the server renders messages and tool schemas with
   the effective tokenizer/chat template, then parses generated calls into
   the API response. The [Coder-Next Jinja][next-template] uses ChatML role
   delimiters, an XML-like `<tool_call>` envelope with `<function=...>` and
   `<parameter=...>` fields, and `<tool_response>` for tool results. The
   client should receive structured `message.tool_calls` (or streamed
   `delta.tool_calls`) with JSON arguments and call IDs, not literal tags in
   `content`. The next request must carry the assistant's calls and a `tool`
   message linked by `tool_call_id`. Thinking history is an additional
   compatibility concern for Qwen3.8; Coder-Next has no thinking mode.
3. **Runtime:** with vLLM, the [Coder-Next card][next] specifies
   `--enable-auto-tool-choice --tool-call-parser qwen3_coder`; its SGLang
   recipe also uses `qwen3_coder`. vLLM's [current parser registry][vllm-src]
   maps `qwen3_coder` and `qwen3_xml` to the same implementation on `main`;
   the shipped build/frontend is the authority for accepted names. The
   [Qwen3.8 vLLM recipe][vllm-qwen38] pairs Coder-style tool parsing with
   the `qwen3` reasoning parser. Do not copy the Qwen2.5 `hermes` recipe
   across families. For llama.cpp, use the [tool-aware Jinja path][llama-tools],
   inspect the effective template via `/props` where available, and check
   the built-in [Coder parser][llama-coder]; generic fallback or an older
   binary is a different test condition.
4. **Auriga mapping:** the observed slot 1 server is llama-server. Resolve its
   served ID from `/v1/models` (a filesystem-shaped ID in this deployment)
   and its active context and template from `/props`. The repo's [Podman
   guide](../podman.md) also documents a Qwen3.8-27B Halogen profile; it was
   not the observed occupant. Halogen [documents][halogen-api] `/health`
   for the build, supported fields and template hash, plus its
   [token budget semantics][halogen-budget]. Those details apply only when
   testing Halogen. Use Chat Completions for the first comparison; Responses
   and Anthropic Messages belong in separate arms. Confirm that reasoning
   settings reach the actual server and that the total output budget leaves
   room for the visible answer and tool calls.

**OpenCode V2 baseline:** use the [V2 compatible provider reference][oc-local]
and [provider guide][oc-provider]: `providers`, `package:
@opencode/ai/providers/openai-compatible`, `settings.baseURL`, and an explicit
model entry with the served `modelID`, measured limits, and tool capability.
V2's discovered vLLM entries start with tools disabled; discovery alone is
insufficient. Declare `compatibility.reasoningField` and request `body`
overrides only where the server contract warrants them. [V2
variants][oc-variants] can express a specific request body and [custom
agents][oc-agents] can express the prompt and permission policy; a plugin is
only needed if the comparison requires hooks. `--standalone` starts a private
OpenCode server, so also isolate its config and data for testing. Older
provider snippets in the Halogen guide and the adapter card describe
different config shapes; the V2 docs are the reference for current syntax.

**Pi compatibility:** set `api: openai-completions`, use the exact served
`id`, and set the verified `contextWindow` and deliberate `maxTokens`. Pi's
[model configuration reference][pi-config] distinguishes
`compat.thinkingFormat: qwen-chat-template` (nested
`chat_template_kwargs`, including preservation) from `qwen` (top-level
`enable_thinking`). It documents `thinking_budget_tokens` for llama.cpp,
`thinking_token_budget` for vLLM, and `thinking_budget` for DashScope or
SGLang via `compat.thinkingTokenBudgetField`. Pick only fields the
target build accepts and the measured run needs. The presence of a settings
key, a model name, or a mode label does not verify the request.

**Compatibility gate before scoring:** one text reply; one `tool_choice:
"auto"` call to a harmless typed fixture (for example `lookup_fixture` with a
required string key); then echo the structured call and a synthetic result
the model could not have guessed, and require it to use the result. Exercise
the identical flow non-streamed and streamed. Check call IDs, selected name,
decoded argument values/types, finish reason, and final text. Test `none`,
named/required, and parallel calls separately only if the harness uses them
and the server advertises them. A forced call is not a substitute for `auto`.
Then repeat with each harness's real tool schemas against a scratch fixture.
Raw XML, malformed arguments, dropped stream deltas, execution failures, and
an empty response with `finish_reason: length` are different failure classes.
An HTTP 200, model-list entry, or text reply does not clear the tool gate.

## What published measurements support

- **Hashline helps some models on some edit tasks.** [OMP's maintainer
  experiment][hashline] used seeded single-file React mutations and compared
  against the original file with formatting normalization. Its summary gives
  Qwen Turbo +16.6 points vs patch, but −1.7 vs replacement; that was not
  Qwen3.8-27B, Coder-Next, or an end-to-end harness comparison. The
  [pinned fixture/code/results tree][hashline-code] supports inspection of
  the older edit format. Current OMP's implementation has evolved.
- **Direct local comparisons justify trying Pi and Qwen Code, not switching
  on published numbers.** [Minervini's original WIP results][minervini]
  show 123/160 Pi, 120/160 Qwen CLI and 102/160 OpenCode in the aggregate Q4
  sweep across ten models and 16 tasks on M3 Max/llama.cpp. Tasks and traces
  are private; the author found grader access in some OpenCode trials, and
  the report does not establish a V2 baseline. In a separate [original
  DGX Spark/vLLM experiment][sovgrid], Aider and goose did better than Pi in
  that setup; Pi had no shell, OpenCode was 1.19.3 and had plaintext XML
  failures in a separate reproduction, and the author corrected two
  unsatisfiable fixtures. These are different settings and evidence that
  environment, tool access, and parser behavior can dominate the result.
- **Qwen Code has family-specific design and first-party evaluation.** Qwen's
  [published comparison][qwen-code-eval] reports 76.40–77.80% average on
  SWE-bench Verified across seven Qwen Code versions using the same Qwen 3.7
  Max configuration. This compares versions of Qwen Code with a different
  model and budget; it cannot tell us what local Qwen gains over OpenCode.

### Factory evidence: pin context before changing the harness

The internal note *Software Factory: why the coder reread the same files*
records a controlled TQ-0003 replay on Auriga with OpenCode 2.4.4 and Halogen.
Prompt, model, image, binary, permissions and output budget were held fixed.
At 32,768 configured tokens, compaction dropped the original tool results
from requests and the agent read `main.go` for the fourth time without
editing. At 262,144, the history grew to 15 tool results and the agent
completed an edit; the replay stopped at that point. A subsequent production
attempt with the corrected limit passed all six applicable gates. The replay
identifies a concrete cause on one task and uses a different backend from the
current snapshot. It supports preserving the full observed context in the
baseline and measuring context loss as its own variable.

### Qwen3.8-27B adapters are a separate measurement

[Hugging Face's experiment][hf-adapters] trained one LoRA per harness
(Pi 1.5.2, OpenCode 2.2.7, Hermes Agent v0.22.6 in the final training images).
The matched in-harness, thinking-off results below are from the authors'
corrected model cards, one attempt per task with a 100-step cap:

| Same harness, base → its adapter | SWE-bench Pro (hard 51) | Terminal-Bench 2.1 |
| --- | --- | --- |
| [Upstream Pi][hf-pi] | 39.2% → 64.7% | 39.5% → 55.8% (86 graded tasks) |
| [OpenCode V2][hf-oc] | 35.3% → 51.0% | 46.4% → 52.4% (84 graded tasks) |

The authors publish [evaluation trajectories][hf-traces] and report fewer
tool calls on jointly solved tasks. The SWE subset and part of Terminal-Bench
informed checkpoint selection, though the cards also report held-out
Terminal-Bench subsets. For OpenCode, the full paired score differences
have wide intervals (SWE-bench Pro `+15.7 ± 13.9` points, sign-test
`p = 0.057`; Terminal-Bench `+6.0 ± 10.7`, `p = 0.38`). The 66
Terminal-Bench tasks that did not inform checkpoint selection show
`+13.6 ± 11.1` points (`p = 0.035`). Their harness defaults differed,
including effective compaction in the evaluation; [current V2 documentation][oc-compaction]
explicitly has automatic compaction on by default. The paired results measure
the adapter within its harness. They do not prove Pi beats OpenCode, and
fewer tokens/turns do not establish lower Auriga wall time. The
[thinking-trained Pi adapter][hf-pi-think] also reports fewer output tokens on
jointly solved tasks, with no clear pass-rate difference in its matched
comparison. Treat that as a separate efficiency candidate.

The evaluated weights were merged and served via vLLM. The
[OpenCode GGUF][hf-oc-gguf] and [Pi GGUF][hf-pi-gguf] contain F16 LoRA files
for llama.cpp; the cards recommend the Qwen3.8-27B Q8_0 base as a starting
point and explicitly say that the GGUF adapter paths were not re-evaluated.
Halogen's [Qwen3.8-27B guide][halogen-27b] also documents serving compatible
PEFT adapters as distinct model IDs. Qualify one compatible base/quant/runtime
combination first, with adapter off/on on that same base. For the specialist
comparison, hold thinking off on both arms; report the current base model
with its normal thinking settings separately to answer the production question.
Auriga already stores `Qwen3.8-27B-UD-Q8_K_XL.gguf` (29.3 GiB). It is a
candidate for a compatibility check; the publisher's example uses `Q8_0`,
and the live `Q4_K_XL` has not been tested with these weights either. Test
LoRA with the backend's speculative decoding as a separate compatibility case.

The [Qwen4 OpenCode preview][hf-qwen4-oc] and [Pi preview][hf-qwen4-pi]
target the official `Qwen/Qwen4-35B-A3B` and ship PEFT weights, not a GGUF
adapter in either preview repository. At `xhigh`, on tasks both versions
solved, their authors report 35–36% fewer output tokens in OpenCode and
36–47% fewer in Pi across the two benchmarks. That is an efficiency result:
both cards report uncertain accuracy differences, and OpenCode's
Terminal-Bench 2.1 pass@3 is 6.2 points lower. These are exploratory
candidates for the official checkpoint. The current modified model on
8091 has not been qualified for these adapters.

### Add the OpenCode adapter without replacing OpenCode

The adapter belongs in Auriga's inference profile. Keep the existing OpenCode
client, prompts, and tools. Start an experimental llama-server profile with
the chosen Qwen3.8-27B base and these additional flags:

```text
--lora /path/to/Qwen3.8-27B-opencode-lora-F16.gguf
--lora-init-without-apply
--alias qwen3.8-experiment
```

The running 8090 executable advertises both LoRA flags, but
`GET /lora-adapters` currently returns `[]`. Start with speculative decoding
off for both arms. Verify the served model ID, effective context and adapter
ID with `/v1/models`, `/props`, and `/lora-adapters`; `0` below assumes a
single loaded adapter. The [server supports per-request LoRA scales][llama-lora].
Keep thinking off on both arms when measuring the adapter in isolation.

On the machine running OpenCode, merge a provider like this into the
experimental V2 config. This example assumes OpenCode runs on Auriga, the
experimental instance is bound to port 8090, and it actually serves the
262,144-token context. An OpenCode instance on the Mac would use the
reachable Auriga address instead of loopback. Set the limit to the measured
context of the experiment.

```jsonc
{
  "providers": {
    "auriga-eval": {
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": { "baseURL": "http://127.0.0.1:8090/v1" },
      "models": {
        "qwen3.8": {
          "modelID": "qwen3.8-experiment",
          "capabilities": { "tools": true, "input": ["text"], "output": ["text"] },
          "limit": { "context": 262144, "output": 8192 },
          "body": { "chat_template_kwargs": { "enable_thinking": false } },
          "variants": [
            { "id": "base", "body": { "lora": [{ "id": 0, "scale": 0 }] } },
            { "id": "adapted", "body": { "lora": [{ "id": 0, "scale": 1 }] } }
          ]
        }
      }
    }
  }
}
```

OpenCode V2.4.6 was tested with an isolated mock Chat Completions endpoint:
`--model auriga-eval/qwen3.8#base` and `#adapted` send the same model ID
with the selected scale and `enable_thinking: false` (the test provider ID
was `auriga`). The real server application of the adapter still needs an
inference smoke and scored replay. Running both variants in one process
avoids loading the base model twice. Use a fresh session per run; changing
adapter scales can invalidate the prompt cache.

For Factory, place the selected model options in the OpenCode configuration
generated for the coder container. The interactive OpenCode config cannot
select which adapter Factory uses. Keep the existing job as a baseline
until an isolated Factory run passes the same tests and measures faster
time per verified patch, or better pass rate at the same budget.

## Reproducible Auriga comparison

The existing [`auriga benchmark` runner](../../internal/benchmark/runner.go) calls
`Endpoint.Generate` for suite prompts and stores results. This comparison
needs a workspace, agent traces, and a patch grader, so use a separate
temporary runner. The [repository's benchmark rules](../../AGENTS.md) still
apply to identifying the target and reporting missing metrics.

1. **Pin one inference target and prove delivery.** Record the served ID,
   actual weights/revision or checksum, quantization, engine/image/build,
   tokenizer/template hash, parser, usable context, cache and speculative
   decoding settings, other slot/load, API dialect, and actual request
   generation parameters. Use the same endpoint, context and output cap,
   sampling, reasoning mode, timeouts, and run location. Resolve alias-driven
   model metadata explicitly; confirm on the wire what each client sends.
   Record a fixed seed list where the endpoint honors it. Use concurrency
   one, a common warm-up and a seeded rotating order within each task/trial
   block. Keep warm and cold cache observations separate; if a cold cache
   cannot be verified without a restart, report warm results and cache hits.
2. **Make the task set auditable.** Pilot two small Go maintenance tasks
   (localize and fix a single-file behavior bug; make a multi-file behavior
   change and run tests) once per harness to check the workflow. For the
   scored slate, pin 12 tasks across focused fixes, multi-file changes,
   test-driven debugging, and longer repository navigation (three each).
   Record task IDs, prompt bytes, base commits, dependency images, public
   checks, grader version and time limits before running. Validate the
   grader against unchanged code, a correct reference patch and, where
   useful, a plausible wrong patch. Keep the hidden tests, future commits,
   and reference patches outside the agent's filesystem. For public
   calibration as a separate slice, select pinned IDs in the official
   [SWE-bench Verified][swebench] evaluator, with a unique run ID per arm
   and repeat. Keep Go workload and public scores separate.
3. **Run paired trials with two questions.** First compare OpenCode V2,
   upstream Pi, and Qwen Code in isolated, fresh sessions on the same prompt
   and fixture per task/seed; three repetitions gives 108 attempts for 12
   tasks and three harnesses. Use equivalent read/search/edit/shell
   permissions, the same approved shell/test environment, and no plugins,
   MCP, subagents, web access, inherited personalization, or cloud
   fallback. Retain each native coding prompt and tool implementation: those
   are the harness being compared. Apply identical external caps (for
   example, 40 model requests including auxiliaries, 8,192 generated tokens
   per request, and 12 minutes per attempt in the small-task pilot; choose
   and freeze workable caps before scoring). Log any lower intrinsic limits.
   In a separate pass, compare each practical stock workflow under the same
   resource ceiling. Label additional OMP mode, reasoning, adapter, model,
   endpoint, or context changes as separate ablations. Do not pool them into
   the controlled comparison.
4. **Score patches independently and time failures.** Apply the diff to a
   pristine grading checkout, require the regression and hidden behavioral
   checks, and record out-of-scope diffs. Capture pass@1 (per-attempt pass rate),
   paired task wins/losses, first-request prompt tokens, per-request TTFT,
   cached vs processed prompt tokens when exposed, generated/reasoning
   tokens, tool calls/rejections/edit retries, context compactions, timeouts,
   and end-to-end wall time. Count side requests such as compaction and title
   generation separately but include their inference cost in the total.
   Report median/p90 per attempt and total attempt time divided by passed
   attempts, with no-pass arms reported as such. Declare infrastructure
   failure handling in advance and rerun matched blocks when appropriate.
   Treat repeated attempts as clustered by task and report paired uncertainty;
   the 12-task slate is a screening result.

Pass rate answers whether it works; time per successful patch answers whether
it helps day-to-day. A lighter harness can improve both through less prefill,
less history replay or fewer retries without changing the engine's raw
decode speed. Only compare decode rates for equivalent requests.

## Auriga observations

2026-12-09 snapshot from `~/bin/auriga ps`, `/v1/models`, and `/props`.
Both slots ran llama-server. GTT in use at the time was 82.4 of 105.5 GiB.

| Slot / port | Observed profile and served ID | Active context, KV and drafter |
| --- | --- | --- |
| 1 / 8090 | `qwen3.8-27b-dflash2-q4`; raw served ID is a path ending in `Qwen3.8-27B-UD-Q4_K_XL.gguf` | `n_ctx=262144`, `q8_0/q8_0`, DFlash, one parallel slot |
| 2 / 8091 | `qwen4-35b-abliterated-q4`; same served ID as profile | `n_ctx=1048576`, `f16/f16`, MTP |

Both templates reported `supports_tools`, `supports_tool_calls`, and
`supports_preserve_reasoning`; slot 2 listed `low`, `high`, and `xhigh`.
The slot 2 served ID identifies a derivative, so the official Qwen4 model
card's quality numbers should not be attributed to it.

| Port | Version from running executable | `/props` chat template SHA-256 |
| --- | --- | --- |
| 8090 | `0.1.0-dev`, build 10639, commit `ad914eb6` | `e57684bae4156211a55473c5a63be976a405a37ab5be5ae0e5abf1df5349c4b2` |
| 8091 | `1.1.1-dev`, build 0, commit unknown | `32f281fe8dda4d01939d4e09d77804c507b5217f341525ec1b1e495638e9c64b` |

- **Slot 1 direct HTTP smoke:** the synthetic Chat Completions call returned
  structured `lookup_ticket` with valid JSON arguments for ticket `DEMO-42`.
  After the matching call ID and fictional tool result were returned, the
  assistant repeated `READY-7F2`. Both replies had nonempty
  `reasoning_content`. This checks one two-turn native tool round trip.
- **Local Mac harness inventory:** OpenCode `2.4.6`, upstream Pi
  `@earendil-works/pi-coding-agent` `1.8.0`. The separate `@oh-my-pi` package
  could not start because `bun` was missing from `PATH`.
- **Isolated read-tool smokes:** From the Mac, both harnesses used the same
  8090 OpenAI-compatible endpoint, with temporary configuration and a file
  containing a random nonce absent from the prompt. Both completed an actual
  `read` of the file and returned `READY-05987EA8` exactly, in two reported
  model steps each. The clients reported 2,193 first-request input tokens for
  OpenCode and 976 for Pi. One run per client, different built-in prompts and
  output formats, and no controlled startup, cache, or server load make this
  a compatibility check rather than a speed or coding-quality comparison.
- **Template rendering:** `POST /apply-template` with synthetic text verified
  on both ports that `chat_template_kwargs.enable_thinking` changes the
  assistant generation prefix and that `preserve_thinking` controls whether
  an earlier synthetic `reasoning_content` marker appears in the prompt.
  This verifies the active templates' handling of those fields. It does not
  verify what a particular client sends or whether preserving reasoning
  improves a task.
- **Open questions:** exact weight/checkpoint hashes for reproducible
  scored trials; request-level thinking and output caps per harness;
  fixture pass rates, edit reliability, and time per
  successful patch; whether a harness-trained adapter preserves its gains
  on the local quant/runtime. The snapshot and smoke do not answer these.

[oc]: https://opencode.ai/docs/
[oc-tools]: https://opencode.ai/docs/tools
[oc-compaction]: https://opencode.ai/docs/compaction
[oc-provider]: https://opencode.ai/docs/providers#custom
[oc-local]: https://opencode.ai/docs/models#compatible
[oc-variants]: https://opencode.ai/docs/models#variants
[oc-agents]: https://opencode.ai/docs/agents
[omo-v2]: https://github.com/code-yeongyu/oh-my-openagent/blob/v5.1.101/packages/omo-opencode/src/opencode-v2/server-entry.ts
[omo-notice]: https://github.com/code-yeongyu/oh-my-openagent/blob/v5.1.101/packages/omo-opencode/src/opencode-v2/startup-notice.ts
[pi]: https://github.com/earendil-works/pi
[pi-cli]: https://docs.pi.dev/latest/cli
[pi-models]: https://docs.pi.dev/latest/models
[pi-config]: https://docs.pi.dev/latest/models-configuration#compatibility
[qwen-code]: https://github.com/QwenLM/qwen-code
[qwen-launch]: https://qwenlm.github.io/blog/qwen3-coder/
[qwen-providers]: https://qwenlm.github.io/qwen-code-docs/en/users/configuration/model-providers/
[qwen-code-eval]: https://qwenlm.github.io/qwen-code-docs/en/evaluation/
[qwen-agent]: https://qwenlm.github.io/Qwen-Agent/en/guide/get_started/quickstart/
[omp]: https://github.com/can1357/oh-my-pi
[omp-edit]: https://github.com/can1357/oh-my-pi/blob/main/docs/tools/edit.md
[omp-models]: https://github.com/can1357/oh-my-pi/blob/main/docs/models.md
[mini-v2]: https://mini-swe-agent.com/latest/advanced/v2_migration/#tool-calling
[mini-local]: https://mini-swe-agent.com/latest/models/local_models/
[openhands-local]: https://docs.openhands.dev/openhands/usage/llms/local-llms
[openhands-eval]: https://github.com/OpenHands/benchmarks/tree/main/benchmarks/swebench
[aider-api]: https://aider.chat/docs/llms/openai-compat.html
[aider-edit]: https://aider.chat/docs/more/edit-formats.html
[cline-local]: https://docs.cline.bot/usage/cline-desktop-local-models
[cline-api]: https://docs.cline.bot/provider-config/openai-compatible
[cline-compact]: https://docs.cline.bot/running-models-locally/ollama
[qwen38]: https://huggingface.co/Qwen/Qwen3.8-27B
[qwen36]: https://huggingface.co/Qwen/Qwen3.6-35B-A3B
[qwen4]: https://huggingface.co/Qwen/Qwen4-35B-A3B
[aa-qwen4]: https://artificialanalysis.ai/models/qwen4-35b-a3b
[coder30]: https://huggingface.co/Qwen/Qwen3-Coder-30B-A3B-Instruct
[next]: https://huggingface.co/Qwen/Qwen3-Coder-Next
[next-template]: https://huggingface.co/Qwen/Qwen3-Coder-Next/blob/main/chat_template.jinja
[next-report]: https://arxiv.org/html/2603.00729#S5.SS1
[vllm-src]: https://github.com/vllm-project/vllm/blob/main/vllm/tool_parsers/__init__.py
[vllm-qwen38]: https://recipes.vllm.ai/Qwen/Qwen3.8-27B
[llama-tools]: https://github.com/ggml-org/llama.cpp/blob/master/docs/function-calling.md
[llama-coder]: https://github.com/ggml-org/llama.cpp/blob/master/common/parsers/qwen3-coder.cpp
[llama-lora]: https://github.com/ggml-org/llama.cpp/blob/ad914eb6/tools/server/server-context.cpp#L1646-L1675
[halogen-api]: https://github.com/peonist-ai/halogen-flash-server/blob/main/docs/api.md
[halogen-budget]: https://github.com/peonist-ai/halogen-flash-server/blob/main/docs/token-budgets.md
[halogen-27b]: https://github.com/peonist-ai/halogen-flash-server/blob/main/docs/qwen3.8-27b.md#lora-adapters
[hashline]: https://stencil.so/blog/the-harness-problem
[hashline-code]: https://github.com/can1357/oh-my-pi/tree/2e34b37b53f99aa4daef22d4dee66d8aaab86e10/packages/react-edit-benchmark
[minervini]: https://neuralnoise.com/2026/harness-bench-wip/
[sovgrid]: https://sovgrid.org/blog/goose-aider-pi-opencode-local-qwen-192-runs
[hf-adapters]: https://huggingface.co/blog/harness-adapters-at-scale#evaluation-results
[hf-pi]: https://huggingface.co/harness-hub/Qwen3.8-27B-pi-adapted#results
[hf-oc]: https://huggingface.co/harness-hub/Qwen3.8-27B-opencode-adapted#results
[hf-pi-think]: https://huggingface.co/harness-hub/Qwen3.8-27B-think-pi-adapted#results
[hf-oc-gguf]: https://huggingface.co/harness-hub/Qwen3.8-27B-opencode-adapted-GGUF
[hf-pi-gguf]: https://huggingface.co/harness-hub/Qwen3.8-27B-pi-adapted-GGUF
[hf-qwen4-oc]: https://huggingface.co/harness-hub/Qwen4-35B-A3B-opencode-adapted-xhigh-preview
[hf-qwen4-pi]: https://huggingface.co/harness-hub/Qwen4-35B-A3B-pi-adapted-xhigh-preview
[hf-traces]: https://huggingface.co/buckets/harness-hub/harness-adapters-trajectories
[swebench]: https://github.com/SWE-bench/SWE-bench#usage
