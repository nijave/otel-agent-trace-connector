# Antigravity CLI (`agy`) OpenTelemetry Support — Design Spec

**Date:** 2026-11-28
**Status:** Proposed

## Problem

Google's Antigravity CLI (`agy`, verified at v1.5.19) has no native OpenTelemetry exporter: `OTEL_EXPORTER_OTLP_*` environment variables and `~/.gemini/antigravity-cli/settings.json` do not export OTLP traces, logs, or metrics (its `Enable Telemetry` setting controls only Google's product telemetry).

Meanwhile, the homelab telemetry stack (`vmubtkube-a`: `otel-agent-gateway.yaml` + `otel-agent-trace-connector.yaml` at `https://agents-otel.k8s.somemissing.info:4318`) collects and normalizes Claude Code, Codex, OpenCode, and Pi telemetry into one canonical trace shape (`invoke_agent` → `chat` / `execute_tool`) powering the HyperDX `coding-agent` dashboards.

## Key Observations (Verified Against Live `agy` v1.5.19 & `vmubtkube-a`)

1. **Hook contract:** `agy` exposes synchronous command hooks configured in `hooks.json` in a customization root directory (workspace `.agents/hooks.json`, or global `~/.gemini/config/hooks.json` alongside `mcp_config.json`; global path loading will be confirmed during the smoke test). Supported events are `SessionStart`, `PreInvocation`, `PreToolUse`, `PostToolUse`, `PostInvocation`, and `Stop`. Every hook receives camelCase JSON on stdin containing `conversationId`, `workspacePaths`, `transcriptPath`, `modelName`, `cwd`, `hookEventName`, and (on `Stop`) `executionNum`, `terminationReason`, `error`, `fullyIdle`, and `continuationActive`. Hooks do not carry token counts on stdin.
2. **Transcript token source:** Every hook receives `transcriptPath`, pointing to `<appDataDir>/brain/<conversationId>/.system_generated/logs/transcript.jsonl`. Live inspection shows four step types:
   - `USER_INPUT` (`source: "USER_EXPLICIT"`): marks a user turn boundary (`step_index`, `created_at`).
   - `PLANNER_RESPONSE` (`source: "MODEL"`): one entry per LLM call, carrying `step_index`, `created_at`, `status` (`DONE` / `ERROR`), `model` (e.g. `gemini-4-neon-high`), `input_tokens`, `cache_read_tokens`, `output_tokens`, and optional `tool_calls: [{"name": "...", "args": {...}}]`.
   - `GENERIC` (`source: "MODEL"`): one entry per executed tool call following a `PLANNER_RESPONSE`, carrying `step_index`, `created_at`, `status` (`DONE` / `ERROR`), and optional `error`.
   - `SYSTEM_MESSAGE` (`source: "SYSTEM"`): system injections that may interleave between tool results and the next `PLANNER_RESPONSE`.
3. **Token accounting matches non-Codex dashboards:** Across consecutive `PLANNER_RESPONSE` steps in a live session, `cache_read_tokens(n) ≈ cache_read_tokens(n-1) + input_tokens(n-1)` (exact to within +1 token per step: `0 + 13558 ≈ 13559`, `13559 + 12026 ≈ 25586`, `25586 + 8048 ≈ 33635`). `input_tokens` is therefore **non-cached input tokens**, matching the HyperDX dashboard formula for non-Codex agents (`prompt_tok = input + cache_read + cache_write`).
4. **Raw vs. canonical dashboard deduplication:** `otel-agent-trace-connector.yaml` forwards both raw traces (`traces/native`) and canonical traces (`traces/canonical`) to ClickHouse `otel.otel_traces`, both tagged `ResourceAttributes['telemetry.source'] = 'coding-agent'`. HyperDX dashboards filter canonical spans using `SpanName LIKE 'chat %'` and `SpanName LIKE 'execute_tool %'`. Raw spans emitted by the hook MUST therefore use **bare operation names** (`"invoke_agent"`, `"chat"`, `"execute_tool"` — matching Strands and Copilot on the wire), so raw spans never match the dashboard filters and only the connector's renamed canonical spans (`chat <model>`, `execute_tool <tool>`, `invoke_agent antigravity`) are counted.

