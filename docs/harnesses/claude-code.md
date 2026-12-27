# Claude Code — OpenTelemetry signal reference

Claude Code exports three independent OpenTelemetry signals — traces, logs,
and metrics — each with its own enable switch and exporter. This file covers
all three, then details the raw → canonical attribute matrix for the signals
the connector claims: traces by default, and logs under
`claude_code.chat_source: logs`. See
[canonical attributes](../canonical-attributes.md) for the shared vocabulary
and the policy behind the mapping.

## Signal support

| Signal | Native support | Connector support |
| --- | --- | --- |
| Traces | native, beta — `claude_code.*` spans, scope `com.anthropic.claude_code.tracing`; enable with `CLAUDE_CODE_ENABLE_TELEMETRY=1` + `CLAUDE_CODE_ENHANCED_TELEMETRY_BETA=1` + `OTEL_TRACES_EXPORTER=otlp` | consumed — the default chat source: the connector's active edge for Claude Code |
| Logs | native, long-standing — structured `claude_code.*` events; enable with `CLAUDE_CODE_ENABLE_TELEMETRY=1` + `OTEL_LOGS_EXPORTER=otlp` | consumed under `claude_code.chat_source: logs` — the claudelogs edge synthesizes chat spans from `api_request`/`api_error` records (below) |
| Metrics | native — 8 counters under meter `com.anthropic.claude_code`; enable with `CLAUDE_CODE_ENABLE_TELEMETRY=1` + `OTEL_METRICS_EXPORTER=otlp` | not applicable |

Last verified: 2026-10-19 for all three signals (Claude Code 2.1.304); the
traces matrix and the logs mapping re-verified against a live Claude Code
2.1.319 deployment on 2026-11-07/08 (see Sources).

Source and docs review on 2026-12-25 against Claude Code 2.1.358. This was not
a wire capture. It found wire changes after 2.1.319, listed below. Where the
changelog and the monitoring docs page disagree, this file says so.

## Changes since 2.1.319

