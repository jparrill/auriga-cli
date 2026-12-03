# Halogen: native executable or managed container?

**Decision proposed:** Integrate the official Halogen container as a managed
provider in `auriga-cli`. Treat a native deployment as a separate experiment
that would need to qualify the complete runtime. No deployment changes are
part of this evaluation.

## Distribution and licensing

The [v0.21.0 release assets](https://github.com/peonist-ai/halogen-flash-server/releases/expanded_assets/v0.21.0)
contain source archives of the deployment repository, and
[CONTRIBUTING](https://github.com/peonist-ai/halogen-flash-server/blob/v0.21.0/CONTRIBUTING.md)
identifies the engine as closed source. No standalone binary or supported
native install was found. The [upstream Compose file](https://github.com/peonist-ai/halogen-flash-server/blob/v0.21.0/docker-compose.yml)
also supports separate engine and API containers using the same image.

The [v0.21.0 EULA](https://github.com/peonist-ai/halogen-flash-server/blob/v0.21.0/LICENSE.md)
allows modifying your own copy for your own use and does not expressly
address running an extracted executable on the host. Its redistribution
grant covers the unmodified software with the EULA and third-party notices;
it does not expressly grant redistribution of the extracted executable.
`auriga-cli` can reference the official image without bundling the engine.

## What is running on Auriga

The rootless Podman container uses `peonist-ai/halogen-flash-server:0.21.0`,
manifest digest `sha256:382e8296ff68fcd7deda7847a3bf4b55882d31041bec6bfb2dffe4ea9bb90de6`.
The container has host IPC, a read-only model mount, the gfx1151 devices, and
a loopback API at `http://127.0.0.1:8731`. A text request with explicit
`enable_thinking: false` answered `42`; `/health` reported a 32768-token
context and vision enabled. The earlier red-PNG test also passed. The text
response includes prompt and generation timing fields. A separate streaming
request with `stream_options.include_usage: true` returned `42`, a `stop`
finish reason, token usage (including cached prompt tokens), and `[DONE]`.
That verifies one response path; it does not qualify performance metrics
or tool calls.

The [official image](https://github.com/peonist-ai/halogen-flash-server)
contains a 44 MiB executable at `/usr/local/bin/flash_serve-dense27`. `ldd`
inside the running container resolves HIP, HSA, hipBLASLt, and transitive
ROCm/LLVM libraries from the image's Python 3.12 SDK packages. The image
entrypoint separately launches `/halogen/tools/serve_api.py` with the shipped
tokenizer. The engine listens on internal port 8730; the API listens on
8731. Copying the engine alone would not reproduce the API that OpenCode uses.
The host and image also use different glibc versions (2.43 and 2.41); this
does not establish an incompatibility or certify host ROCm compatibility.

The previous startup failure on this host was reproducible when
`podman-compose` did not pass through `ipc: host`: the engine segfaulted in
HSA during weight preparation. Passing real `--ipc=host` recovered the same
image and verified weights. See the [upstream Fedora notes](https://peonist-ai.github.io/halogen-flash-server/troubleshooting/#if-the-load-fails-on-fedora-with-memory-critical-error)
and [issue #290](https://github.com/peonist-ai/halogen-flash-server/issues/290)
for the similar HSA failure. Preserve actual runtime IPC and device settings;
do not infer them from a Compose declaration.

## Integration seam

Use the existing [RF-0001 contracts](RF-0001-2026-12-02-backend-contracts/design.md).
The container is a launch detail. The user-facing goal is the usual
`profile serve/switch/stop`, `ps`, `show perf`, and `benchmark run`, rather
than a parallel set of Halogen commands.

- **Configured profile:** Add a Halogen describer to `internal/profilecatalog`.
  A profile would specify the pinned image and local model directory, checkpoint
  and expected model ID, plus vision/context settings. Record the effective
  Podman launcher in `BIN`. Validate the local image and required assets
  before touching a slot; keep initial provisioning explicit.
- **Managed launch and recovery:** Register an adapter at
  `internal/cli/profile/managed.go` and reuse `internal/lifecycle` for locking,
  replacement and recovery. Launch one rootless `podman run` with explicit host
  IPC, KFD/render access, and a read-only mount. Publish only the API port on the
  selected slot's loopback address. Keep the engine port internal. For
  persistence, have systemd manage the foreground Podman launch and verify
  the candidate's container ID before stopping it or restoring its predecessor.
  Keep the existing standalone instance external unless it is explicitly migrated.
- **Observed instance:** Register a probe in `internal/instances`. Bind
  ownership to a verified unit and container identity; a port, model name,
  or matching image alone does not establish ownership. Require ready
  `/health` and the expected model ID from `/v1/models`. Surface observed
  context and vision from health when present.
- **Measurement:** Reuse the OpenAI-compatible client in `internal/inference`.
  Set Halogen's documented top-level thinking controls where required
  (do not assume llama.cpp's `chat_template_kwargs` is equivalent).
  Check streaming content and usage before labeling prompt/decode rates
  available. Keep sweeps and perplexity unsupported until their contracts
  are implemented.

The first qualification should run one Qwen3.8 27B checkpoint on a chosen slot:
managed start, health/model identity, text and image, `ps`, perf, one benchmark,
named stop, an induced failure with rollback, and unchanged other-slot PID.
Separately benchmark cold and cached prefill, decode, and tool/vision behavior
against the existing llama-server model. The HT4 and GGUF artifacts use
different quantizations; report that difference alongside the numbers.