## Design

### 1. Client-Side Hook Exporter (`examples/antigravity-hook/agy_otel_hook.py`)

- **Trigger:** Wired only on the `Stop` hook in `~/.gemini/config/hooks.json` (with `"timeout": 15`). Because `agy` hooks are synchronous, firing once per completed turn avoids spawning subprocesses on every tool call while capturing the complete turn tree from `transcriptPath`.
- **Runtime:** Pure Python 3 standard library (`json`, `hashlib`, `fcntl`, `urllib.request`, `subprocess`, `datetime`, `pathlib`, `socket`). Zero third-party packages, no virtualenv, typical overhead of a few hundred milliseconds per exported turn (Python interpreter startup plus short 0.5s-capped local `agy --version` and `git` probes).
- **Transport:** Posts OTLP/HTTP JSON (`Content-Type: application/json`) to `AGY_OTEL_ENDPOINT` (fallback: `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, `OTEL_EXPORTER_OTLP_ENDPOINT + "/v1/traces"`, default `https://agents-otel.k8s.somemissing.info:4318/v1/traces`) with a 5-second timeout (`AGY_OTEL_TIMEOUT_SECS`). Optional `AGY_OTEL_CLIENT_VERSION` overrides the `agy --version` probe for `service.version`. Worst-case latency (`0.5s` version + `4 × 0.5s` git + `5s` HTTP = `7.5s`) fits comfortably inside the 15s hook timeout. The tier-1 gateway (`otel/opentelemetry-collector-contrib` `otlp` HTTP receiver on `:4318`) accepts OTLP/HTTP JSON natively over public Let's Encrypt TLS.
- **Non-blocking failure isolation:** Always writes `{"decision": "allow"}` to stdout and exits `0`, even on malformed input, missing transcript, git errors, or HTTP failures, so telemetry never blocks or breaks `agy`.
- **Incremental cursor & retry:** Stores `{"last_exported_step_index": <int>}` per `conversationId` in `AGY_OTEL_STATE_DIR` (default `~/.local/state/agy-otel/cursors`), locked via `fcntl.flock` and written atomically (`tmp` + `os.replace`). Only steps with `step_index > last_exported_step_index` are processed. The cursor advances **only after HTTP 2xx** (or when a turn slice contains zero `PLANNER_RESPONSE` steps, e.g. user canceled before a model response).
- **Integer coercion:** Both `step_index` and token counters (`input_tokens`, `output_tokens`, `cache_read_tokens`) coerce `int` (excluding `bool`), `float` (truncated to `int`), and base-10 numeric `str` to `int`, matching the connector's `intAttr` coercion semantics (`AGENTS.md`). Malformed values are skipped rather than crashing the hook.
- **Turn grouping & span synthesis:**
  - Slice unread steps into turns starting at each `USER_INPUT` (or a leading group when continuing mid-turn after another `Stop` hook forced continuation). Skip turns with no `PLANNER_RESPONSE`.
  - `fullyIdle`, `continuationActive`, and `executionNum` are deliberately ignored: this hook never returns `"continue"`, so `Stop` fires once per turn unless another hook requests continuation. Deferring export until `fullyIdle` would risk losing telemetry if a session exits while background tasks remain; accepting a split trace on forced continuation keeps token sums exact at the cost of an extra root span.
  - Deterministic IDs from SHA-256 of `conversationId` + `step_index` (32 hex chars for `traceId`, 16 hex chars for `spanId`).
  - Timestamps use exact integer arithmetic (`int(dt.replace(microsecond=0).timestamp()) * 1_000_000_000 + dt.microsecond * 1_000`) to avoid IEEE-754 precision loss.
  - **Root span** (`name: "invoke_agent"`, `kind: 1` INTERNAL):
    - `gen_ai.operation.name = "invoke_agent"`
    - `gen_ai.agent.name = "antigravity"`
    - `gen_ai.provider.name = "google"`
    - `gen_ai.conversation.id = conversationId`
    - Span `startTimeUnixNano` = earliest step timestamp in turn; `endTimeUnixNano` = next turn's start or `now` (last turn), clamped `>= start`.
    - Error status policy across all documented `agy` `terminationReason` values (last turn in slice only):
      - `ERROR`, `MAX_INVOCATIONS`, `MAX_FORCED_INVOCATIONS`, `MAX_TOKEN_BUDGET_EXCEEDED` → `status: {"code": 2}` (ERROR).
      - `NO_TOOL_CALL`, `USER_CANCELED`, `TERMINAL_STEP_TYPE`, `TERMINAL_CUSTOM_HOOK`, `INJECTED_RESPONSE` → status unset (OK). `USER_CANCELED` is an intentional user abort rather than a model or harness failure.
    - No token rollup on root.
  - **Chat spans** (one per `PLANNER_RESPONSE`, `name: "chat"`, `kind: 3` CLIENT, `parentSpanId: rootSpanId`):
    - `gen_ai.operation.name = "chat"`
    - `gen_ai.provider.name = "google"`
    - `gen_ai.conversation.id = conversationId`
    - `gen_ai.request.model` and `gen_ai.response.model` = `step["model"]` (omitted if empty)
    - `gen_ai.usage.input_tokens` = coerced `step["input_tokens"]` (when valid int)
    - `gen_ai.usage.output_tokens` = coerced `step["output_tokens"]` (when valid int)
    - `gen_ai.usage.cache_read.input_tokens` = coerced `step["cache_read_tokens"]` (when valid int)
    - `gen_ai.response.finish_reasons` = `["tool_calls"]` if `step.get("tool_calls")` is non-empty else `["stop"]` (only when `step.get("status") == "DONE"`)
    - Timing: `start = step.created_at`; `end` = timestamp of the next step in the turn (or `turn_end` for the final step), clamped `>= start`.
    - `status: {"code": 2}` if `step.get("status") == "ERROR"`.
  - **Tool spans** (one per `GENERIC` step paired in order against the preceding `PLANNER_RESPONSE.tool_calls`, `name: "execute_tool"`, `kind: 1` INTERNAL, `parentSpanId: rootSpanId`):
    - Non-`GENERIC` steps (such as `SYSTEM_MESSAGE`) between a `PLANNER_RESPONSE` and the next `PLANNER_RESPONSE` are ignored for tool pairing; pairing caps at `min(len(tool_calls), len(generic_steps))` so interrupted turns never fail.
    - `gen_ai.operation.name = "execute_tool"`
    - `gen_ai.provider.name = "google"`
    - `gen_ai.conversation.id = conversationId`
    - `gen_ai.tool.name = tool_call["name"]`
    - `gen_ai.tool.type = "function"`
    - Timing: `start = generic_step.created_at`; `end` = timestamp of the next `PLANNER_RESPONSE` (or `turn_end` if none), clamped `>= start`.
    - `status: {"code": 2}` if `generic_step.get("status") == "ERROR"`.
- **Resource & scope:**
  - Scope: `name = "antigravity.otel"`, `version = "0.1.0"`.
  - Resource attributes:
    - `service.name = "antigravity"` (→ `coding_agent.client.name`)
    - `service.version = <agy --version>` (when resolvable; → `coding_agent.client.version`)
    - `host.name = socket.gethostname()` (kept in canonical when `capture_identity: true`)
    - Raw-only VCS/cwd context matching `~/.bashrc` and `~/.local/bin/opencode` (preserved in raw `otel.otel_traces`, stripped from canonical by `FilterResource`): `process.working_directory`, `vcs.repository.name`, `vcs.ref.head.name`, `vcs.ref.head.revision`, `vcs.repository.url.full`.
- **Privacy guarantee:** The hook parses each JSONL line to extract step metadata only and never extracts or exports `content`, `thinking`, `lastUserInput`, `tool_calls[].args`, or raw `error` strings. Neither raw nor canonical traces carry prompt text, tool arguments, tool outputs, or error details.

### 2. Connector Support (`otel-agent-trace-connector`)

- Route through the existing GenAI-semconv traces edge (`connector/codingagentconnector/internal/genai/normalizer.go`) by adding `"antigravity.otel"` to `scopePrefixes`.
- **Zero new packages, zero new config keys, zero vocabulary changes.** The existing GenAI normalizer already:
  - Renames `invoke_agent` → `invoke_agent antigravity`, `chat` → `chat <model>`, `execute_tool` → `execute_tool <tool>`.
  - Keeps all emitted canonical `gen_ai.*` keys and stamps `coding_agent.source=native`, `coding_agent.source.scope=antigravity.otel`, `coding_agent.client.name=antigravity`, `coding_agent.client.version=<ver>`.
  - Strips any non-canonical attributes/events (`content.Strip`) and filters resource attributes (`canonical.FilterResource`).
- Pin the wire shape with committed hook-generated raw + canonical fixtures (`internal/genai/testdata/antigravity-raw.otlp.json` and `antigravity-canonical.otlp.json`, annotated as synthetic/hook-generated in the test tables) exercised by `internal/genai/normalizer_test.go`, `internal/genai/conformance_test.go`, and `connector/codingagentconnector/conformance_test.go`.
- Wire `python3 -m unittest discover -s examples/antigravity-hook -v` into both `scripts/check.sh` and `.github/workflows/ci.yml` so both the Python hook suite and the Go conformance fixtures run as a real CI gate.
- Document full signal coverage and caveats in `docs/harnesses/genai-scopes.md`, `docs/canonical-attributes.md`, `docs/harnesses.md`, `docs/otel-signals.md`, `README.md`, `connector/codingagentconnector/README.md`, `docs/design.md`, and `docs/architecture.html`.

### 3. Workstation Install & `vmubtkube-a` Rollout

- Install `examples/antigravity-hook/agy_otel_hook.py` into `~/.local/opt/agy-otel/agy_otel_hook.py` (symlink) and register the `Stop` hook in `~/.gemini/config/hooks.json`, then smoke-test with `agy --log-file ...` **before** opening the PR so the documented setup is proven live.
- Merge the connector PR, cut a release tag (`v0.10.0` or `v0.10.0-beta.1` per maintainer preference) so GoReleaser publishes `ghcr.io/nijave/otel-agent-trace-connector:<tag>`, bump `otel-agent-trace-connector.yaml` in `vmubtkube-a`, document `agy` setup in `vmubtkube-a/docs/coding-agent-traces.md`, and verify both raw and canonical traces in ClickHouse.

## Known Limitations (Explicitly Recorded in Matrix Docs)

- **Hook-based, not native OTel:** Traces emit only when `Stop` fires (a hard `SIGKILL` of `agy` skips `Stop` until a later `Stop` fires for that conversation).
- **At-least-once delivery on network/cursor failure:** If an HTTP POST lands at the collector but the response is lost or the cursor write fails, the next `Stop` re-POSTs the same turn with deterministic IDs; ClickHouse does not deduplicate token sums across duplicate rows.
- **Forced `Stop` continuations split traces:** If another `Stop` hook returns `"continue"`, the continuation slice exports as a separate `invoke_agent` root in a new trace (token sums stay accurate; root/turn counts increment).
- **Full transcript scan per `Stop`:** Each `Stop` reads `transcript.jsonl` from line 1 (~90 ms for a 4.8 MB / 40k-step transcript); acceptable today and simple to switch to byte-offset seeking if long sessions ever feel slow.
- **Missing upstream fields in `transcript.jsonl`:** No per-request cost (`coding_agent.usage.cost`), no TTFT (`gen_ai.response.time_to_first_chunk`), no cache-write tokens (`gen_ai.usage.cache_write.input_tokens`), no reasoning-token split (`gen_ai.usage.reasoning.output_tokens`), and no tool call IDs (`gen_ai.tool.call.id`).
- **Timestamp granularity:** `transcript.jsonl` `created_at` timestamps have 1-second resolution; span durations are second-granularity approximations.
- **No paid CI E2E stack:** `agy` requires interactive Google authentication; Python hook unit tests + committed Go fixtures (both running in CI) are the CI gate (same fixture-only stance as Cursor).
