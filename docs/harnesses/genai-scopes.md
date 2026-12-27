# GenAI-semconv emitters — OpenTelemetry signal reference

The GenAI edge claims groups whose scopes match the prefixes
`opentelemetry.instrumentation.openai_v2`, `opentelemetry.util.genai`,
`strands.telemetry`, `github.copilot`, and `antigravity.otel`. Most keys from these emitters
arrive already canonical; the edge remaps the few divergent spellings
(`gen_ai.system`, legacy prompt/completion token counts, Strands' underscore
cache counters and millisecond TTFT key, the pre-rename `cache_creation`
dotted spelling) and strips everything outside the vocabulary. See
[canonical attributes](../canonical-attributes.md) for the shared vocabulary
and the policy behind it.

## Signal support

| Signal  | openai-v2 / util-genai | strands.telemetry | github.copilot | antigravity.otel |
| ------- | ----------------------- | ------------------ | --------------- | ----------------- |
| Traces  | native | native | native | via `Stop` hook (`examples/antigravity-hook`) |
| Logs    | `gen_ai.client.inference.operation.details` log events (opt-in in util-genai 1.1b0; on with an enabled logger in 1.4b0) | none | Copilot runtime: none; VS Code Local harness: OTLP log records | none |
| Metrics | native (GenAI-semconv histograms) | native (in-tree `MetricsClient`) | native (runtime and VS Code Local harness) | none |

Connector support for all four emitter families: traces edge (see
[docs/otel-signals.md](../otel-signals.md)). Last wire verification: Copilot
CLI 1.0.100, strands-agents 1.61.1 and opentelemetry-instrumentation-openai-v2
2.4b0 with opentelemetry-util-genai 1.1b0 (2026-10-19); `agy` 1.5.19
(2026-11-28). Newer versions had a source and docs review only on 2026-12-25;
see Sources and [open follow-ups](../follow-ups.md).

## Traces

### Native support

Four of the five scopes come from native OTel tracers; `antigravity.otel` is
emitted by the reference `Stop`-hook script
(`examples/antigravity-hook/agy_otel_hook.py`), because `agy` has no built-in
OTLP exporter. `opentelemetry-instrumentation-openai_v2` and
`opentelemetry-util-genai` emit standard GenAI-semconv spans from any Python
app instrumenting the OpenAI SDK. `strands.telemetry.tracer` emits spans from
the Strands Agents SDK's own tracer. `github.copilot` is the default scope of
the Copilot runtime (Copilot CLI since v1.0.4, the GitHub Copilot app, and VS
Code Copilot sessions on Agent Host or extension-hosted), which stamps
`invoke_agent`/`chat`/`execute_tool` spans and records hooks as span events.
VS Code's deprecated Local harness is a different emitter: its scope is its
service name (`copilot-chat` by default), so this edge does not claim it.

### Connector mapping

On every scope in this file, the span status code passes through and the status
message drops, as do the `exception.message` and `exception.stacktrace` event
attributes: all three are free-form error text that can hold tool output.

Status is one of **kept** (already canonical, passes through), **mapped**
(remapped onto the canonical key), **dropped** (deliberately removed;
recoverable only via a raw preservation pipeline branch), or **not provided**
(the source never emits a raw key that would map there). Kept and mapped rows
carry a parenthetical naming any wire condition under which the key is
absent. Kept keys appear only on the spans the producer stamps — this edge
never synthesizes values. Scopes that do not match the five prefixes drop
from a claimed group — spans on unmatched scopes riding along in the same
resource group never reach canonical output; the raw pipelines preserve the
originals.

#### opentelemetry-instrumentation-openai_v2

