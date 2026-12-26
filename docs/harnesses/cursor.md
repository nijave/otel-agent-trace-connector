# Cursor — OpenTelemetry signal reference

> **Product rename.** Cursor became the **Grok Build** desktop app on
> 2026-11-30 ([announcement](https://grok.com/news/cursor-is-now-grok-build)),
> and its documentation moved to docs.grok.com. The wire identifiers are
> unchanged (`cursor.*` attributes, scope `cursor.telemetry`,
> `service.name=cursor`), so this repository keeps the name Cursor. The Grok
> Build TUI documents a separate client-side OTel stream that this file does
> not cover.

Cursor (Anysphere, acquired by SpaceX) exports OpenTelemetry from the
Enterprise plan,
configured server-side by admins rather than by a client env var. The wire
carries metrics and logs only — no native traces — and the connector claims
the logs signal, synthesizing canonical traces from it. See
[canonical attributes](../canonical-attributes.md) for the shared vocabulary
and the policy the connector's mapping follows.

## Signal support

| Signal  | Native support | Connector support |
| ------- | -------------- | ------------------ |
| Traces  | none native (hook tooling only) | n/a (traces synthesized from Logs edge) |
| Logs    | native (Enterprise plan) | logs edge (this file's Connector mapping) |
| Metrics | native (Enterprise plan) | not applicable |

Last verified: Traces, Logs, Metrics, and export architecture 2026-12-25, by
review of documentation and source, not by a wire capture (see Sources).

## Export architecture

The export runs server-side: Cursor's cloud aggregates usage and
client-reported events, then pushes OTLP to the team-managed collector through
a server-side egress proxy from a fixed set of static `/32` source addresses
(27 as of 2026-12-25; the OpenTelemetry Export page lists them under Source
IPs, and they do not rotate without advance notice). The client never pushes
OTLP directly. Every
model request already transits Cursor's backend (`api2.cursor.sh`), so the
backend generates the token, cost, and error data server-side; the client
reports hook, plugin, and tool-call events back to Cursor, which folds them
into the same export.

Delivery is signal-dependent:

- **Metrics** are at-most-once; failed metric requests are not retried or
  replayed.
- **Logs** are at-least-once; transient failures retry for about 7 days and
  the wire dedupes on `cursor.event.id`. Cursor honors OTLP partial success
  and does not re-send rejected items. Records carry no ordering guarantee:
  a correction can arrive after the request it amends.
- **No backfill** from before destination activation; source retention
  upstream of the export is also about 7 days.

Other caveats: `cursor.cost.usage` is a best-effort estimate, not an invoice
(for BYOK it reflects the Grok Build Token Rate only, not provider spend);
subagents get their own `cursor.conversation.id`; and the only model-request
timing is an optional `cursor.api.request.duration_ms` on the `grok_bot`
surface. Parent rollup exists for Grok Bot action records
(`cursor.grok_bot.root_turn.id`) and, only with the Tool I/O opt-in, for Cloud
Agent subagents (`success.agentId` in the parent's `Task` result body, or
`cursor.subagent.id` for the rare in-process subagent). The connector uses
neither.

## Traces

### Native support

Cursor has no native traces. The Enterprise-plan native OTel export
(configured server-side under Team Settings → OpenTelemetry Export) covers
metrics and logs only. Traces exist solely through third-party hook tooling;
the connector claims none of it today, and tracks claiming the `o11y-dev`
add-on as a future improvement item (see Connector mapping):

- **`opentelemetry-hooks`** (`o11y-dev`, v0.16.0): installs into
  `~/.cursor/hooks.json` (or a project's `.cursor/hooks.json`) and emits
  GenAI-semconv traces (hook logs are off by default) carrying
  `o11y.client.workspace`, `o11y.client.repository_root`,
  `vcs.repository.name`, `vcs.ref.head.name`, and
  `o11y.client.repository.remote.sha256`, a hash of the credential-free
  normalized Git remote. v0.16.0 moved hook metadata from `gen_ai.client.*` to
  `o11y.*` with no aliases.
- **`last9/cursorscope`** (v0.3.7): a Node hook collector that emits an
  `invoke_agent Cursor` span shape carrying `cursor.repo`,
  `gen_ai.request.model`, and `gen_ai.conversation.id` attributes.

See [docs/otel-signals.md](../otel-signals.md) and
[docs/harnesses.md](../harnesses.md) for the cross-harness research behind
this finding.

### Connector mapping

Not applicable today — no native trace signal exists to normalize; the
connector builds canonical traces from the Logs edge below (see Logs).
Future improvement: claim the `o11y-dev/opentelemetry-hooks` add-on through a
hooks-collection pipeline and normalize its GenAI-semconv traces (which
already carry repo identity attributes) onto the canonical vocabulary. The
`last9/cursorscope` span shape stays out of scope.

## Logs

### Native support

Cursor emits OTLP **logs** natively, from the same Enterprise plan,
configured server-side only under Team Settings → OpenTelemetry Export (not
a client env-var toggle). The scope is `cursor.telemetry`, version `0.1.0`.
Event names take the form `cursor.api.request`, `cursor.api.error`, … and most
record bodies are an unprefixed constant (`api_request`, `api_error`,
`api_correction_<kind>`, `grok_bot_<action>`, …); the `cursor.*` namespace
carries attributes. The wire reference does not pin which OTLP field carries
the event name, so the edge reads both the record's top-level event name and
the `event.name` attribute. The exception is the opt-in
`conversation_content` family (`cursor.conversation.user_message`,
`assistant_message`, `tool_io`; off by default; Cloud Agents, local agents,
and Grok Bot), whose body is the scrubbed message text or one side of a tool
call (MCP, and also builtin on Cloud and local agents); every record of that family carries the always-present
`cursor.conversation.content_truncated` attribute. Admins toggle
each family (`model_usage`, `tool_calls`, `skills_hooks_plugins`,
`cloud_agents`, `grok_bot_agent_actions`, `conversation_content`,
`security_events`) per destination; the last two are off by default. Transport is OTLP/HTTP binary protobuf to `/v1/logs` only;
the wire supports neither gRPC nor JSON. Coverage spans the `desktop`,
`cli`, `cloud_agent`, `bugbot`, `grok_bot`, and `sdk` surfaces via
`cursor.surface`. Delivery is at-least-once, deduplicated on
`cursor.event.id`; exported logs carry no OTel `trace_id` or `span_id`.

### Connector mapping

The connector is a logs-to-traces edge: it claims records whose scope
starts with `cursor.telemetry` and that carry `cursor.conversation.id`,
deduplicates redelivered records on `cursor.event.id` while their burst is
still open (a redelivery that arrives after the burst closed starts a new
burst and trace), correlates each burst of records for a conversation into a
deterministic trace, and emits one `invoke_agent cursor` root with a
`chat <model>` child per `api_request`. Records the chat spans do not
consume (unjoined errors and corrections, skill/hook/cloud-agent/Grok Bot
records) land on the root as span events carrying **name and timestamp
only**.

Span events, `coding_agent.source.event`, and the record-kind checks all name
a record from its **OTLP event name**, never its body: the connector drops
the `cursor.` namespace and joins the dotted segments with underscores
(`cursor.api.request` → `api_request`, `cursor.skill.activated` →
`skill_activated`). Three families whose event name omits a kind the
body carries (`cursor.api.correction`, `cursor.cloud_agent.pull_request`,
`cursor.cloud_agent.setup`) append it from the documented always-present
kind attribute, so `api_correction_not_billed_errored`,
`cloud_agent_pull_request_opened`, and `cloud_agent_setup_completed` keep the
names the bodies gave them. The wire now documents
two more such families, `cursor.cloud_agent.project_invite` and
`cursor.cloud_agent.environment_build`. The connector does not append their
kind, so they appear as `cloud_agent_project_invite` and
`cloud_agent_environment_build`. A record that carries no event name at all — the
pinned fixture, and any client predating event names — is named by its
constant body; no other record reads its body for a name.

The opt-in `conversation_content` family is declined whole at parse: its
body is prompt, response, or tool I/O text, and the event name
(`cursor.conversation.*`) or the family's always-present
`cursor.conversation.content_truncated` attribute identifies it. Those
records contribute no span, span event, or attribute to canonical output;
they still reach the raw pipeline branch.

Event-to-span mapping:

| Raw log event | Canonical output |
|---|---|
| `api_request` | `chat <model>` span |
| `api_error` joined to an in-burst `api_request` | chat span Status = Error |
| `api_error` whose request sat in an earlier burst | root span event (name only) |
| `api_correction_<kind>` joined to an in-burst request | chat span event named `api_correction_<kind>` (name only) |
| `api_correction_<kind>`, unjoined | root span event (name only) |
| `grok_bot_tool_result`, `grok_bot_mcp_tool_call` (`grok_bot` surface, Action Recording on) | `execute_tool <tool>` span |
| `skill_activated`, `hook_execution_complete`, `cloud_agent_*`, other `grok_bot_*` | root span events (name only) |
| any record without `cursor.conversation.id` (optional on the wire; for example `cloud_agent.project_invite` `sent`, or an `environment_build` no agent started) | never emitted (declined at parse) |
| `cursor.conversation.*` (opt-in; body is the scrubbed message or tool I/O text) | never emitted (declined at parse: no span event, no `coding_agent.source.event`, no attributes) |
| `plugin_installed` | never emitted (the record carries no conversation id, so the standing no-conversation-id policy declines it at parse) |

**Event names survive.** The wire puts a correction's kind in its body and in
the always-present `cursor.api.correction.kind`, so
`api_correction_not_billed_errored` stays fully readable as a span-event name
even after that attribute drops.

#### Attribute matrix

Status is one of **mapped** (remapped onto the canonical key; a parenthetical
names any wire condition under which the key is absent), **dropped**
(deliberately removed from canonical output; recoverable only via a raw
preservation pipeline branch), or **not provided** (the source never emits a
raw key that would map there).

##### api_request → chat

The wire reference does not say whether `input_tokens` includes cached tokens,
and no live capture exists, so the edge copies it unchanged. Cursor's hooks and
SDK include the cache; its Admin API usage events leave it out. Until a capture
from an Enterprise destination settles it, do not assume Cursor's
`gen_ai.usage.input_tokens` follows the
[canonical meaning](../canonical-attributes.md) that the other edges follow.

| Raw key | Canonical key | Status |
|---|---|---|
| `cursor.api.request.input_tokens` | `gen_ai.usage.input_tokens` | mapped (copied unchanged; cache inclusion unverified, see above) |
| `cursor.api.request.output_tokens` | `gen_ai.usage.output_tokens` | mapped |
| `cursor.api.request.cache_read_tokens` | `gen_ai.usage.cache_read.input_tokens` | mapped |
| `cursor.api.request.cache_creation_tokens` | `gen_ai.usage.cache_write.input_tokens` | mapped |
| `cursor.model.name` | `gen_ai.request.model` | mapped (absent when the wire omits the optional model; also names the span, which then falls back to bare `chat`) |
| `cursor.conversation.id` | `gen_ai.conversation.id` | mapped (on the root; also the burst key) |
| `cursor.api.billable` → `coding_agent.cursor.billable` | — | dropped (billing detail outside the vocabulary) |
| `cursor.event.id` | — | dropped (wire dedupe key; consumed internally) |
| `cursor.usage_event.id` | — | dropped (join key to error/correction records; consumed internally) |
| `cursor.source_event.id` | — | dropped |
| `cursor.request.id` | — | dropped |
| `cursor.grok_bot.turn.id` (`grok_bot` surface only) | — | dropped |
| `cursor.api.request.duration_ms` (`grok_bot` surface only, optional) | — | dropped (chat spans stay point spans) |
| any duration/latency field on other surfaces | — | not provided (hook, setup, and action durations ride non-chat records) |

##### invoke_agent cursor root

| Raw key | Canonical key | Status |
|---|---|---|
| `service.name` (resource) | `service.name` (resource) | mapped (kept as a canonical resource key; constant `cursor`) |
| `service.version` (resource) | `coding_agent.client.version` | mapped (absent when the resource carries no `service.version`, which is usual on cloud-agent and bugbot resources and always true on `sdk`; desktop/CLI clients send it) |
| `cursor.conversation.id` | `gen_ai.conversation.id` | mapped |
| first record's event name | `coding_agent.source.event` | mapped (the flattened event name, `api_request`; a `cursor.conversation.*` record is declined at parse, so it can never set this) |
| `cursor.surface`, `cursor.entrypoint` (resource) | — | dropped |
| `cursor.user.id` (resource) | `coding_agent.user.id` | mapped (absent when `capture_identity` is off or the resource has no user, e.g. a cloud-agent run started with a team API key or service account) |
| `cursor.team.id` (resource) | `coding_agent.team.id` | mapped (absent when `capture_identity` is off) |
| `cursor.user.email` (resource) | `coding_agent.user.email` | mapped (absent when `capture_identity` is off, when the resource carries no user — a team API-key or service-account run sends no user attributes at all — or when the member has no email: the wire withholds it for teams on Privacy Mode (Legacy)) |
| `cursor.user.account_id` (resource) | — | dropped |
| `cursor.project.id`, `cursor.organization.id` (resource); `cursor.project.name` (log) | — | dropped |
| turn-total usage rollup (summed token counts on the root) | — | dropped (usage lives on chat spans only; sum them for turn totals) |
| connector close reason (`quiet`/`timeout`/`evicted`/`shutdown`) | — | dropped (was **connector-derived**, never a model stop reason; timeouts surface as root span Status Error and every close shows up in the `otelcol_coding_agent_turns_emitted` metric's `finish_reason` label) |
| events-truncated flag | — | dropped (still exposed via `otelcol_coding_agent_turns_truncated`) |

##### grok_bot_tool_result / grok_bot_mcp_tool_call → execute_tool

Grok Bot is the only surface whose tool calls arrive as log records, and only
with Action Recording on; the IDE, CLI, cloud-agent, and bugbot surfaces
record tool calls as the `cursor.tool.calls` metric and, only with the Tool
I/O opt-in, as `cursor.conversation.tool_io` logs, which the connector
declines. One row is one
settled call. A builtin call that re-ran after a transient model-stream
failure produces two rows sharing a call id, so two spans.

| Raw key | Canonical key | Status |
|---|---|---|
| `cursor.tool.name` | `gen_ai.tool.name` | mapped (also names the span; a row without it emits as bare `execute_tool`) |
| `cursor.grok_bot.tool_call.id` | `gen_ai.tool.call.id` | mapped (absent when the row carries none; the wire puts it on every `mcp_tool_call` and marks it optional on `tool_result`) |
| record kind | `gen_ai.tool.type` | mapped (`builtin` for `tool_result`, `mcp` for `mcp_tool_call`) |
| `cursor.grok_bot.tool_result.outcome` = `error` / `cursor.tool.status` = `failure` | span Status = Error, message `tool execution failed` | mapped to status (`denied`, `cancelled`, and `success` leave the status unset; the attribute itself drops) |
| `cursor.grok_bot.tool_result.duration_ms`, `cursor.grok_bot.mcp.duration_ms` | — | dropped (used for span bounds only: start = timestamp − duration; a row without one is a zero-length span) |
| `cursor.grok_bot.tool_result.error_category`, `…target_host`, `cursor.mcp.server.name`, `cursor.grok_bot.mcp.*`, `cursor.grok_bot.turn.id`, `cursor.grok_bot.provenance`, `cursor.grok_bot.event.sequence`, `cursor.grok_bot.initiated_by` | — | dropped |

##### Root/chat span events (errors, corrections, skill/hook/cloud-agent records)

Every event here used to carry `coding_agent.cursor.*` copies of its wire
attributes; each copy now drops and the events keep names and timestamps
only:

| Former attribute | Source raw key | Status |
|---|---|---|
| `coding_agent.cursor.event_id` | `cursor.event.id` | dropped (dedupe key, consumed internally) |
| `coding_agent.cursor.model` | `cursor.model.name` (on `api_error`) | dropped |
| `coding_agent.cursor.usage_event_id` | `cursor.usage_event.id` | dropped (join key, consumed internally) |
| `coding_agent.cursor.correction.kind` | `cursor.api.correction.kind` | dropped (kind survives in the event name: `api_correction_<kind>`) |
| `coding_agent.cursor.skill.{name,trigger,source}` | `cursor.skill.*` | dropped (event name `skill_activated` survives) |
| `coding_agent.cursor.plugin.name` | `cursor.plugin.name` | dropped (`plugin_installed` records never emit at all — no conversation id; the optional plugin attribute on `skill_activated` drops with that event name surviving) |
| `coding_agent.cursor.hook.{name,type,outcome,duration_ms}` | `cursor.hook.*` | dropped (event name `hook_execution_complete` survives) |
| `coding_agent.cursor.pull_request.{kind,number,draft}` | `cursor.cloud_agent.pull_request.*` | dropped (cloud-agent event name survives) |
| `coding_agent.cursor.setup.{kind,duration_ms,reason}` | `cursor.cloud_agent.setup.*` | dropped (cloud-agent event name survives) |
| `coding_agent.cursor.artifact.{file_name,content_type}` | `cursor.cloud_agent.artifact.*` | dropped (cloud-agent event name survives as `cloud_agent_artifact`; before the wire-event-name rule landed in PR #104 this event was named `cloud_agent_artifact_created` from the record body — the wire documents `cursor.cloud_agent.artifact` with no kind attribute, so there is no suffix to restore, and anything matching on the old name needs the new one) |
| `coding_agent.cursor.mcp.server.name` | `cursor.mcp.server.name` | dropped (cloud-agent event name survives) |

Attributes that never had a `coding_agent.cursor.*` copy drop the same way,
leaving only the event name: `cursor.api.billable` on `api_error`,
`cursor.plugin.name` on `hook_execution_complete`, the `cloud_agent_commit`
and `cloud_agent_review_followup` attributes (`vcs.*`, `cursor.commit.*`,
`cursor.review.*`, `cursor.parent.conversation.id`,
`cursor.bugbot.finding.id`), and every `cursor.grok_bot.*` attribute. The newer
`cursor.skill.{path,content_hash,metadata.*}`, `cursor.environment.id`,
`cursor.cloud_agent.{project_invite,environment_build}.*`,
`cursor.security.*`, and `client.address` attributes drop too. The
`cursor.conversation.*` attributes reach no canonical output at all, because
the record carrying them is declined whole at parse.

#### Connector-written attributes

The connector writes these itself rather than remapping them from raw keys;
they appear on every emitted span except where noted:

- `coding_agent.source` = `normalized`
- `coding_agent.client.name` = `cursor`
- `coding_agent.source.event` = originating record's event name (`api_request`, …)
- `gen_ai.operation.name` = `invoke_agent` / `chat` / `execute_tool`
- `gen_ai.agent.name` = `cursor` (invoke_agent root only)

#### Canonical keys with no Cursor source

| Canonical key | Status |
|---|---|
| `gen_ai.response.time_to_first_chunk` | not provided (no first-chunk timing on the wire) |
| `gen_ai.response.finish_reasons` | not provided (Cursor logs no model stop reason) |
| `gen_ai.response.id` / `gen_ai.response.model` | not provided |
| `gen_ai.usage.total_tokens` / `gen_ai.usage.reasoning.output_tokens` | not provided |
| `gen_ai.provider.name` | not provided (the wire never names the upstream provider; the connector does not guess one) |
| `gen_ai.request.max_tokens` / `gen_ai.request.stream` | not provided |
| `gen_ai.request.reasoning.level` / `coding_agent.request.service_tier` | not provided |
| `coding_agent.request.attempt` | not provided |
| `gen_ai.event.start_time` / `gen_ai.event.end_time` | not provided |
| `coding_agent.terminal.type` | not provided |
| `coding_agent.usage.cost` | not provided (`cursor.cost.usage` is a metric with no conversation id; the logs carry no cost) |
| `gen_ai.tool.name` / `gen_ai.tool.call.id` / `gen_ai.tool.type` | mapped on the Grok Bot surface only (see the tool table); not provided for every other surface |
| `gen_ai.tool.status` / `gen_ai.agent.id` / `gen_ai.agent.version` | not provided |
| `server.address` / `server.port` | not provided |
| `exception.*` | not provided (errors surface as chat span Status Error) |
| `coding_agent.agent.parent_id` | not provided (subagents get their own `cursor.conversation.id`; the Cloud Agent join keys sit in opt-in `tool_io` records that the connector declines, and `cursor.grok_bot.root_turn.id` is a turn id, not an agent id) |

## Metrics

### Native support

Native, from the same Enterprise-plan export, over OTLP/HTTP to
`/v1/metrics`. Each destination picks delta (the default) or cumulative
temporality. Per [docs/metrics.md](../metrics.md), three monotonic Sums:

| Metric | Type | Attributes |
|---|---|---|
| `cursor.token.usage` | Monotonic Sum, `{token}` | `cursor.token.type` (Always: input/output/cache_read/cache_creation), `cursor.model.name` (Optional, routed-intent collapsed), `cursor.api.status` (Optional: success/errored/aborted), `cursor.api.billable` (Optional bool) |
| `cursor.tool.calls` | Monotonic Sum, `{call}`, value 1 per call | `cursor.tool.kind` (Always: builtin/mcp), `cursor.tool.name` (Always), `cursor.tool.status` (Always: success/failure/aborted), `cursor.mcp.server.name` (MCP only) |
| `cursor.cost.usage` | Monotonic Sum, USD | `cursor.model.name` (Optional, same collapse rules), `cursor.api.status` (Optional), `cursor.api.billable` (Optional bool) |

`cursor.team.id` and `cursor.project.id` (cloud Projects) ride as resource
attributes, not datapoint attributes,
and datapoints carry no correlation ids (no conversation, request, or usage
event id). Per-conversation analysis uses the `cursor.api.request` logs,
grouped on `cursor.conversation.id`.

### Connector mapping

Not applicable — the connector only registers `logs-to-traces` and
`traces-to-traces` connector pipelines (connector/codingagentconnector/factory.go);
it does not process OTel metrics for any harness.

## Sources

- Cursor (Grok Build) OpenTelemetry Export (source IPs, families, conversation
  content, delivery, limitations): https://docs.grok.com/build/agents-window/enterprise/opentelemetry-export
  — page dated 2026-12-10, checked 2026-12-25
- OTel Wire Reference (resource attributes, per-event bodies and presence
  rules, delivery semantics): https://docs.grok.com/build/agents-window/enterprise/opentelemetry-export/wire
  — page dated 2026-12-10, checked 2026-12-25
- Rename announcement: https://grok.com/news/cursor-is-now-grok-build —
  checked 2026-12-25
- Cursor hook tooling:
  https://github.com/o11y-dev/opentelemetry-hooks/tree/v0.16.0 (`setup.sh`,
  `README.md`, `docs/telemetry-reference.md`, `otel_hooks/workspace.py`),
  https://github.com/last9/cursorscope/tree/v0.3.7 (`src/gen-ai-semconv.js`,
  `src/telemetry.js`) — checked 2026-12-25 (v0.3.7 is still the latest release)
- Cursor proxy architecture (client → `api2.cursor.sh`):
  https://speedscale.com/blog/peeking-under-the-hood-of-cursor/ — checked
  2026-10-19
- [docs/otel-signals.md](../otel-signals.md) — signal-support summary, Cursor row refreshed 2026-12-25
- [docs/metrics.md](../metrics.md) — Cursor metrics catalog, refreshed 2026-12-25
- [docs/harnesses.md](../harnesses.md) — Cursor research record, refreshed 2026-12-25
