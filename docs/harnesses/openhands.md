# OpenHands — OpenTelemetry signal reference

OpenHands (`OpenHands/OpenHands`, formerly All-Hands-AI) runs on the
`software-agent-sdk` (Python), where native OTel lives via the Laminar SDK
(`lmnr`) as the OTel layer. The connector claims only groups carrying an
explicit OpenHands marker (a conversation-/agent-family span name or a
delegate metadata flag), then rewrites each trace as one
`invoke_agent openhands` root with reparented `chat <model>` and
`execute_tool <tool>` children. See
[canonical attributes](../canonical-attributes.md) for the shared vocabulary
and the policy behind it.

## Signal support

| Signal | Native support | Connector support |
| --- | --- | --- |
| Traces | native, via Laminar SDK (`lmnr`), scope `lmnr.tracer` | traces edge — this file's mapping |
| Logs | none | not applicable |
| Metrics | none exported (in-process only) | not applicable |

Last verified: Traces, Logs, and Metrics 2026-12-25 by source and docs review
of OpenHands SDK 1.73.1 and `lmnr` 0.7.67 (the newest release inside the SDK's
`lmnr>=0.7.60,<0.8.0` range; lmnr 0.9.x is outside it). This was not a wire
capture: the last live capture is 2026-10-19 on SDK 1.56.0 (see Sources).

## Traces

### Native support