Version numbers are entries in the
[changelog at v2.1.358](https://github.com/anthropics/claude-code/blob/v2.1.358/CHANGELOG.md).

| Version | Change | Effect on the connector |
| --- | --- | --- |
| 2.1.310 | `api_request` / `api_error` events carry `agent_id` and `parent_agent_id` for subagents ([monitoring docs](https://code.claude.com/docs/en/monitoring-usage#available-metrics-and-events)) | the logs edge maps `agent_id` but not `parent_agent_id` |
| 2.1.331 | `claude_code.llm_request` spans add `gen_ai.usage.*`, `gen_ai.response.model`, and `gen_ai.operation.name`; native `gen_ai.usage.input_tokens` includes prompt-cache tokens | the edge writes `input_tokens` plus both cache counters, which equals the native value; `gen_ai.response.model` passes through |
| 2.1.346 | spans add `error.type`, request settings, and tool names; failed turns have error status | `error.type` drops; request settings in the canonical vocabulary pass through; the span status code is preserved, and the message drops |
| 2.1.347 | on `llm_request`, `gen_ai.response.id` is the message ID, absent on failed requests; `gen_ai.request.model` drops the `[1m]` tag | the traces and logs chat sources no longer agree on `gen_ai.response.id` |
| 2.1.349 | each API attempt has its own `api_request` event, with new `request_status`; cancelled, failed, and background requests are logged; `llm_request` token counts sum the attempts | under `chat_source: logs`, one request can give more than one chat span, and background checks can become chat spans |

The monitoring docs page (unversioned, fetched 2026-12-25) still says Claude
Code sets no `gen_ai.usage.*` attributes and that `gen_ai.response.id` equals
`request_id`. That conflicts with the 2.1.331 and 2.1.347 changelog entries.
A 2026-12-25 run of 2.1.358 against a mock Messages
API (usage: 3 input, 100 cache read, 50 cache write) recorded `input_tokens` 3
and `gen_ai.usage.input_tokens` 153 on the span, and `input_tokens` 3 on the
`api_request` record. It settles the usage part; the `gen_ai.response.id`
conflict still needs a capture. The 2.1.345 entry also adds `canonical_model`,
cost, and context window size to OpenTelemetry without naming the signal; the
docs span tables list no cost attribute, so this review did not verify whether
traces now carry cost.

## Traces

### Native support

Claude Code emits native `claude_code.*` spans (scope
`com.anthropic.claude_code.tracing`) when `CLAUDE_CODE_ENABLE_TELEMETRY=1`,
`CLAUDE_CODE_ENHANCED_TELEMETRY_BETA=1`, and `OTEL_TRACES_EXPORTER=otlp`
reach its process — this signal is still beta. Spans cover each interaction,
model request, and tool call; tool spans have `tool.blocked_on_user` and
`tool.execution` children. The `claude_code.hook` span appears only under
detailed beta tracing (`ENABLE_BETA_TRACING_DETAILED=1` plus
`BETA_TRACING_ENDPOINT`), not with the enhanced-telemetry flag alone
([monitoring docs, Traces (beta)](https://code.claude.com/docs/en/monitoring-usage#traces-beta),
checked 2026-10-19).

Per the same page (fetched 2026-12-25), `llm_request`, `tool.execution`, and
`hook` spans set status `ERROR` on failure. The page says other spans stay
`UNSET`; the 2.1.346 changelog entry says failed turns have error status.

### Connector mapping

The connector claims groups containing those spans, renames the three
top-level span types, remaps their vendor attributes onto the canonical
vocabulary, strips every attribute outside that vocabulary, and filters
resource attributes down to the canonical resource vocabulary (service
identity keys, `host.name` under `capture_identity` (absent unless the client
sets `OTEL_RESOURCE_INCLUDE_HOST=1`, 2.1.326+, or declares it itself), and
`vcs.repository.name` regardless of `capture_identity`). Spans in a
claimed group whose names lack the `claude_code.` prefix (sibling
instrumentation scopes swept in by the group claim) drop from canonical
output; the raw pipelines preserve the originals.

Span-name renames:

| Raw span name | Canonical span name |
|---|---|
| `claude_code.interaction` | `invoke_agent claude_code` |
| `claude_code.llm_request` | `chat <model>` |
| `claude_code.tool` | `execute_tool <tool>` |
| other `claude_code.*` sub-spans | unchanged |

Under `claude_code.chat_source: logs` the `claude_code.llm_request` span drops
from canonical output entirely — the logs edge below becomes the chat source
so a request never yields two chat spans. Interaction, tool, and sub-spans
keep the behavior in this section.

#### Attribute matrix

Status is one of **mapped** (remapped onto the canonical key; a parenthetical
names any wire condition under which the key is absent), **dropped**
(deliberately removed from canonical output; recoverable only via a raw
preservation pipeline branch), or **not provided** (the source never emits a
raw key that would map there).

##### claude_code.interaction

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `session.id` | interaction | `gen_ai.conversation.id` | mapped (interaction root only, from the span or resource `session.id` when present; yields to a native `gen_ai.conversation.id`; the edge derives no id for other span types, so in a batch without an interaction span only natively carried ids survive) |
| `gen_ai.conversation.id` | interaction | `gen_ai.conversation.id` | kept (already canonical; Claude Code 2.1.304 emits it natively and it wins over the `session.id` fallback — absent when the span carries no native id and no session id) |
| `gen_ai.operation.name` | interaction | `gen_ai.operation.name` | kept (already canonical; the connector always writes `invoke_agent` from the span name) |
| `gen_ai.provider.name` | interaction | `gen_ai.provider.name` | kept (already canonical; the connector always writes `anthropic`) |
| `parent.source` | interaction | — | dropped |
| `queued_sends` | interaction | — | dropped |
| `user_prompt` | interaction | — | dropped |
| `user_prompt_length` | interaction | — | dropped |
| `interaction.sequence` | interaction | — | dropped |
| `interaction.duration_ms` | interaction | — | dropped |
| `user.id` | interaction | `coding_agent.user.id` | mapped (only when `capture_identity` is on; absent when the span carries no `user.id`) |
| `user.email` | all span types | `coding_agent.user.email` | mapped (only when `capture_identity` is on; absent when the span carries no `user.email`, including the whole 2.1.304 capture; unlike `user.id` it is not root-only — every span type that carries it keeps it. The edge reads the span attribute only: a resource-carried copy would drop with the rest of the non-canonical resource keys) |
| `agent_id` | all span types | `gen_ai.agent.id` | mapped (verbatim; absent when the span carries no `agent_id` — the main agent's spans omit it and Claude Code sets it only under a subagent — and absent in the 2.1.304 capture; `capture_identity` does not control it) |
| `parent_agent_id` | all span types | `coding_agent.agent.parent_id` | mapped (verbatim; absent when the span carries none — Claude Code sets it only on a subagent's spans — and absent in the 2.1.304 capture; `capture_identity` does not control it) |
| `terminal.type` | interaction | `coding_agent.terminal.type` | mapped (absent when the span carries no `terminal.type`, which Claude Code sets only when it detects a terminal; `capture_identity` does not control it) |
| `span.type` | interaction | — | dropped |
| `organization.id` | interaction | `coding_agent.team.id` | mapped (only when `capture_identity` is on; absent when the span carries no `organization.id` — the 2.1.304 capture carries none, and the committed fixture synthesizes one; the Anthropic organization is the billing-scale group, the same scale as Cursor's team id) |
| `user.account_uuid`, `user.account_id` | all span types | — | dropped (standard attributes, documented upstream; absent in the 2.1.304 capture) |

##### claude_code.llm_request

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `input_tokens` | llm_request | `gen_ai.usage.input_tokens` | mapped, plus `cache_read_tokens` and `cache_creation_tokens` (absent when the span carries neither `input_tokens` nor a native `gen_ai.usage.input_tokens`; `input_tokens` is the uncached count, so the sum is the whole prompt on every version; the native value of 2.1.331+, already inclusive, survives only without `input_tokens`) |
| `output_tokens` | llm_request | `gen_ai.usage.output_tokens` | mapped (same condition) |
| `cache_read_tokens` | llm_request | `gen_ai.usage.cache_read.input_tokens` | mapped (same condition; the wire reports zero as `0`, not by omission) |
| `cache_creation_tokens` | llm_request | `gen_ai.usage.cache_write.input_tokens` | mapped (same condition) |
| `ttft_ms` | llm_request | `gen_ai.response.time_to_first_chunk` | mapped (integer ms → seconds, double; absent when the native span carries no `ttft_ms`) |
| `first_content_ms` | llm_request | — | dropped (the canonical time to first chunk comes from `ttft_ms`; Claude Code 2.1.304 carries both with the same value) |
| `effort` | llm_request | `gen_ai.request.reasoning.level` | mapped (verbatim; absent when the native span carries no `effort`: Claude Code omits it when it sends no effort level, for example on a model without effort support, and before 2.1.274) |
| `stop_reason` | llm_request | `gen_ai.response.finish_reasons` | mapped (absent when the span carries no string `stop_reason`; appended to the canonical slice unless the slice already holds the same value) |
| `model` | llm_request | `gen_ai.request.model` | mapped (fallback when the canonical key is absent; with neither, the span keeps the bare `chat` name and no key) |
| `gen_ai.request.model` | llm_request | `gen_ai.request.model` | kept (already canonical; Claude Code emits it with the same value as `model`, and it wins over the `model` fallback) |
| `gen_ai.response.finish_reasons` | llm_request | `gen_ai.response.finish_reasons` | kept (already canonical) |
| `gen_ai.response.id` | llm_request | `gen_ai.response.id` | kept (already canonical; absent when the span carries none. 2.1.319 wire: equal to `request_id`. From 2.1.347: the message ID, absent on failed requests, per the changelog) |
| `gen_ai.response.model` | llm_request | `gen_ai.response.model` | kept (already canonical; absent before 2.1.331; presence conditions after that are unverified) |
| `gen_ai.request.max_tokens`, `gen_ai.request.stream`, `server.address`, `server.port` | llm_request | same key | kept if the span carries them (absent otherwise; the 2.1.346 changelog entry says only "request settings", and the key names were not verified on a span) |
| `gen_ai.request.temperature`, `gen_ai.request.top_p`, `error.type`, `refusal_category` | llm_request | — | dropped (not in the canonical vocabulary) |
| `gen_ai.conversation.id` | llm_request | `gen_ai.conversation.id` | kept (already canonical; absent when the native span carries none — the edge never derives one for chat spans, so a batch without the interaction root keeps exactly what the wire sent) |
| `gen_ai.provider.name` | llm_request | `gen_ai.provider.name` | kept (already canonical; the connector always writes `anthropic`) |
| `query_source_safe` | llm_request | — | dropped |
| `duration_ms` | llm_request | — | dropped |
| `speed` | llm_request | — | dropped |
| `llm_request.context` | llm_request | — | dropped |
| `attempt` | llm_request | `coding_agent.request.attempt` | mapped (int, double, or numeric-string on the wire; absent when the native span carries no `attempt`, and unparsable values stay absent rather than erroring) |
| `success` | llm_request | — | dropped |
| `query_source`, `workflow.run_id`, `workflow.name` | llm_request | — | dropped (documented upstream; absent in the 2.1.304 capture) |
| `request_id` | llm_request | — | dropped (present on the 2.1.319 wire; on that wire `gen_ai.response.id` carried the same value, which the 2.1.347 changelog entry ends) |
| `client_request_id`, `status_code`, `error`, `error_class`, `response.has_tool_call` | llm_request | — | dropped (documented upstream; absent in the 2.1.304 capture) |
| `gen_ai.system` | llm_request | — | dropped (`gen_ai.provider.name` is connector-derived, not remapped) |
| `session.id`, `user.id`, `terminal.type`, `span.type` | llm_request | — | dropped |

##### claude_code.tool

| Raw key | Span type | Canonical key | Status |
|---|---|---|---|
| `tool_name` | tool | `gen_ai.tool.name` | mapped (fallback when the canonical key is absent) |
| `gen_ai.tool.name` | tool | `gen_ai.tool.name` | kept (already canonical; Claude Code 2.1.304 emits it and it wins over the `tool_name` fallback) |
| `gen_ai.operation.name` | tool | `gen_ai.operation.name` | kept (already canonical; the connector always writes `execute_tool` from the span name) |
| `gen_ai.conversation.id` | tool / tool.execution / tool.blocked_on_user | `gen_ai.conversation.id` | kept (already canonical; absent when the native span carries none) |
| `tool_name_safe` | tool | — | dropped |
| `bash_argv0` | tool | — | dropped |
| `bash_command_class` | tool | — | dropped |
| `gen_ai.tool.call.id` | tool / tool.execution | `gen_ai.tool.call.id` | kept (already canonical) |
| `tool_use_id` | tool / tool.execution | — | dropped |
| `duration_ms` | tool / tool.execution | — | dropped |
| `result_tokens`, `workflow.run_id`, `workflow.name` | tool | — | dropped (absent in the 2.1.304 capture; the docs tool table fetched 2026-12-25 lists the `workflow.*` keys and not `result_tokens`) |
| `file_path`, `full_command`, `skill_name`, `subagent_type` | tool | — | dropped (content; Claude Code emits them only with `OTEL_LOG_TOOL_DETAILS=1`) |
| `success` | tool.execution | — | dropped (Claude Code also sets span status `ERROR` on a failed execution; see the span-status propagation note below) |
| `error`, `error_class` | tool.execution | — | dropped (present only on a failed execution) |
| `decision` | tool.blocked_on_user | — | dropped |
| `source` | tool.blocked_on_user | — | dropped |
| `session.id`, `user.id`, `terminal.type`, `span.type` | all tool spans | — | dropped |

Span-status propagation: Claude Code marks a failed tool execution only on
the `claude_code.tool.execution` sub-span, leaving the `claude_code.tool`
parent Unset — so a failure was invisible at the canonical `execute_tool`
level. The connector lifts a failed execution to its `execute_tool` parent:
when an Error `tool.execution` child and its parent (same trace ID, child's
parent span ID equal to the parent's span ID) are in the same OTLP batch, the
parent's status becomes Error. The child's status message does not copy, and
no canonical span keeps a wire status message. A parent that
is already Error is unchanged, and a child with Ok/Unset status changes
nothing. This is best-effort: Claude Code exports a span when it ends, so a
failed child can land in a batch without its parent — in that case the child
keeps its own Error and the parent stays Unset. The edge holds no cross-batch
state to close that gap.

Unrenamed sub-spans (`claude_code.tool.execution`,
`claude_code.tool.blocked_on_user`, hooks) receive the shared provenance keys
(`gen_ai.operation.name`, `gen_ai.provider.name`, `coding_agent.source`,
`coding_agent.client.name`, plus `coding_agent.client.version` when the
resource carries `service.version`) but keep nothing else outside the
vocabulary. Their `gen_ai.operation.name` derives from the span name with the
`claude_code.` prefix trimmed: names starting with `tool` collapse to
`execute_tool`; anything else keeps the trimmed name as a non-semconv
operation value (`claude_code.hook` → `hook`). The hook span's own attributes
(`hook_event`, `hook_name`, `num_*`, `duration_ms`, `hook_definitions`) all
drop.

Detailed beta tracing also adds content attributes (`new_context`,
`system_reminders`, `system_prompt_preview`, `user_system_prompt`,
`response.model_output`, `tool_input`). None is in the canonical vocabulary,
so all drop.

##### Native canonical keys and precedence

The 2.1.304 capture carries some canonical keys natively:
`gen_ai.conversation.id` and `gen_ai.provider.name` on every span type,
`gen_ai.operation.name` on interaction and tool spans,
`gen_ai.request.model` and `gen_ai.response.finish_reasons` on llm_request
spans, `gen_ai.tool.name` on tool spans, and `gen_ai.tool.call.id` on tool and
tool.execution spans. A key with both a native value and an edge derivation
has two potential sources, and the edge resolves the overlap by kind rather
than last-writer-wins accident:

- **Wire data wins.** `gen_ai.conversation.id`, `gen_ai.request.model`, and
  `gen_ai.tool.name` are facts the harness knows better than the connector:
  the edge reads the native value first and uses its own derivation
  (`session.id`, `model`, `tool_name`) only as a fallback for spans that omit
  it. `gen_ai.response.finish_reasons` follows the same rule — the edge keeps
  the native slice and appends `stop_reason` only when the slice lacks it.
- **The connector's provenance wins.** The edge rewrites
  `gen_ai.operation.name` and `gen_ai.provider.name` from the span name and
  from the fact that a claimed group is Claude Code. It overwrites a native
  copy, so the two cannot disagree in canonical output.

`TestClaudeNativeCanonicalKeysCannotConflict` pins both rules: it feeds
deliberately conflicting native values through the edge.

##### Span events

Only names on the content-event denylist in `internal/content` lose the whole
event; every other event survives with its attributes reduced to the
canonical allowlist.

| Raw event | Canonical fate | Status |
|---|---|---|
| `gen_ai.request.attempt` on llm_request (attrs `attempt`, `client_request_id`) | event survives, both attributes stripped | dropped |
| `tool.output` on tool (attrs `content`, `output`, `diff`, `file_path`, `bash_command`; emitted only with `OTEL_LOG_TOOL_CONTENT=1`) | event survives, every attribute stripped | dropped |

#### Canonical keys with no Claude Code source

| Canonical key | Status |
|---|---|
| `gen_ai.usage.total_tokens` | not provided by any documented source (2.1.331 added `gen_ai.usage.*` without a member list; kept if emitted) |
| `gen_ai.usage.reasoning.output_tokens` | unverified (same 2.1.331 caveat; kept if emitted) |
| `gen_ai.agent.version` | not provided |
| `gen_ai.tool.type` / `gen_ai.tool.status` | not provided by any documented source |
| `coding_agent.usage.cost` | mapped under `claude_code.chat_source: logs` (from the `api_request` log record's `cost_usd`; not provided on the traces wire — `claude_code.cost.usage` is a metric, not an attribute) |
| `gen_ai.event.start_time` / `gen_ai.event.end_time` | not provided |
| `coding_agent.source.scope` | not provided (this edge writes `coding_agent.source.event` instead) |

#### Connector-written attributes

The connector writes these itself rather than remapping them from raw keys:

- `coding_agent.source` = `native`
- `coding_agent.client.name` = `claude_code`
- `coding_agent.client.version` = resource `service.version` (when present)
- `coding_agent.source.event` = original `claude_code.*` span name on the
  three renamed types
- `gen_ai.provider.name` = `anthropic` on every span
- `gen_ai.operation.name` on every span, from the span name
- `gen_ai.agent.name` = `claude_code` (interaction root)

The connector's `gen_ai.provider.name` and `gen_ai.operation.name` replace
any native copy, so the connector's value and the harness's cannot disagree
in canonical output (see Native canonical keys and precedence above).

## Logs

### Native support

Independent of the traces beta, Claude Code has long exported OTel log
events via `OTEL_LOGS_EXPORTER=otlp` (needs only
`CLAUDE_CODE_ENABLE_TELEMETRY=1`, no beta flag). Structured events include
`claude_code.user_prompt`, `claude_code.tool_result`,
`claude_code.tool_decision`, `claude_code.api_request`,
`claude_code.api_error`, `claude_code.api_refusal`,
`claude_code.mcp_server_connection`, and `claude_code.permission_mode_changed`,
among others such as `claude_code.assistant_response` and the hook, plugin,
skill, and compaction events.
Content stays redacted by default; the operator opts in per field with
`OTEL_LOG_USER_PROMPTS` (prompt text), `OTEL_LOG_ASSISTANT_RESPONSES`
(assistant response text; falls back to `OTEL_LOG_USER_PROMPTS` when unset),
`OTEL_LOG_TOOL_DETAILS` (tool inputs and parameters), and
`OTEL_LOG_RAW_API_BODIES` (raw API request/response bodies as
`api_request_body` / `api_response_body` events) — all default to off.
Changelog entries add `OTEL_LOG_TOOL_NAMES` (MCP, skill, and plugin names
without tool inputs; 2.1.352) and `OTEL_LOG_SYSTEM_PROMPTS` (custom and
appended system prompts on trace spans; 2.1.346). The
related `OTEL_LOG_TOOL_CONTENT` gate is traces-only: it controls the
`tool.output` span event and requires tracing
([monitoring docs, Common configuration variables and Events](https://code.claude.com/docs/en/monitoring-usage#common-configuration-variables),
checked 2026-10-19).

### Connector mapping

With `claude_code.chat_source: logs` (a `claude_code` block setting, default `traces`)
the connector's `claudelogs` edge claims log records on the
`com.anthropic.claude_code.events` scope whose `event.name` is `api_request`
or `api_error` and emits one canonical chat span per record. Every other
Claude event (`user_prompt`, `tool_result`, …) stays unclaimed, and with the
default `traces` value this edge emits nothing. The edge is stateless: one
span per record, no sweep loop, no turn state, so replays are idempotent.

This is the only verified way canonical Claude Code chat spans carry the
per-request cost: the 2.1.319 traces wire carried none, while every
`api_request` log record carries `cost_usd`. API failure status is on both
sources: a failed `llm_request` span has status `ERROR`, and a failed request
produces an `api_error` record. Over the 2.1.319 evidence
deployment, every `api_request` record joined its native `llm_request` span:
log `TraceId` = span `TraceId`, log `SpanId` = the span's parent (the
`claude_code.interaction` span, or `claude_code.tool.execution` for subagent
requests), log `request_id` = span `request_id` = span `gen_ai.response.id`,
and the log timestamp lands on the span's end time. From 2.1.347 the changelog
says span `gen_ai.response.id` is the message ID, so it no longer joins to the
log `request_id`; `request_id` on both sides is still documented.

Per claimed record:

| Canonical span field | Value |
| --- | --- |
| Trace ID | the log record's `TraceId` |
| Parent span ID | the log record's `SpanId` (the native interaction or tool-execution span, whose id the traces edge preserves) |
| Span ID | the first 8 bytes of SHA-256(`request_id`), or of SHA-256(`request_id` + `/api_error`) for `api_error` — deterministic, so replays produce the same id |
| Name | `chat <model>`, or bare `chat` without a model |
| Kind | Client |
| End time | the record timestamp (the `event.timestamp` attribute when the record timestamp is zero) |
| Start time | end − `duration_ms` (end when `duration_ms` is missing) |
| Status | Unset for `api_request`; Error for `api_error`, with no message (the `error` attribute is free-form text and drops) |

| Log attribute | Canonical key |
| --- | --- |
| `model` | `gen_ai.request.model` |
| `request_id` | `gen_ai.response.id` |
| `input_tokens` | `gen_ai.usage.input_tokens` (plus `cache_read_tokens` and `cache_creation_tokens`: the record's count is uncached) |
| `output_tokens` | `gen_ai.usage.output_tokens` |
| `cache_read_tokens` | `gen_ai.usage.cache_read.input_tokens` |
| `cache_creation_tokens` | `gen_ai.usage.cache_write.input_tokens` |
| `ttft_ms` | `gen_ai.response.time_to_first_chunk` (ms → s, double) |
| `effort` | `gen_ai.request.reasoning.level` |
| `attempt` | `coding_agent.request.attempt` (int, double, or numeric-string; unparsable values stay absent — `api_request` records carry none on the wire today, `api_error` records do) |
| `cost_usd` | `coding_agent.usage.cost` (double; a value of `0` maps as `0`, an unparsable value is absent) |
| `session.id` | `gen_ai.conversation.id` |
| `agent_id` | `gen_ai.agent.id` |
| `user.id`, `user.email`, `organization.id` | `coding_agent.user.id`, `coding_agent.user.email`, `coding_agent.team.id` (only with `capture_identity`) |
| `terminal.type` | `coding_agent.terminal.type` |

Counters parse as integers or strings — both wire spellings map. The
connector-written keys match the traces edge: `gen_ai.operation.name` =
`chat`, `gen_ai.provider.name` = `anthropic`, `coding_agent.source` =
`native`, `coding_agent.source.event` = the record body
(`claude_code.api_request` or `claude_code.api_error`),
`coding_agent.client.name` = `claude_code`, and `coding_agent.client.version`
= resource `service.version`. Resource attributes go through the shared
canonical resource filter (resource `vcs.repository.name` survives it even
with `capture_identity` off); every other log attribute (`speed`,
`query_source`, `prompt.id`, `event.timestamp`, `event.sequence`,
`agent.name`, `user.account_uuid`, `user.account_id`, the
`cache_creation_5m_tokens` / `cache_creation_1h_tokens` splits,
`status_code`, `parent_agent_id` (2.1.310+, unlike the traces edge),
`request_status`, `cost_usd_micros`, `client_request_id`, the `anthropic.*`
attributes of 2.1.317, `vcs.*` — including a log-carried `vcs.repository.name` — and
`process.working_directory`) drops.

From 2.1.349 there is one `api_request` event per billed attempt, each with its
own `cost_usd`, plus events for cancelled, failed, and background requests
(filter `query_source` values `model_validation`, `quota_check`,
`verify_api_key` upstream if you do not want them; the edge does not). The edge
emits a span per record. An offline probe of 2.1.358 against a mock API
(2026-12-25) showed:

- A broken stream and its retry each give an `api_request` with usage and its
  own `request_id`. The first has `request_status: failed`. The summed usage
  equals the native `llm_request` span, so the chat spans do not count tokens
  twice. A cancelled reply gives `request_status: cancelled`.
- A retry after an HTTP 500 or 529 status gives no event for the rejected try.
- When the last attempt is a broken stream, `api_request` and `api_error` can
  share its `request_id`. The edge gives the two spans different ids. The
  `api_error` span has no usage.
- `request_status` drops, so the span of a failed or cancelled `api_request`
  has status Unset.
- Some `api_error` records carry no `request_id` (for example a socket error
  after all retries). They drop, as below.

Records without trace context (a zero `TraceId` or `SpanId`) and records
without a `request_id` (the span id's input) drop. Clients that export logs
without traces are out of scope: the synthesized span joins the native trace
through the record's ids.

Accepted losses under `claude_code.chat_source: logs`, versus the traces source:
`gen_ai.response.finish_reasons` (only the native span carries `stop_reason`),
and the chat span id changes from the native span id to the hash above
(nothing in canonical output references the `llm_request` span id; the
`gen_ai.request.attempt` span events on `llm_request` drop with it).

## Metrics

### Native support

Claude Code emits eight counters under meter `com.anthropic.claude_code`,
enabled with `CLAUDE_CODE_ENABLE_TELEMETRY=1` and
`OTEL_METRICS_EXPORTER=otlp`. Temporality defaults to delta
(`OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE=cumulative` switches it).
Every metric also carries the standard attributes (`session.id`, `user.id`,
`organization.id`, `terminal.type`, and others, some behind
`OTEL_METRICS_INCLUDE_*` cardinality switches)
([monitoring docs, Metrics](https://code.claude.com/docs/en/monitoring-usage#metrics),
checked 2026-10-19):

| Metric | Unit | Extra attributes |
| --- | --- | --- |
| `claude_code.session.count` | none | `start_type` |
| `claude_code.lines_of_code.count` | none | `type` (`added`/`removed`), `model` |
| `claude_code.pull_request.count` | none | none |
| `claude_code.commit.count` | none | none |
| `claude_code.cost.usage` | USD | `model`, `query_source`, `speed`, `effort`, `agent.name`, `skill.name`, `plugin.name`, `marketplace.name`, `mcp_server.name`, `mcp_tool.name` |
| `claude_code.token.usage` | tokens | `type` (`input`/`output`/`cacheRead`/`cacheCreation`) plus the cost counter's attributes |
| `claude_code.code_edit_tool.decision` | none | `tool_name`, `decision`, `source`, `language` |
| `claude_code.active_time.total` | s | `type` (`user`/`cli`) |

### Distribution metrics path

The connector does not normalize metrics: it only registers `logs-to-traces`
and `traces-to-traces` connector pipelines (see
`connector/codingagentconnector/factory.go`). Claude Code's native metrics,
where exported, pass through a metrics pipeline unmodified, outside this
connector's scope.

The distribution does ship a metrics path: the reference configuration
[`examples/otelcol-metrics.yaml`](../../examples/otelcol-metrics.yaml)
converts delta to cumulative with the `delta_to_cumulative` processor before
the `prometheus_remote_write` exporter. Claude Code exports delta temporality
by default, and the remote-write exporter drops non-cumulative monotonic sums
and histograms — in a live deployment, 2,760 of 2,776 remote-write
translations failed over seven days and only `target_info` reached the
backend. (Setting
`OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE=cumulative` on the client
is the alternative fix; the pipeline covers clients you do not control.)

## Sources

- 2026-12-25 review: [changelog at v2.1.358](https://github.com/anthropics/claude-code/blob/v2.1.358/CHANGELOG.md);
  the [monitoring docs](https://code.claude.com/docs/en/monitoring-usage)
  (fetched 2026-12-25, unversioned). The CLI source is not published.
- Claude Code monitoring docs: https://code.claude.com/docs/en/monitoring-usage (traces, logs, metrics, span attributes; checked 2026-10-19)
- Claude Code Agent SDK observability docs: https://code.claude.com/docs/en/agent-sdk/observability (reachable 2026-10-19; content last verified 2026-08-29)
- [docs/otel-signals.md](../otel-signals.md) — repo-internal signal-support research, refreshed 2026-08-29
- [docs/metrics.md](../metrics.md) — repo-internal metrics instrument catalog, refreshed 2026-08-21 (predates the eight-counter list above)
- Traces attribute matrix above: derived from the edge code and the live
  wire capture of Claude Code 2.1.304 (model `claude-haiku-5-5`), 2026-10-19.
  Rows marked "documented upstream; absent in the 2.1.304 capture" come from
  the monitoring docs' span attribute tables (checked 2026-10-19).
- Logs → Connector mapping, the `claude_code.chat_source` behavior, and the
  2.1.319 corrections (`request_id` / `gen_ai.response.id` present on
  `llm_request`, per-request cost on `api_request` logs): live deployment
  evidence recorded in
  [the 2026-11-08 design](../superpowers/specs/2026-11-08-claude-log-chat-spans-design.md).