Scope `opentelemetry.instrumentation.openai_v2`. Upstream renamed the
package to `opentelemetry-instrumentation-genai-openai`, developed in
`open-telemetry/opentelemetry-python-genai` (the copy in
opentelemetry-python-contrib now receives only security patches); this scope
covers only the old package (see the renamed package's section below).

`opentelemetry-instrumentation-openai-v2` 2.4b0 is still the latest release
of the old package. It requires `opentelemetry-util-genai>=0.4b0.dev` with no
upper bound, but imports `opentelemetry.util.genai.instruments`, which
util-genai 1.2b0 removed. An unpinned install therefore fails at import; pin
`opentelemetry-util-genai==1.1b0`.

With that pin, the old package emits chat spans on the util-genai scope:
opentelemetry-util-genai 1.0b0 removed the `OTEL_SEMCONV_STABILITY_OPT_IN`
gate, so `is_experimental_mode()` always returns true and openai-v2 2.4b0
always takes its latest-conventions path, routing chat completions through
`TelemetryHandler` (scope `opentelemetry.util.genai.handler`). The pinned
capture shows this: both of its runs arrive on that scope with
`gen_ai.provider.name` and no `gen_ai.system` — the second run set the opt-in
and still landed identically, which is why the e2e stack now runs the agent
once, as `openai-adhoc`. With util-genai
≥1.0b0 this scope carries only embeddings spans. Chat spans on
this scope, stamped with the semconv v1.30.0 legacy `gen_ai.system`, need
util-genai older than 1.0b0 without the opt-in.

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `gen_ai.operation.name` | all | `gen_ai.operation.name` | kept |
| `gen_ai.provider.name` | all | `gen_ai.provider.name` | kept (absent on legacy-mode spans, which emit `gen_ai.system` instead — see the next row) |
| `gen_ai.system` | all (legacy mode: util-genai <1.0b0 without the opt-in) | `gen_ai.provider.name` | mapped (copied when the dotted key is absent, then removed; a span carrying neither emits no provider) |
| `gen_ai.request.model` | chat, embeddings | `gen_ai.request.model` | kept (absent when the call passes no model) |
| `gen_ai.request.max_tokens` | chat | `gen_ai.request.max_tokens` | kept (only when the caller sets `max_tokens`) |
| `gen_ai.response.finish_reasons` | chat | `gen_ai.response.finish_reasons` | kept |
| `gen_ai.response.id` | chat | `gen_ai.response.id` | kept |
| `gen_ai.response.model` | chat, embeddings | `gen_ai.response.model` | kept |
| `gen_ai.usage.input_tokens` | chat, embeddings | `gen_ai.usage.input_tokens` | kept (absent for streamed chat completions without `stream_options.include_usage`; the edge never invents counts) |
| `gen_ai.usage.output_tokens` | chat | `gen_ai.usage.output_tokens` | kept (same streaming condition) |
| `server.address` / `server.port` | chat, embeddings | `server.address` / `server.port` | kept (absent when the OpenAI client's `base_url` is neither an `httpx.URL` nor a string; `server.port` also absent for port 443) |
| TTFT (either spelling) | chat | — | not provided (openai-v2 2.4b0 records no TTFT on spans or metrics; its stream wrapper never reports chunks to util-genai) |
| `gen_ai.usage.total_tokens` | chat | `gen_ai.usage.total_tokens` | not provided |
| `gen_ai.usage.cache_read.input_tokens` / `cache_creation` / `cache_write` | chat | — | not provided |
| `gen_ai.usage.reasoning.output_tokens` | chat | — | not provided |

#### opentelemetry-util-genai

Scope `opentelemetry.util.genai.handler` (and sub-scopes below
`opentelemetry.util.genai`). From 1.2b0, `TelemetryHandler` uses this scope
only when the caller passes no `instrumentation_scope_name`; a caller that
passes its own name outside these prefixes is not claimed. openai-v2 2.4b0
chat spans arrive here with the chat keys listed above. The pinned capture
(util-genai 1.1b0) carries none of `server.address` or `server.port`, against
openai 3.35.1. Direct util-genai users can also set the keys below. "≥1.2b0"
or "1.4b0" marks a key that the pinned 1.1b0 does not emit there (source
review of the release tags on 2026-12-25, not a wire capture):

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `gen_ai.request.stream` | chat; fetch_response and client invoke_agent (1.4b0) | same | kept (absent unless the call is streamed through util-genai's shared stream wrappers or the caller sets it; openai-v2 2.4b0 does neither) |
| `gen_ai.response.time_to_first_chunk` | chat | same | kept (absent unless a stream chunk is recorded, by the shared stream wrappers or, ≥1.2b0, `record_stream_chunk()`; openai-v2 2.4b0 records none) |
| `gen_ai.request.reasoning.level` | chat | same | kept (≥1.2b0; absent unless the instrumentation sets it) |
| `gen_ai.conversation.id` | chat, invoke_workflow (≥1.2b0); execute_tool (1.4b0) | same | kept (absent unless the caller sets it or an enclosing invocation does) |
| `gen_ai.usage.cache_read.input_tokens` | chat, invoke_agent | same | kept (absent unless the instrumentation sets it, and ≥1.2b0 omits zero on chat; openai-v2 2.4b0 does not set it) |
| `gen_ai.usage.cache_write.input_tokens` | chat, invoke_agent | same | kept (≥1.2b0; absent when unset or zero on chat) |
| `gen_ai.usage.cache_creation.input_tokens` | chat, invoke_agent | `gen_ai.usage.cache_write.input_tokens` | mapped (absent ≥1.2b0, which emits `cache_write`; in 1.1b0 absent unless the instrumentation sets it) |
| `gen_ai.usage.reasoning.output_tokens` | chat | same | kept (absent unless the instrumentation sets it) |
| `gen_ai.agent.id` / `name` / `version`, `gen_ai.conversation.id` | invoke_agent | same | kept (absent unless the caller sets them) |
| `gen_ai.tool.name` / `gen_ai.tool.call.id` / `gen_ai.tool.type` | execute_tool | same | kept (absent unless the caller sets them) |
| `gen_ai.agent.name` | execute_tool | same | kept (≥1.2b0; absent unless the caller sets it) |
| `gen_ai.system` | all | `gen_ai.provider.name` | mapped (absent on 1.1b0 and later, which never emit it; covers older emitters; removed after copy, and the dotted key wins when already present) |
| `gen_ai.usage.prompt_tokens` | chat | `gen_ai.usage.input_tokens` | mapped (absent on 1.1b0 and later; dedupe: only when the current key is absent) |
| `gen_ai.usage.completion_tokens` | chat | `gen_ai.usage.output_tokens` | mapped (absent on 1.1b0 and later; dedupe: only when the current key is absent) |
| `gen_ai.usage.{text,image,audio}.*_tokens` | chat | — | dropped (≥1.2b0 per-modality breakdown, outside the vocabulary) |
| `gen_ai.response.service_tier` | chat | `coding_agent.request.service_tier` | mapped (≥1.4b0; absent when the response reports no tier; this edge maps the key from any claimed scope) |
| `gen_ai.request.service_tier` | chat | — | dropped (≥1.4b0; the requested tier, not the one that served) |
| `gen_ai.tool.description` | execute_tool | — | dropped |
| `gen_ai.tool.definitions` / `gen_ai.system_instructions` | invoke_agent, chat | — | dropped (content behind the capture opt-in) |
| `gen_ai.tool.call.arguments` / `gen_ai.tool.call.result` | execute_tool | — | dropped (content) |
| `gen_ai.input.messages` / `gen_ai.output.messages` | all | — | dropped (content; log-event mode never reaches this edge) |

From 1.4b0, `invoke_workflow` spans carry the workflow name as
`gen_ai.agent.name`, which the edge keeps. It does not rename those spans.

#### opentelemetry-instrumentation-genai-openai

Scope `opentelemetry.instrumentation.genai.openai` (1.2b0 and later; 1.1b0 used
the util-genai scope above), claimed by exact name. The statuses come from
source and an offline run of 1.4b0 against a mock server (2026-12-25), not a
live capture. Its spans carry the util-genai keys above plus these:

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `gen_ai.request.temperature` / `seed` / `stop_sequences` | chat | — | dropped |
| `gen_ai.embeddings.dimension.count` | embeddings | — | dropped |
| `openai.response.system_fingerprint` / `openai.api.type` | chat | — | dropped |

#### strands.telemetry

Scope `strands.telemetry.tracer`. Strands exports prompt/completion content
as span events by default; this edge strips those events.

Last verified 2026-12-25 against the Python SDK source and docs at
`python/v1.71.0`. This was a source and docs review, not a wire capture: the
pinned capture and e2e image are still 1.61.1. Upstream now lives in
`strands-agents/harness-sdk`.

Headline coverage caveats:

- **Python SDK only.** The TypeScript and Rust SDKs name their tracer scope
  from `OTEL_SERVICE_NAME` (default `strands-agents`), so this edge's
  `strands.telemetry` prefix does not claim their spans under that default.
- **Missing tool spans.** Since 1.62.0, a tool call that a middleware
  short-circuits, or a rejected background dispatch, records no span.
- **Conditional usage.** A chat span that ends in an exception or cancellation
  carries no usage. An `invoke_agent` span carries none when the invocation
  ends in an error, or (since 1.67.0) with `gen_ai_usage_on_model_spans_only`
  in `OTEL_SEMCONV_STABILITY_OPT_IN`.
- **Disabled telemetry.** Since 1.70.0, `OTEL_SDK_DISABLED=true` or
  `STRANDS_OTEL_DISABLED=true` turns off Strands spans and metrics.

Strands chooses its spelling with `OTEL_SEMCONV_STABILITY_OPT_IN`. By
default it stamps `gen_ai.system`. With `gen_ai_latest_experimental` it
stamps `gen_ai.provider.name` instead, which passes through, and it stops
dual-emitting the underscore cache variants. Two spans bypass this choice:
`execute_structured_output` stamps `gen_ai.system` in both modes, and
`decision` (since 1.63.0, `DecisionModel` calls) stamps neither key.

Prompt-cache usage: since 1.54.0 (sdk-python#3964) the tracer stamps the
dotted spellings (`cache_read.input_tokens`, `cache_creation.input_tokens`)
and, in default mode, also the underscore variants
(`cache_read_input_tokens`, `cache_write_input_tokens`). The pinned 1.61.1
capture is the first fixture with all four, on `chat` and `invoke_agent`
alike. The canonical spellings land as they are, the underscore and
pre-rename variants remap onto them, and no duplicate survives.

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `gen_ai.system` | all except `decision` | `gen_ai.provider.name` | mapped (value `strands-agents`; absent under `gen_ai_latest_experimental`, where `gen_ai.provider.name` arrives directly and passes through, except on `execute_structured_output`; `decision` spans carry neither) |
| `gen_ai.usage.input_tokens` / `output_tokens` | chat, invoke_agent, decision | same | kept (absent on a chat span that ends in an exception or cancellation; absent on `invoke_agent` after an error or under `gen_ai_usage_on_model_spans_only`; absent on `decision` when the model reports no usage). `input_tokens` includes cached tokens: Strands releases with `_total_prompt_tokens` (1.61.1 has it) send it that way. When `total_tokens` shows the cache counted on top of input and output (Bedrock on older releases), the edge adds the cache counters. Not detectable: the Anthropic provider before 1.58, whose `total_tokens` also leaves the cache out, so its count stays uncached |
| `gen_ai.usage.prompt_tokens` | chat, invoke_agent | `gen_ai.usage.input_tokens` | dropped (duplicate of the current key; dedupe maps it only when absent, then removes it) |
| `gen_ai.usage.completion_tokens` | chat, invoke_agent | `gen_ai.usage.output_tokens` | dropped (same dedupe) |
| `gen_ai.usage.total_tokens` | chat, invoke_agent | `gen_ai.usage.total_tokens` | kept (absent under the same `chat` and `invoke_agent` conditions as above) |
| `gen_ai.usage.cache_read.input_tokens` | chat, invoke_agent | same | kept (on `chat` only when the model reports cache-read usage; `invoke_agent` defaults it to 0 whenever it carries usage, so it is absent after an error or under `gen_ai_usage_on_model_spans_only`; the underscore duplicate drops) |
| `gen_ai.usage.cache_read_input_tokens` | chat, invoke_agent | `gen_ai.usage.cache_read.input_tokens` | mapped (underscore variant, default mode only, absent whenever the span carries no usage; dedupe maps it only when the canonical spelling is absent, which never happens in 1.61.1) |
| `gen_ai.usage.cache_write_input_tokens` | chat, invoke_agent | `gen_ai.usage.cache_write.input_tokens` | mapped (underscore variant, default mode only, absent whenever the span carries no usage; Strands never sends the canonical spelling, so in default mode this variant populates the key) |
| `gen_ai.usage.cache_creation.input_tokens` | chat, invoke_agent | `gen_ai.usage.cache_write.input_tokens` | mapped (pre-rename dotted spelling; remaps only when the canonical key is absent, then drops — the underscore write variant fills it first in default mode; under `gen_ai_latest_experimental` this is the only source; on `chat` only when the model reports cache-write usage; absent on `invoke_agent` after an error or under `gen_ai_usage_on_model_spans_only`) |
| `gen_ai.server.time_to_first_token` | chat | `gen_ai.response.time_to_first_chunk` | mapped (milliseconds → seconds, double; double or numeric-string values coerce, truncating fractional milliseconds; the legacy key drops after the copy; absent when the chat ends in an exception or the model reports no time-to-first-byte) |
| `gen_ai.server.request.duration` | chat | — | dropped (only when the model reports latency; absent in the pinned capture) |
| `gen_ai.event.start_time` / `end_time` | all | same | kept (absent on `execute_structured_output` and `decision` spans) |
| `gen_ai.response.finish_reasons` | chat | same | kept (since 1.70.0, a one-item array holding the Strands stop reason, e.g. `end_turn`; absent when the chat ends in an exception or cancellation, and in the pinned 1.61.1 capture) |
| `gen_ai.response.service_tier` | chat | `coding_agent.request.service_tier` | mapped (absent when the span carries none, as in the pinned 1.61.1 capture) |
| `gen_ai.request.service_tier` | chat | — | dropped (the requested tier, not the one that served) |
| `error.type` | failed spans | — | dropped (since 1.70.0; the exception class name; the span status code survives) |
| `gen_ai.request.model` | chat, invoke_agent | `gen_ai.request.model` | kept (absent when the model config names no model ID) |
| `gen_ai.agent.name` | invoke_agent, execute_structured_output | `gen_ai.agent.name` | kept |
| `gen_ai.agent.id` | execute_structured_output | `gen_ai.agent.id` | kept |
| `gen_ai.tool.call.id` / `gen_ai.tool.name` / `gen_ai.tool.status` | execute_tool | same | kept (`status` is absent when the call ends without a result; see the missing-tool-span caveat) |
| `event_loop.cycle_id` / `parent_cycle_id` | execute_event_loop_cycle | — | dropped |
| `gen_ai.agent.tools` | invoke_agent | — | dropped (content) |
| `gen_ai.tool.description` / `json_schema` | execute_tool | — | dropped (content) |
| `gen_ai.decision.*` | decision | — | dropped (question keys, answers, latency) |
| `strands.cancellation.type` / `strands.tool.backgrounded` | cancelled spans / execute_tool | — | dropped |
| `gen_ai.usage.reasoning.output_tokens` | — | `gen_ai.usage.reasoning.output_tokens` | not provided |

Span-name renames: `chat` gains the model suffix (`chat <model>`) when the
model attribute is present; `invoke_agent` renames by agent name and
`execute_tool` by tool name (`execute_tool <tool>`). Other operations
(`execute_event_loop_cycle`, `execute_hook`, `embeddings`, `decision`) keep their wire
names. The rename rule applies to every family in this edge, Copilot
included — the pinned CLI capture's `execute_tool bash bash` becomes
`execute_tool bash` — and a span without its subject attribute keeps the bare
wire name.

#### github.copilot

Scope `github.copilot` (prefix match tolerates sub-scopes). Covers the Copilot
runtime shared by Copilot CLI, the GitHub Copilot app, and VS Code Copilot
sessions on Agent Host or extension-hosted. The default `service.name` is
`github-copilot`. `COPILOT_OTEL_SOURCE_NAME` overrides the scope name; any value
outside the prefix leaves the spans unclaimed by this edge.

Headline caveats:

- **VS Code Local harness is not claimed.** The `copilot-chat` extension names
  its tracer after its service name (`copilot-chat` by default), not
  `github.copilot`. This covers its foreground agent, its
  `invoke_agent copilotcli` wrapper span, and its Claude agent spans. A claimed
  runtime span under that wrapper keeps a parent span ID that canonical output
  does not contain. The same applies to the Agent Host's
  `vscode.agent_host.session` anchor if it carries no `gen_ai.operation.name`
  (not checked).
- **`github.copilot.cost` is not money.** GitHub documents it as a per-request
  model multiplier used for billing, so the edge drops it and Copilot spans
  carry no `coding_agent.usage.cost`.

Wire drift: the pinned capture is a Copilot CLI 1.0.100 BYOK run against an
OpenAI-compatible provider. Against the 1.0.80 capture it stopped stamping
`gen_ai.agent.id`, `gen_ai.agent.version`, `gen_ai.request.model`,
`gen_ai.usage.cache_read.input_tokens` and
`gen_ai.usage.reasoning.output_tokens` on the `invoke_agent` root, and it added
`github.copilot.initiator` on `chat` plus `process.executable.name` and
`process.exit.code` on `execute_tool`. All three additions fall outside the
vocabulary, so they drop.

The latest stable release at the 2026-12-25 review is 1.0.129, checked against
GitHub's docs and the strings in its native runtime, not against a capture.
Statuses marked "pinned capture" describe 1.0.100.

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `gen_ai.provider.name` | all | `gen_ai.provider.name` | kept (absent when the producer omits it: the runtime stamps it on `execute_tool` only when available; the pinned 1.0.100 capture carries it on every span) |
| `gen_ai.conversation.id` | all | `gen_ai.conversation.id` | kept (absent when the producer omits it; the pinned 1.0.100 CLI capture carries it on `invoke_agent`, `chat` and `execute_tool`) |
| `gen_ai.agent.name` | invoke_agent | `gen_ai.agent.name` | kept (the rename subject for `invoke_agent <agent>`; absent when the producer omits it — the pinned 1.0.100 BYOK CLI capture does, leaving the bare `invoke_agent` name) |
| `gen_ai.request.model` | chat, invoke_agent | same | kept (absent on `invoke_agent` when the producer omits it; the pinned 1.0.100 capture carries it on chat only) |
| `gen_ai.request.max_tokens` | chat | same | not provided (the runtime reference lists no such key; only the unclaimed Local harness documents it) |
| `gen_ai.request.stream` | chat | same | kept (streaming requests only) |
| `gen_ai.request.reasoning.level` | chat | same | kept (since 1.0.64, only when the user sets a reasoning effort; absent in the pinned capture) |
| `gen_ai.response.finish_reasons` | chat, invoke_agent | same | kept |
| `gen_ai.response.id` / `model` | chat | same | kept |
| `gen_ai.response.service_tier` | chat | `coding_agent.request.service_tier` | mapped (absent when the span carries none, as in the pinned 1.0.100 capture) |
| `gen_ai.request.service_tier` | chat | — | dropped (the requested tier, not the one that served) |
| `gen_ai.response.time_to_first_chunk` | chat | `gen_ai.response.time_to_first_chunk` | kept (seconds, double; streaming requests only) |
| `copilot_chat.time_to_first_token` | chat | `gen_ai.response.time_to_first_chunk` | mapped (milliseconds → seconds, double, coerced the same way as the Strands legacy key; the canonical key wins when present; absent from every claimed surface by default, because only the Local harness emits it) |
| `gen_ai.usage.input_tokens` / `output_tokens` | chat, invoke_agent | same | kept (`input_tokens` includes cached tokens: Copilot CLI 1.0.100 sent 153 for 3 uncached, 100 cache-read and 50 cache-write tokens from a mock Anthropic provider on 2026-12-25) |
| `gen_ai.usage.cache_read.input_tokens` | chat, invoke_agent | same | kept (only on requests that hit prompt cache; absent on `invoke_agent` in the pinned 1.0.100 capture, whose root carries none) |
| `gen_ai.usage.cache_write.input_tokens` | chat, invoke_agent | same | kept (the runtime's spelling; absent when the wire reports no cache writes, as in the pinned capture) |
| `gen_ai.usage.cache_creation.input_tokens` | chat, invoke_agent | `gen_ai.usage.cache_write.input_tokens` | mapped (pre-rename spelling; absent from the runtime since at least 1.0.100, only the unclaimed Local harness still emits it) |
| `gen_ai.usage.reasoning.output_tokens` | chat, invoke_agent | same | kept (only when the model reports reasoning tokens for that turn, and absent on `invoke_agent` when the producer does not sum them — the pinned 1.0.100 capture carries it on chat only) |
| `gen_ai.usage.reasoning_tokens` | chat | `gen_ai.usage.reasoning.output_tokens` | mapped (legacy spelling, used only when the dotted key is absent; absent from every claimed surface by default, because only the Local harness documents it) |
| `gen_ai.usage.text.*` / `image.*` | not verified | — | dropped (in the 1.0.129 runtime, not in 1.0.100; undocumented, emission condition not verified) |
| `gen_ai.agent.id` / `agent.version` | invoke_agent | same | kept (absent when the producer does not stamp them: the pinned 1.0.100 CLI capture omits both, 1.0.80 stamped `github.copilot.default`; the current reference lists `agent.id` when known and `agent.version` falling back to the runtime version) |
| `gen_ai.agent.description` | invoke_agent | — | dropped |
| `gen_ai.tool.call.id` / `gen_ai.tool.name` / `gen_ai.tool.type` | execute_tool | same | kept |
| `gen_ai.tool.description` | execute_tool | — | dropped |
| `server.address` / `server.port` | chat, invoke_agent | same | kept (absent on subagent `invoke_agent` spans) |
| `github.copilot.cost` | chat, invoke_agent | — | dropped (a per-request model billing multiplier, not a dollar cost) |
| `github.copilot.nano_aiu` | chat, invoke_agent | — | dropped |
| `github.copilot.turn_id` / `interaction_id` | chat | — | dropped |
| `github.copilot.server_duration` | chat | — | dropped |
| `github.copilot.turn_count` | invoke_agent | — | dropped (session bookkeeping, not per-response token accounting) |
| `github.copilot.git.branch` / `repository` / `commit_sha`, `github.copilot.github.org` | invoke_agent | — | dropped (infrastructure identifiers, not operational signal) |
| `github.copilot.context.custom_agent_names` / `mcp_server_names` / `skills` | invoke_agent | — | dropped |
| `github.copilot.agent.type` | invoke_agent | — | dropped (`builtin`, `custom`, or `plugin`) |
| `github.copilot.tool.parameters.*` | execute_tool | — | dropped (tool parameters; some are content) |
| `github.copilot.hook.decision` / `duration` / `tool_names` | execute_hook | — | dropped |
| `github.copilot.initiator` | chat | — | dropped (names the turn's initiator — `user` or `agent`) |
| `process.executable.name` / `process.exit.code` | execute_tool | — | dropped (process bookkeeping for the tool call, not tool identity) |
| `copilot_chat.*` | invoke_agent, chat, execute_hook | — | dropped (Local harness legacy namespace, e.g. `repo.remote_url`, `turn_count`, `hook_input`; `time_to_first_token` is the one member that maps) |
| `user.name` | invoke_agent | — | dropped (identity capture; Agent Host preserves it on runtime spans when the runtime emits it) |
| `enduser.pseudo.id` | invoke_agent | `coding_agent.user.id` | mapped (only when `capture_identity` is on; absent on other span types) |
| span events (e.g. `github.copilot.user.message`, `session.usage_info`, `session.shutdown`, `hook.start`, `sandbox.enforcement_state`, `gen_ai.client.operation.exception`) | invoke_agent, chat, execute_tool | event names survive, attributes stripped to the vocabulary | kept as bare events (`session.usage_info` carries `github.copilot.current_tokens` / `token_limit` / `messages_length`, which drop) |

#### antigravity.otel

Scope `antigravity.otel` (emitted by `examples/antigravity-hook/agy_otel_hook.py`,
wired on `agy`'s synchronous `Stop` hook in `~/.gemini/config/hooks.json`).
Headline caveats:

- **Hook-based, not native OTel:** Antigravity CLI (`agy` 1.6.4) documents no
  built-in OTLP exporter. The hook reads unread entries from `transcript.jsonl`
  (`transcriptPath`) on `Stop`; a hard kill (`SIGKILL`) skips `Stop` until a
  later `Stop` fires for that conversation.
- **At-least-once delivery & split continuations:** If an HTTP POST lands at
  the collector before a lost response or cursor-write failure, the next `Stop`
  re-POSTs with deterministic IDs (ClickHouse does not dedupe token sums). If
  another `Stop` hook returns `"continue"`, the continuation exports as a
  separate `invoke_agent` trace (token sums stay accurate; root counts
  increment).
- **Undocumented transcript schema:** the official hooks reference documents
  the `transcriptPath` file location, not the fields of its steps. The
  transcript statements below come from the 1.5.19 inspection; they were not
  re-checked on 1.6.4.
- **The hook sends uncached input:** it copies `agy`'s `input_tokens` as is, and
  the connector adds `cache_read.input_tokens` to it. A consumer that takes the
  hook's output without the connector gets a count without cache reads.
- **1-second timestamp resolution & missing upstream fields:** `transcript.jsonl`
  records `created_at` at 1-second granularity and carries no cost, TTFT,
  cache-write tokens, reasoning-token split, or tool call IDs.

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `gen_ai.operation.name` | all | `gen_ai.operation.name` | kept |
| `gen_ai.provider.name` | all | `gen_ai.provider.name` | kept (stamped `google` by the hook) |
| `gen_ai.conversation.id` | all | `gen_ai.conversation.id` | kept |
| `gen_ai.agent.name` | invoke_agent | `gen_ai.agent.name` | kept (`antigravity`; renames root to `invoke_agent antigravity`) |
| `gen_ai.request.model` / `gen_ai.response.model` | chat | same | kept (absent when the transcript `PLANNER_RESPONSE` step omits `model`) |
| `gen_ai.response.finish_reasons` | chat | same | kept (only when `PLANNER_RESPONSE.status == "DONE"`: `["tool_calls"]` or `["stop"]`; absent on `ERROR` steps) |
| `gen_ai.response.service_tier` / `gen_ai.request.service_tier` | chat | `coding_agent.request.service_tier` | not provided (the hook sets neither) |
| `gen_ai.usage.input_tokens` | chat | same | mapped: the wire count is uncached, so `cache_read.input_tokens` is added (absent when the step omits a valid integer `input_tokens`) |
| `gen_ai.usage.output_tokens` | chat | same | kept (absent when the step omits a valid integer `output_tokens`) |
| `gen_ai.usage.cache_read.input_tokens` | chat | same | kept (absent when the step omits a valid integer `cache_read_tokens`) |
| `gen_ai.tool.name` / `gen_ai.tool.type` | execute_tool | same | kept (paired in order from `PLANNER_RESPONSE.tool_calls` to following `GENERIC` steps; truncated tool batches cap at `min(len(tool_calls), len(generic_steps))`) |
| `vcs.repository.name` (resource) | resource | `vcs.repository.name` | kept (not controlled by `capture_identity`; kept even when it is off) |
| `process.working_directory`, other `vcs.*` (resource) | resource | — | dropped from canonical output by `FilterResource` (preserved in raw pipeline) |

#### Canonical usage keys with no GenAI-edge source

Across all five scopes there is no raw source for:

| Canonical key | Emitter | Status |
|---|---|---|
| `gen_ai.usage.total_tokens` | openai_v2, util-genai, copilot, antigravity.otel | not provided (Strands provides it) |
| `gen_ai.usage.cache_write.input_tokens` | openai_v2, antigravity.otel | not provided (util-genai ≥1.2b0 emits `cache_write` directly; util-genai 1.1b0 can emit the pre-rename `cache_creation` spelling, which maps; Copilot emits the canonical key; Strands provides the underscore variant; the pinned Copilot capture carries none) |
| `gen_ai.usage.reasoning.output_tokens` | openai_v2, strands, antigravity.otel | not provided (Copilot provides it — directly, or via the legacy `reasoning_tokens` spelling this edge maps; util-genai can when the instrumentation sets it) |
| `gen_ai.response.time_to_first_chunk` | openai_v2, antigravity.otel | not provided (openai-v2 2.4b0 records no TTFT; `agy` transcripts carry no TTFT); util-genai provides it through its shared stream wrappers; Strands provides it via the mapped legacy server key; the Copilot runtime provides it directly (seconds, double) |
| `coding_agent.usage.cost` | all five | not provided (Copilot's `github.copilot.cost` is a billing multiplier, not a dollar cost) |
| `coding_agent.request.attempt` | all five | not provided (no emitter carries a per-request attempt or retry count) |
| `coding_agent.agent.parent_id` | all five | not provided (Copilot's `gen_ai.agent.id` names the agent; no emitter names a parent) |

#### Connector-written attributes

The connector writes these itself on every claimed span. A matched-scope
span without `gen_ai.operation.name` drops from canonical output: it cannot
be classified as a GenAI operation or carry the required canonical operation
key. The edge does not infer an operation from an arbitrary span name. Empty
scope and resource groups are omitted. Every surviving span receives the
connector-written provenance keys below:

- `coding_agent.source` = `native`
- `coding_agent.source.scope` = original scope name
- `coding_agent.client.name` = resource `service.name`
- `coding_agent.client.version` = resource `service.version` (when present)

## Logs

### Native support

The three emitter families diverge here:

- **openai-v2 / util-genai**: util-genai 1.1b0 (the version openai-v2 2.4b0
  works with) emits a
  `gen_ai.client.inference.operation.details` log record per inference when
  `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT` is `EVENT_ONLY` or
  `SPAN_AND_EVENT` (or `OTEL_INSTRUMENTATION_GENAI_EMIT_EVENT=true`) and the
  app supplies a `LoggerProvider`; prompt/completion content
  (`gen_ai.input.messages`, `gen_ai.output.messages`) rides those records.
  The default `NO_CONTENT` mode emits none, and the pinned capture has no
  log records. The attribute matrix above already notes this mode "never
  reaches this edge." util-genai 1.4b0 changes this: it emits that event
  whenever the logger is enabled, at DEBUG severity, ignores
  `OTEL_INSTRUMENTATION_GENAI_EMIT_EVENT`, and also logs an exception event
  when an operation fails. Content is still included only under
  `EVENT_ONLY` or `SPAN_AND_EVENT`.
- **strands.telemetry**: no OTel logs. The official docs state plainly that
  the Strands SDK uses Python's standard `logging` module (the TypeScript
  SDK likewise uses a plain console/Pino-compatible `Logger` interface) —
  no `LoggerProvider`, no OTel Logs API, no OTLP log exporter anywhere.
  Prompt/completion content instead rides span events
  (`gen_ai.user.message`, `gen_ai.assistant.message`,
  `gen_ai.tool.message`, `gen_ai.choice`, or
  `gen_ai.client.inference.operation.details` under
  `gen_ai_latest_experimental`) or an opt-in span-attribute mode
  (`gen_ai_span_attributes_only`).
- **github.copilot**: the Copilot runtime exports traces and metrics only;
  its lifecycle records are span events (`github.copilot.hook.start`,
  `gen_ai.client.operation.exception`). VS Code's Local harness also exports
  OTel log records through the Logs API, which its docs call "events"
  (`gen_ai.client.inference.operation.details`, `copilot_chat.session.start`,
  …).

### Connector mapping

Not consumed — the GenAI edge normalizes traces only; it does not claim any
emitter's logs or events signal.

## Metrics

### Native support

- **openai-v2 / util-genai**: native GenAI-semconv histograms
  `gen_ai.client.operation.duration` and `gen_ai.client.token.usage` (by
  `gen_ai.token.type`), recorded for chat and embeddings calls alike.
  util-genai 1.1b0 also defines `gen_ai.client.operation.time_to_first_chunk`
  and `gen_ai.client.operation.time_per_output_chunk`, recorded only by
  instrumentations that use its shared stream wrappers; openai-v2 2.4b0 does
  not, so it never records them. util-genai 1.4b0 (genai-openai 1.4b0)
  renames most of these; see [docs/metrics.md](../metrics.md).
- **strands.telemetry**: native, in-tree `MetricsClient`. Counters
  `strands.event_loop.cycle_count`, `strands.event_loop.start_cycle`/
  `end_cycle`, `strands.tool.call_count`/`success_count`/`error_count`;
  histograms `strands.event_loop.latency`,
  `strands.event_loop.cycle_duration`, `strands.tool.duration`,
  `strands.event_loop.input.tokens`, `strands.event_loop.output.tokens`,
  `strands.event_loop.cache_read.input.tokens`,
  `strands.event_loop.cache_write.input.tokens`,
  `strands.model.time_to_first_token`. The TS SDK uses different instrument
  names: `gen_ai.agent.*` plus `gen_ai.server.time_to_first_token`. In Python,
  `OTEL_SDK_DISABLED=true` or `STRANDS_OTEL_DISABLED=true` turns these metrics
  off (since 1.70.0).
- **github.copilot**: the runtime reference documents GenAI-convention metrics
  (`gen_ai.client.operation.duration`, `gen_ai.client.inference.duration`,
  `gen_ai.client.inference.operation.*_tokens`,
  `gen_ai.client.inference.usage.*_tokens`,
  `gen_ai.client.inference.time_to_first_chunk` /
  `time_per_output_chunk`, `gen_ai.invoke_agent.*`,
  `gen_ai.execute_tool.duration`, `gen_ai.invoke_workflow.duration`) and
  `github.copilot.*` vendor metrics (tool calls, agent turns, MCP server
  connections, lines changed, sandbox operations). It no longer lists
  `gen_ai.client.token.usage`. The Local harness documents
  `gen_ai.client.operation.duration`, `gen_ai.client.token.usage`, and
  `copilot_chat.*` extension metrics.

### Connector mapping

Not applicable — the connector only registers `logs-to-traces` and
`traces-to-traces` connector pipelines
(`connector/codingagentconnector/factory.go`); it does not process OTel
metrics for any emitter.

## Sources

- GenAI semantic conventions registry (`cache_creation` → `cache_write`
  rename in `changelog.d/440.breaking.md`):
  https://github.com/open-telemetry/semantic-conventions-genai/tree/547934afa90a34298441caf80c43b27255c3a292
  (verified 2026-10-19)
- `opentelemetry-instrumentation-openai-v2` 2.4b0 (`src/.../openai_v2/__init__.py`,
  `patch.py`, `utils.py`, `CHANGELOG.md`):
  https://github.com/open-telemetry/opentelemetry-python-contrib/tree/f691ef4b56a11cbeb772bd0c288e1faf4db757a9/instrumentation-genai/opentelemetry-instrumentation-openai-v2
  (verified 2026-10-19); move notice for the GenAI instrumentations:
  https://github.com/open-telemetry/opentelemetry-python-contrib/blob/main/instrumentation-genai/README.md
  (verified 2026-10-19)
- `opentelemetry-util-genai` 1.1b0 (`README.rst`, `CHANGELOG.md`,
  `src/opentelemetry/util/genai/`; `OTEL_SEMCONV_STABILITY_OPT_IN` removal in
  the 1.0b0 entry, #117):
  https://github.com/open-telemetry/opentelemetry-python-genai/tree/8476682703b0b72f107bc3b58998a77dacc0d1d3/util/opentelemetry-util-genai
  (verified 2026-10-19)
- `opentelemetry-util-genai` and `opentelemetry-instrumentation-genai-openai`
  1.1b0 through 1.4b0, source and changelogs at the release tags (source
  review on 2026-12-25, not a wire capture):
  https://github.com/open-telemetry/opentelemetry-python-genai/tree/012ae263f09669f2e01f8a73040ca3cade30c87b
  (1.4b0),
  https://github.com/open-telemetry/opentelemetry-python-genai/tree/14c76fee1a5270d194bfada07f711352a2d3aa4d
  (1.2b0, first release with the per-package scope name)
- Strands Agents `python/v1.71.0` source (`telemetry/`,
  `tools/executors/_executor.py`, `decisions/decision_model.py`,
  `agent/agent.py`; TS `strands-ts/src/telemetry/`; Rust
  `strands-rs/strands/src/telemetry/`):
  https://github.com/strands-agents/harness-sdk/tree/d6fa718a53526f8ee96624f2cd4eaabf3c7b6ec1
  (source review 2026-12-25; the pinned capture is 1.61.1); cache-attribute
  change: https://github.com/strands-agents/harness-sdk/pull/3964 (first
  released in python/v1.54.0)
- Strands logs and traces docs:
  https://strandsagents.com/docs/user-guide/sdk/observability-evaluation/logs/
  and https://strandsagents.com/docs/user-guide/sdk/observability-evaluation/traces/
  (checked 2026-12-25)
- GitHub Copilot OpenTelemetry reference (runtime attributes, metrics, events,
  variables; source and docs review, not a wire capture):
  https://github.com/github/docs/blob/4810584fb4e8cbac9a162cda0bdcad0b35de0dea/content/copilot/reference/enterprise-administrators/opentelemetry-reference.md
  (verified 2026-12-25)
- `@github/copilot-linux-x64` 1.0.100 and 1.0.129 npm packages, attribute-name
  strings in `prebuilds/linux-x64/runtime.node` (the runtime source is not
  public; a string shows the name exists, not when it is emitted; verified
  2026-12-25)
- GitHub Copilot CLI changelog (OTel in 1.0.4, hooks as span events in
  1.0.12, `gen_ai.request.reasoning.level` in 1.0.64, `copilot -p` export
  restored in 1.0.119):
  https://github.com/github/copilot-cli/blob/49a60cb4d6059c23a7b1d78e3a436dda4abc21b3/changelog.md
  (verified 2026-12-25)
- VS Code 1.151.1 Local harness tracer name and `service.name` default
  (`node/otelServiceImpl.ts`, `common/otelConfig.ts`):
  https://github.com/microsoft/vscode/tree/5333c1dd678257d8b3d71cbd683e0923ad2d3d0d/extensions/copilot/src/platform/otel
  (verified 2026-12-25); Agent Host behavior:
  https://github.com/microsoft/vscode/blob/5333c1dd678257d8b3d71cbd683e0923ad2d3d0d/src/vs/platform/agentHost/OTEL.md
- VS Code monitoring guide:
  https://github.com/microsoft/vscode-docs/blob/98fd20ed40dfda56a143a4f10fa7f244e70ad07a/docs/agents/guides/monitoring-agents.md
  (verified 2026-12-25)
- Traces attribute matrices: the pinned 2026-10-19 e2e captures (Copilot CLI
  1.0.100, strands-agents 1.61.1, openai-v2 2.4b0 with util-genai 1.1b0 and
  openai 3.35.1), committed as `internal/genai/testdata/*-raw.otlp.json`. The
  openai-adhoc capture holds both runs of the stack as it stood that day
  (`openai-adhoc-legacy` and `openai-adhoc-latest`); the stack now runs once as
  `openai-adhoc`, so those two service names live on only in the capture. The
  openai pin is in `e2e/openai-adhoc/requirements.txt` on main
  (https://github.com/nijave/otel-agent-trace-connector/blob/deac347387e1d290f3bfc7b74be2927c6122d066/e2e/openai-adhoc/requirements.txt)
- `docs/otel-signals.md` (refreshed 2026-08-29)
- `docs/metrics.md` (refreshed 2026-08-21)
- Antigravity CLI (`agy`) 1.5.19 built-in `hooks.md` customization docs, live
  `transcript.jsonl` wire inspection (verified 2026-11-28), and reference `Stop`
  hook `examples/antigravity-hook/agy_otel_hook.py` (committed synthetic
  fixtures `internal/genai/testdata/antigravity-{raw,canonical}.otlp.json`)
- Antigravity CLI 1.6.4 docs and changelog review, no wire capture (2026-12-25):
  https://github.com/google-antigravity/antigravity-cli/blob/1.6.4/CHANGELOG.md,
  and the unversioned pages https://antigravity.google/docs/hooks/,
  https://antigravity.google/docs/cli/reference/, and
  https://antigravity.google/docs/cli/headless/. OTLP export request, open on
  that date: https://github.com/google-antigravity/antigravity-cli/issues/366