OpenHands emits OTLP **traces** on scope `lmnr.tracer` (Laminar's SDK), with
LiteLLM-style attributes on LLM spans and conversation-level state in
`lmnr.association.properties.*`. The SDK turns tracing on when the
environment sets any of `LMNR_PROJECT_API_KEY`, `OTEL_ENDPOINT`,
`OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, or `OTEL_EXPORTER_OTLP_ENDPOINT`. The exporter assumes gRPC unless
`OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/protobuf` (or
`OTEL_EXPORTER=otlp_http`) selects HTTP
([`laminar.py`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/observability/laminar.py#L41-L46),
[`maybe_init_laminar`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/observability/laminar.py#L168-L261),
v1.73.1, checked 2026-12-25).

The main repo (`OpenHands/OpenHands`) is now Agent Canvas, a TypeScript web
app with an optional Electron desktop build and PostHog analytics
(`posthog-js`), not OTel. Tracing lives entirely in the SDK that Canvas
drives through the agent-server
([README](https://github.com/OpenHands/OpenHands/blob/1c8c6af540273c37ba3d576f98e2f6e8802b894c/README.md),
[`package.json`](https://github.com/OpenHands/OpenHands/blob/1c8c6af540273c37ba3d576f98e2f6e8802b894c/package.json#L52),
v1.60.0, checked 2026-12-25).

**Environment reaches the agent-server.** In the local Canvas stack (the
`agent-canvas` command and the Electron app, which imports the same launcher
in-process), the agent-server child starts with Canvas's own process
environment merged in, so OTLP variables set where Canvas starts reach the
SDK
([`spawnService`](https://github.com/OpenHands/OpenHands/blob/1c8c6af540273c37ba3d576f98e2f6e8802b894c/scripts/dev-with-automation.mjs#L737-L746),
[`startStack`](https://github.com/OpenHands/OpenHands/blob/1c8c6af540273c37ba3d576f98e2f6e8802b894c/electron/main.mjs#L669-L673),
v1.60.0, checked 2026-12-25). An app launched from a desktop launcher sees the desktop
session's environment, not a shell's.

The agent-server's Docker runtime, which runs each conversation in its own
container, forwards a named list of observability variables (`LMNR_*`,
`OTEL_*`, and `OPENHANDS_OBSERVABILITY_*`) that are set on the server into the
container
([`registry.py`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-agent-server/openhands/agent_server/docker_runtime/registry.py#L55-L80),
v1.73.1, checked 2026-12-25).

### Connector mapping

The connector claims only groups carrying an explicit OpenHands marker (a
conversation-/agent-family span name or a delegate metadata flag), then
rewrites each trace as one `invoke_agent openhands` root with reparented
`chat <model>` and `execute_tool <tool>` children.

#### Attribute matrix

Span status: the code passes through and the wire message drops, because it is
free-form error text.

Status is one of **mapped** (remapped onto the canonical key; a parenthetical
names any wire condition under which the key is absent), **dropped**
(deliberately removed from canonical output; recoverable only via a raw
preservation pipeline branch), or **not provided** (the source never emits a
raw key that would map there).

##### LLM span → chat

**One chat span per LLM call.** The SDK opens its own `llm.<model>` span
(Laminar span type `LLM`) around each call, and lmnr's LiteLLM
instrumentation nests a `litellm.completion` (or `litellm.responses`) span
under it, so the wire carries one call twice. The connector emits only the
inner span, as `chat <model>` with the full request, response, and usage keys,
and folds the wrapper away: the wrapper drops from canonical output (its child
reparents to the `invoke_agent` root, as every kept child does) and its
cache-token counts copy onto the inner chat span only for a counter that span
does not report itself. Summing `gen_ai.usage.cache_read.input_tokens` or
`cache_write.input_tokens` across chat spans therefore counts each call once.
A wrapper stays a chat span of its own — a bare `chat` carrying only its cache
counts — in two cases: it has no single inner LLM span in the batch (a
provider path lmnr does not instrument, or a batch that split the pair), where
dropping it would delete a real call, or it parents several chat spans, where
nothing identifies which call owns the counters (absent from the 2026-10-19
capture). Sources:
[`llm_call_span`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/observability/laminar.py#L528-L560),
[`Telemetry._open_span` / `_annotate_span`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/llm/utils/telemetry.py#L468-L523)
(v1.73.1, checked 2026-12-25), and the 2026-10-19 live capture (SDK 1.56.0,
`lmnr` 0.7.67, `openrouter/z-ai/glm-5.3-flash`).

**Decision-model spans.** SDK 1.73.1 also opens a `decision.<model>` span of
type `LLM` around each decision-model call, such as the agent-server's
resolution judge. lmnr 0.7.67 instruments only LiteLLM's completion and
responses calls, so a native decision call has no inner span and the connector
emits it as its own `chat <model>` span, with request model, response model,
input and output tokens, and cost when reported, and without provider name,
response id, total tokens, or cache counts. Its `decision.questions` and
`decision.answers` content is dropped. A chat model that answers as a judge
nests `llm.<model>` under the decision span, and the wrapper fold applies. This
comes from source review and no capture or fixture covers it
([`decision.py`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/llm/decision.py#L388-L425),
[`resolution_judge.py`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-agent-server/openhands/agent_server/resolution_judge.py),
v1.73.1, checked 2026-12-25).

| Raw key | Canonical key | Status |
|---|---|---|
| `gen_ai.request.model` | `gen_ai.request.model` | mapped (also names the span; absent — and the span named bare `chat` — when the wire span carries no model, which is every `llm.<model>` wrapper, and one reaches output only when it has no single inner LLM span to fold into) |
| `gen_ai.request.reasoning_effort` | `gen_ai.request.reasoning.level` | mapped (verbatim; absent when the request sets no reasoning effort, and on a kept `llm.<model>` wrapper) |
| `gen_ai.system` | `gen_ai.provider.name` | mapped (absent on a kept `llm.<model>` wrapper and on a `decision.<model>` span; lmnr 0.7.67 writes it on every `litellm.completion` and `litellm.responses` span) |
| `gen_ai.response.id` | `gen_ai.response.id` | mapped (absent when the wire span carries no provider response id, as a kept `llm.<model>` wrapper does) |
| `gen_ai.response.model` | `gen_ai.response.model` | mapped (absent when the wire span carries no response model, as a kept `llm.<model>` wrapper does) |
| `gen_ai.usage.input_tokens` | `gen_ai.usage.input_tokens` | mapped (the inner span's value when it reports one, otherwise the folded wrapper's; SDK 1.73.1 writes it on the `llm.<model>` wrapper when the response reports a nonzero prompt or completion count, which 1.56.0 did not; absent when neither span has usage, as on a failed call) |
| `gen_ai.usage.output_tokens` | `gen_ai.usage.output_tokens` | mapped (same fold and conditions as `input_tokens`) |
| `llm.usage.total_tokens` | `gen_ai.usage.total_tokens` | mapped (only lmnr writes it, so absent on a kept wrapper or `decision.<model>` span, on streamed completions whose chunks carry no usage, and on responses-API calls whose response has no usage) |
| `gen_ai.usage.cache_read_input_tokens` | `gen_ai.usage.cache_read.input_tokens` | mapped (the inner span's value when it reports one, otherwise the folded `llm.<model>` wrapper's, so the folded chat span reports a count once; the SDK writes `0` on the wrapper when usage has no cache details, and omits the key when the response has no usage or the reported count is not a non-negative integer) |
| `gen_ai.usage.cache_creation_input_tokens` | `gen_ai.usage.cache_write.input_tokens` | mapped (same fold and conditions as `cache_read`; the SDK also omits it when the provider reports a null cache write; the inner span lacks it unless the provider reports prompt-token details, and `litellm.responses` spans never carry it) |
| `gen_ai.request.max_tokens` | `gen_ai.request.max_tokens` | mapped (the request's output limit, which lmnr copies from `max_tokens`, `max_completion_tokens` (the chat path's key), or `max_output_tokens` (the responses path's); absent when the SDK resolves no limit, on a responses-API call in subscription mode, and on a kept `llm.<model>` wrapper, which carries no request keys. The fixture's value is synthetic — the 2026-10-19 capture carries no such key, because lmnr omits it when the SDK resolves no limit) |
| `gen_ai.input.messages`, `gen_ai.output.messages`, `gen_ai.tool.definitions`, `lmnr.span.input`, `lmnr.span.output` | — | dropped (prompt, response, and tool-definition content never leaves the edge) |
| `lmnr.span.*` bookkeeping (`path`, `parent_path`, `ids_path`, `parent_ids_path`, `type`, `sdk_version`, `language_version`, `instrumentation_source`, `instrumentation_scope.name`, `instrumentation_scope.version`) | — | dropped (Laminar span bookkeeping; the edge reads only `lmnr.span.type`, to classify the span) |
| `gen_ai.usage.cost` | `coding_agent.usage.cost` | mapped (USD double; the SDK writes it on the `llm.<model>` wrapper, and the fold carries it onto the inner chat span when that span reports none of its own; a confirmed zero charge is written as `0`; absent when the SDK has neither a reported charge nor usable pricing, or cannot resolve an ambiguous responses-API charge) |
| `openhands.estimated_cost_usd`, `openhands.cost_estimate_source` | — | dropped (the SDK's separate estimate for an ambiguous responses-API charge; it is not mapped to `coding_agent.usage.cost`) |
| `decision.questions`, `decision.answers` | — | dropped (decision-model content) |
| any duration field | — | not provided (no wire duration ⇒ no TTFT source) |

lmnr attribute sources:
[completions](https://github.com/lmnr-ai/lmnr-python/blob/0.7.67/src/lmnr/opentelemetry_lib/opentelemetry/instrumentation/litellm/wrappers/completions/__init__.py#L22-L130),
[completions streaming](https://github.com/lmnr-ai/lmnr-python/blob/0.7.67/src/lmnr/opentelemetry_lib/opentelemetry/instrumentation/litellm/wrappers/completions/streaming.py#L100-L140),
[responses](https://github.com/lmnr-ai/lmnr-python/blob/0.7.67/src/lmnr/opentelemetry_lib/opentelemetry/instrumentation/litellm/wrappers/responses/__init__.py#L25-L122),
and the SDK's
[`select_chat_options`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/llm/options/chat_options.py#L24-L52)
(checked 2026-12-25). The output limit lmnr copies into
`gen_ai.request.max_tokens` traces back to that `select_chat_options`
default (`max_completion_tokens`, L40–L41) and to the responses path's
[`select_responses_options`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/llm/options/responses_options.py#L33-L36)
(`max_output_tokens`), both defaulted from
[`effective_max_output_tokens`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/llm/llm.py#L3308-L3318)
(v1.73.1, checked 2026-12-25); lmnr's `set_span_attribute` drops a `None`
value, so a call whose limit resolves to none carries no such key
([`shared/utils.py`](https://github.com/lmnr-ai/lmnr-python/blob/0.7.67/src/lmnr/opentelemetry_lib/opentelemetry/instrumentation/shared/utils.py#L33-L37)).

The edge's dedupe source is the same metadata key: the SDK stamps
`…metadata.tool_call_id` on the tool span it opens for a call
([`record_tool_result`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/observability/laminar.py#L336-L351),
v1.73.1, checked 2026-12-25).

##### TOOL span → execute_tool

| Raw key | Canonical key | Status |
|---|---|---|
| span name | `gen_ai.tool.name` (also names the span) | mapped |
| `lmnr.association.properties.metadata.tool_call_id` | `gen_ai.tool.call.id` | mapped (the same key drives the call/result dedupe, so a record that reaches output carries it; absent when the wire omits the metadata key, and then the edge has no id to dedupe on and emits the call and result records separately) |
| `lmnr.span.input`, `lmnr.span.output` | — | dropped (tool arguments and results never leave the edge) |
| `gen_ai.tool.description` | — | dropped (absent from the 2026-10-19 capture) |

##### conversation span → invoke_agent root

| Raw key | Canonical key | Status |
|---|---|---|
| `lmnr.association.properties.session_id` | `gen_ai.conversation.id` | mapped (a mid-conversation fragment's synthetic root inherits it from kept children, and lacks it only when no kept child carries `session_id`; every span in the 2026-10-19 capture carries it) |
| `lmnr.association.properties.user_id` | `coding_agent.user.id` | mapped (only when `capture_identity` is on; absent when the conversation sets no `user_id`, as in the 2026-10-19 capture) |
| `lmnr.association.properties.tags` → `coding_agent.openhands.tags` | — | dropped |
| `conversation.tags.<key>` → `coding_agent.openhands.tag.<key>` | — | dropped |
| `…metadata.is_delegate` | (`coding_agent.openhands.delegate` flag) | dropped (but see claiming below) |
| `…metadata.task_id` → `coding_agent.openhands.delegate.task_id` | — | dropped |
| `…metadata.subagent_type` | `gen_ai.agent.id` | mapped (verbatim, on the delegate's invoke_agent root; absent on a non-delegate conversation and in the 2026-10-19 capture, which ran no delegate; a root-less fragment inherits it from kept children) |
| `…metadata.parent_session_id` | `coding_agent.agent.parent_id` | mapped (same conditions; the conversation id of the agent that spawned the delegate) |
| `…metadata.delegate.parent_trace_id`, `…metadata.delegate.parent_span_id` | — | dropped (the severed parent's trace and span IDs) |
| other structural intermediates (`conversation.run`, `agent.step`, …) | — | dropped (their timing folds into the root's start/end bounds) |

**Delegate linkage note.** `…metadata.is_delegate = true` claims a group for
this edge, `…metadata.tool_call_id` drives the call/result dedupe internally,
and the delegate's root carries the subagent type as `gen_ai.agent.id` and
the spawning conversation as `coding_agent.agent.parent_id`, so a delegate's
spans join to their parent conversation on that key. The task id and the
severed parent's trace and span ids stay out of canonical output and are
recoverable only through a raw-preservation branch. The SDK writes these keys in
[`_delegate_observability_metadata`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-tools/openhands/tools/task/manager.py#L361-L379)
and
[`detached_delegate_context`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/observability/laminar.py#L562-L620)
(v1.73.1, checked 2026-12-25).

#### Connector-written attributes

The connector writes these itself rather than remapping them from raw keys;
they appear on every emitted span except where noted:

- `gen_ai.operation.name` = `invoke_agent` / `chat` / `execute_tool`
- `gen_ai.agent.name` = `openhands` (invoke_agent root only)
- `coding_agent.source` = `native`
- `coding_agent.client.name` = `openhands`
- `coding_agent.source.scope` = `lmnr.tracer` (invoke_agent root only)
- `gen_ai.tool.name` (execute_tool children, from the wire span name)

#### Canonical keys with no OpenHands source

| Canonical key | Status |
|---|---|
| `gen_ai.response.time_to_first_chunk` | not provided (the wire carries no durations) |
| `gen_ai.response.finish_reasons` | not provided |
| `gen_ai.usage.reasoning.output_tokens` | not provided |
| `gen_ai.request.stream` | not provided |
| `coding_agent.request.attempt` | not provided |
| `server.address` / `server.port` | not provided |
| `gen_ai.agent.version` | not provided |
| `exception.*` | not provided |

## Logs

### Native support

None. OpenHands has no OTel logs signal: the SDK's only OTel setup is
Laminar tracing
([`maybe_init_laminar`](https://github.com/OpenHands/software-agent-sdk/blob/4193e0421bc7cc2de24375888e46ff2985fbf751/openhands-sdk/openhands/sdk/observability/laminar.py#L168-L261)),
and a search of the SDK repository finds no OTLP log or metric exporter
(v1.73.1, checked 2026-12-25). No
span attribute in the 2026-10-19 capture carries workspace, repository, or
branch identity.

### Connector mapping

Not applicable — no native logs signal exists for the connector to consume.

## Metrics

### Native support

None exported. `llm.metrics` (`accumulated_cost`, `accumulated_token_usage`
with prompt/completion/cache_read/cache_write/reasoning tokens,
`context_window`, `costs`, `token_usages`, `response_latencies`) and
`conversation.conversation_stats` are in-process Python objects only — no
OTLP metrics endpoint exists to export them.

### Connector mapping

Not applicable — the connector only registers `logs-to-traces` and
`traces-to-traces` connector pipelines (see
`connector/codingagentconnector/factory.go`); it does not process,
transform, or filter OTel metrics for any harness. Moot here regardless,
since OpenHands exports no OTel metrics to pass through.

## Sources

- OpenHands SDK observability: https://docs.openhands.dev/sdk/guides/observability (checked 2026-12-25)
- OpenHands SDK metrics: https://docs.openhands.dev/sdk/guides/metrics (checked 2026-12-25)
- OpenHands SDK v1.73.1 source (`4193e04`):
  https://github.com/OpenHands/software-agent-sdk/tree/4193e0421bc7cc2de24375888e46ff2985fbf751
  (checked 2026-12-25)
- Laminar Python SDK `lmnr` 0.7.67 LiteLLM instrumentation:
  https://github.com/lmnr-ai/lmnr-python/tree/0.7.67/src/lmnr/opentelemetry_lib/opentelemetry/instrumentation/litellm
  (checked 2026-12-25)
- Agent Canvas (`OpenHands/OpenHands` v1.60.0, `1c8c6af`):
  https://github.com/OpenHands/OpenHands/tree/1c8c6af540273c37ba3d576f98e2f6e8802b894c
  (checked 2026-12-25)
- Live capture 2026-10-19: OpenHands SDK 1.56.0, `lmnr` 0.7.67, LiteLLM
  model `openrouter/z-ai/glm-5.3-flash`, via the repo's OpenHands e2e stack
- [docs/otel-signals.md](../otel-signals.md) (repo-internal signal matrix, refreshed 2026-08-29)
- [docs/metrics.md](../metrics.md) (repo-internal metrics catalog, refreshed 2026-08-21)
