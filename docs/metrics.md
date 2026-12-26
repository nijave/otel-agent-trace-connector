# Coding-agent harness OTel metrics reference

This document records, for each coding-agent harness that emits OpenTelemetry
metrics, the instrument names and the attributes/dimensions each instrument
carries. It complements `docs/harnesses.md`, which covers trace and log
surfaces, and [docs/otel-signals.md](otel-signals.md), which answers
directly whether each harness supports traces, logs, and metrics at all;
this file drills into the metrics dimension only. It does not propose
connector support; it records what the sources say so a decision can rest on
evidence.

Connector scope note: the connector still normalizes only traces and logs —
metrics pass through unmodified. The distribution ships a reference metrics
pipeline ([examples/otelcol-metrics.yaml](../examples/otelcol-metrics.yaml))
that converts delta to cumulative before Prometheus remote write, because
Claude Code and Cursor export delta temporality by default and the remote
write exporter drops non-cumulative monotonic sums and histograms. With more
than one replica, the example's `collector_replica` label keeps each
replica's series separate; sum it away when querying (see
[docs/multi-instance-ha.md](multi-instance-ha.md)).

Research refreshed 2026-08-21 against primary sources (official docs and the
harnesses' own source trees). Provider schemas are not stable APIs; treat the
attribute names below as snapshots, not contracts. On 2026-10-19 each
supported harness was re-audited with pinned citations in
[docs/harnesses/](harnesses/); where this file's findings predate those
audits, the matrix files are authoritative.

Each entry carries a sourcing marker:

- **Source** — attribute keys read directly from instrument creation/recording
  code. Key names are exact as in source.
- **Docs** — attribute tables from official documentation.
- **Not enumerated** — the source defines the instrument but no attribute list
  exists, or the instrument has no production recording call site.

## Summary

| Harness | Metric catalog | Attribute source | Notes |
| --- | --- | --- | --- |
| **Codex** | counters + histograms | Source | session tags on most instruments |
| **Claude Code** | 8 counters | Docs | monitoring docs (checked 2026-10-19) |
| **openai-v2 / util-genai** | histograms | Source + Docs | GenAI semconv spec |
| **Strands** | counters + histograms | Source | TS SDK diverges from Python |
| **Cline** | 30+ instruments | Source (legacy branch) | v4.1.30 records a subset; tokens are logs |
| **Cursor** | 3 delta sums | Docs | resource attrs, not datapoint attrs |
| **Hermes** | 20 gauges + Relay metrics | Source | gauges are gateway health only |
| **Pi** | counters + histograms | Source | extension, no model label |
| **OpenCode plugin** | counters + histograms | Source | `@devtheops` extension |
| **Kilo** | none | n/a | traces + logs only |
| **OpenHands** | none exported | n/a | in-process metrics only |

## Codex

Verified from source (repo clone commit `4f39251`): `codex-rs/otel` crate plus
core call sites. Session metrics carry a fixed tag set appended to every
datapoint; global-client metrics carry none. Re-verified against the
`rust-v0.163.0` tag (commit `83086188`, checked 2026-10-19; see
[docs/harnesses/codex.md](harnesses/codex.md)). Checked again against the
source at `rust-v0.180.0` (commit `cc8ab2ea`, 2026-12-25): the instruments in
the table are still defined. Not every tag set was re-read.

The default `otel.metrics_exporter` is `statsig`, which sends to OpenAI and
follows `[analytics] enabled`. Since Codex 0.163.0
([openai/codex#52278](https://github.com/openai/codex/issues/52278)) a custom
OTLP metrics exporter works even with analytics turned off: set
`otel.metrics_exporter` to an `otlp-http` or `otlp-grpc` exporter in
`~/.codex/config.toml`, or to `"none"` to turn it off. The published
[advanced-config docs](https://developers.openai.com/codex/config-advanced)
say the same (checked 2026-12-25).

**Session tags** (appended to every session metric): `auth_mode` (optional),
`session_source`, `originator`, `service_name` (optional), `model`,
`app.version`. Global-client metrics (`codex.mcp.tools.*`,
`codex.remote_models.*`, `codex.plugins.startup_sync`) get no session tags.

| Metric | Type | Attributes (beyond session tags) |
| --- | --- | --- |
| `codex.thread.started` | Counter | `is_git`, `is_worktree` |
| `codex.conversation.turn.count` | Counter | none explicit |
| `codex.turn.network_proxy` | Counter | `active`, `tmp_mem_enabled` |
| `codex.tool.call` | Counter | `tool`, `success`, `sandbox`, `sandbox_policy`; MCP tools add `mcp_server`, `mcp_server_origin`; `product_sku` when set |
| `codex.tool.unified_exec` | Counter | `tty` |
| `codex.websocket.request` | Counter | `success` |
| `codex.websocket.event` | Counter | `kind` (WS message type, e.g. `response.completed`, or `parse_error`/`unknown`), `success` |
| `codex.plugins.startup_sync` | Counter | `transport` = git/http/export_archive, `status` = success/failure; no session tags |
| `codex.turn.e2e_duration_ms` | Histogram | none explicit |
| `codex.turn.ttft.duration_ms` | Histogram | none explicit |
| `codex.turn.ttfm.duration_ms` | Histogram | none explicit |
| `codex.turn.token_usage` | Histogram | `token_type` = total/input/cached_input/cache_write_input/output/reasoning_output, `tmp_mem_enabled` |
| `codex.turn.tool.call` | Histogram | `tmp_mem_enabled` |
| `codex.tool.call.duration_ms` | Histogram | `tool`, `success`, `sandbox`, `sandbox_policy` (+ `mcp_server`, `mcp_server_origin` for MCP) |
| `codex.websocket.request.duration_ms` | Histogram | `success` |
| `codex.mcp.tools.list.duration_ms` | Histogram | `cache` = hit/miss; no session tags |
| `codex.mcp.tools.cache_write.duration_ms` | Histogram | `status` = success/failure; no session tags |
| `codex.mcp.tools.fetch_uncached.duration_ms` | Histogram | `trigger` = initial/explicit (only when `is_codex_apps_mcp_server`), else none; no session tags |
| `codex.startup_prewarm.duration_ms` | Histogram | `status` = cancelled/ready/failed or unavailable status |
| `codex.remote_models.load_cache.duration_ms` | Histogram | none; no session tags |
| `codex.shell_snapshot.duration_ms` | Histogram | `version`, `success` |
| `codex.session_started` | Counter | **Not enumerated** — README example only, no production call site |
| `codex.request_latency` | Histogram | **Not enumerated** — README example only, no production call site |

New instrument families in
[`otel/src/metrics/names.rs`](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/otel/src/metrics/names.rs)
that were not there at 0.163.0 include these, not enumerated in the table:
`codex.exec_command.*`, `codex.websocket.connect` (and `.duration_ms`),
`codex.multi_agent.spawned`, `codex.turn.pre_sampling.duration_ms`,
`codex.turn.critical_path.*`, `codex.responses.reasoning_replay`,
`codex.responses.reasoning_items_removed`, and
`codex.additional_context` (and `.value_bytes`).

The Last9 Codex doc's attribute keys are stale against this source revision:
it says `type` for token usage where source uses `token_type`, `mode` for
network_proxy where source uses `active`/`tmp_mem_enabled`, and `tool.name`
where source uses `tool`. Source keys above are authoritative.

## Claude Code

Claude Code emits eight counters under meter scope
`com.anthropic.claude_code`, enabled with `CLAUDE_CODE_ENABLE_TELEMETRY=1` and
`OTEL_METRICS_EXPORTER=otlp`. Temporality defaults to delta
(`OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE=cumulative` switches it).
Every metric also carries the standard attributes (`session.id`, `user.id`,
`organization.id`, `terminal.type`, and others, some behind
`OTEL_METRICS_INCLUDE_*` cardinality switches). Attribute table from the
monitoring docs (checked 2026-10-19):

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

Full catalog with the monitoring-docs citation:
[docs/harnesses/claude-code.md](harnesses/claude-code.md#metrics).

## openai-v2 / util-genai

Two emission modes. Default mode (pinned to semconv v1.30.0) records metrics
from `opentelemetry-instrumentation-openai-v2`; the experimental mode
(`OTEL_SEMCONV_STABILITY_OPT_IN=gen_ai_latest_experimental`) records them from
`opentelemetry-util-genai`. Since util-genai 1.0b0 the opt-in gate is gone:
`OTEL_SEMCONV_STABILITY_OPT_IN` is ignored, `is_experimental_mode()` always
returns true, and openai-v2 2.4b0 always records chat completions through the
util-genai handler (checked 2026-10-19; see
[docs/harnesses/genai-scopes.md](harnesses/genai-scopes.md)). The default
mode below now requires util-genai older than 1.0b0 without the opt-in.

Check of 2026-12-25 (source review, not a wire capture): openai-v2 2.4b0 only
imports with util-genai 1.1b0 or older. The tables below describe that pair.
[util-genai 1.4b0](https://github.com/open-telemetry/opentelemetry-python-genai/blob/012ae263f09669f2e01f8a73040ca3cade30c87b/util/opentelemetry-util-genai/src/opentelemetry/util/genai/_instruments.py),
which `opentelemetry-instrumentation-genai-openai` 1.4b0 requires, no longer
creates `gen_ai.client.token.usage` and defines these instruments:

- Durations (s): `gen_ai.client.inference.duration`,
  `gen_ai.client.embeddings.duration`, `gen_ai.client.invoke_agent.duration`,
  `gen_ai.client.operation.duration` (operations without their own metric),
  `gen_ai.execute_tool.duration`, `gen_ai.retrieval.duration`,
  `gen_ai.invoke_agent.duration`.
- Token histograms: `gen_ai.client.inference.operation.input_tokens`,
  `gen_ai.client.inference.operation.output_tokens`,
  `gen_ai.client.embeddings.operation.input_tokens`.
- Token counters: `gen_ai.client.inference.usage.` plus `input_tokens`,
  `output_tokens`, `cache_read.input_tokens`, `cache_write.input_tokens` or
  `reasoning.output_tokens`.
- Streaming (s): `gen_ai.client.inference.time_to_first_chunk`,
  `gen_ai.client.inference.time_per_output_chunk`.
- Agent call counts: `gen_ai.invoke_agent.inference_calls`,
  `gen_ai.invoke_agent.tool_calls`.

### Default mode (Source)

The table records the semconv v1.30.0 spellings this mode pins to; the current
GenAI registry renames `gen_ai.system` to `gen_ai.provider.name` and moves the
service tier into the `openai.` namespace.

| Metric | Type | Attributes |
| --- | --- | --- |
| `gen_ai.client.operation.duration` | Histogram (s) | `gen_ai.operation.name`, `gen_ai.system` (=`openai`), `gen_ai.request.model` + conditional `error.type`, `gen_ai.response.model`, `gen_ai.openai.response.service_tier`, `gen_ai.openai.response.system_fingerprint`, `server.address`, `server.port` |
| `gen_ai.client.token.usage` | Histogram ({token}) | common attrs above + `gen_ai.token.type` = `input` \| `completion` |
| `gen_ai.client.operation.embeddings.duration` | Histogram (s) | common attrs above + `gen_ai.embeddings.dimension.count` |
| `gen_ai.client.operation.embeddings.usage` | Histogram ({token}) | common attrs above + `gen_ai.embeddings.dimension.count` + `gen_ai.token.type` |

### Experimental / util-genai mode (Source)

| Metric | Type | Attributes |
| --- | --- | --- |
| `gen_ai.client.operation.duration` | Histogram (s) | `gen_ai.operation.name`, `gen_ai.request.model`, `gen_ai.provider.name`, `server.address`, `server.port`, `gen_ai.response.model`, + invocation metric attributes; `error.type` added on error |
| `gen_ai.client.token.usage` | Histogram ({token}) | same base set + `gen_ai.token.type` = `input` \| `output` |
| `gen_ai.client.operation.time_to_first_chunk` | Histogram (s) | same base set (recorded on first stream chunk); python-contrib util does not ship this |
| `gen_ai.client.operation.time_per_output_chunk` | Histogram (s) | same base set (recorded on later stream chunks); python-contrib util does not ship this |

The GenAI semconv spec (Docs) sets requirements for these four metrics:
`gen_ai.operation.name` Required; `gen_ai.provider.name` Required
(token.usage / time_to_first_chunk / time_per_output_chunk) or Conditionally
Required (operation.duration); `gen_ai.request.model` Conditionally Required;
`server.port` Conditionally Required if `server.address` set;
`gen_ai.response.model` Recommended; `server.address` Recommended;
`gen_ai.token.type` Required (token.usage); `error.type` Conditionally Required
on error (operation.duration).

## Strands

Verified from source (`strands-py/src/strands/telemetry/metrics_constants.py`,
`metrics.py`, `event_loop.py`, `config.py`; source review of `python/v1.71.0`,
2026-12-25). Since 1.70.0, `OTEL_SDK_DISABLED=true` or
`STRANDS_OTEL_DISABLED=true` turns these metrics off.

| Metric | Type | Attributes/Dimensions |
| --- | --- | --- |
| `strands.event_loop.cycle_count` | Counter | `event_loop_cycle_id` (when the caller passes attrs) |
| `strands.event_loop.start_cycle` | Counter | `event_loop_cycle_id` |
| `strands.event_loop.end_cycle` | Counter | `event_loop_cycle_id` (sometimes absent — see note) |
| `strands.event_loop.cycle_duration` | Histogram | `event_loop_cycle_id` (sometimes absent — see note) |
| `strands.event_loop.latency` | Histogram | none (recorded with no attributes) |
| `strands.model.time_to_first_token` | Histogram | none (recorded with no attributes) |
| `strands.tool.call_count` | Counter | `tool_name`, `tool_use_id` |
| `strands.tool.success_count` | Counter | `tool_name`, `tool_use_id` |
| `strands.tool.error_count` | Counter | `tool_name`, `tool_use_id` |
| `strands.tool.duration` | Histogram | `tool_name`, `tool_use_id` |
| `strands.event_loop.input.tokens` | Histogram | none |
| `strands.event_loop.output.tokens` | Histogram | none |
| `strands.event_loop.cache_read.input.tokens` | Histogram | none |
| `strands.event_loop.cache_write.input.tokens` | Histogram | none |

The normal event-loop path calls `end_cycle(..., attributes={"event_loop_cycle_id": ...})`,
but the tool-execution and interrupt paths call `end_cycle(...)` with no
attributes, so `end_cycle`/`cycle_duration` datapoints are sometimes
attribute-less. Token and latency histograms always record with no attributes.
Resource attributes (meter level): `service.name`, `service.version`,
`telemetry.sdk.name`, `telemetry.sdk.language`; no meter-level default
attributes.

The TS SDK (`strands-ts/src/telemetry/meter.ts`) uses different instrument
names — `gen_ai.agent.cycle.count`, `gen_ai.agent.invocation.count`,
`gen_ai.agent.cycle.duration`, `gen_ai.agent.tool.call.count`,
`gen_ai.agent.tool.error.count`, `gen_ai.agent.tool.duration`,
`gen_ai.agent.tokens.input`, `gen_ai.agent.tokens.output`,
`gen_ai.agent.model.latency`, `gen_ai.server.time_to_first_token` — most
recorded with no attributes; tool metrics carry `gen_ai.tool.name`.

## Cline

Call sites checked from source at tag `v4.1.30` (checked 2026-12-25) and on the
`legacy-extension` branch (commit `776137024`). **At v4.1.30 the classic
metric-recording methods no longer exist**: in the extension's telemetry
service only `cline.errors.*`, `cline.hooks.*`, `cline.ai_output.*`,
`cline.grpc.response.size_bytes`, and `cline.migration.*` have live metric
call sites, and the SDK core adds `cline.compaction.cancelled.total`. The
turns/tokens/cost/cache/tools/api/workspace metrics are still defined in the
`METRICS` const but have no recording call site; token usage flows as OTel log
events from the SDK core (see [docs/harnesses.md](harnesses.md#cline)). Full
attribute sets exist on the `legacy-extension` branch. The attribute lists
below date from the 2026-08-21 review and were not re-verified, except for the
new compaction row. In the table, "main only" and "both" include v4.1.30.

**Standard attributes merged into every metric** (`getStandardAttributes`):
`extension_version`, `platform`, `platform_version`, `cline_type`, `os_type`,
`os_version`, `is_remote_workspace`, `is_dev` (+ conditional `device_id`,
`userId`, `organization_id`, `organization_name`, `member_id`,
`host_plugin_version`, `extension_variant`). The OTel provider stringifies
`undefined` attribute values to the literal `"undefined"`.

| Metric | Type | Attributes (on top of standard attrs) | Recorded on |
| --- | --- | --- | --- |
| `cline.turns.total` | counter | `ulid`, `provider`, `model`, `source`, `mode` | legacy only |
| `cline.turns.per_task` | histogram | `ulid`, `provider`, `model`, `source`, `mode` | legacy only |
| `cline.tokens.input.total` / `.output.total` | counter | `ulid`, `provider`, `model` | legacy only |
| `cline.tokens.input.per_response` / `.output.per_response` | histogram | `ulid`, `provider`, `model` | legacy only |
| `cline.cost.total` / `cline.cost.per_event` | counter / histogram | `ulid`, `provider`, `model`, `currency`="USD" (+ `mode` on conversation-turn path) | legacy only |
| `cline.cache.write.tokens.total` / `cline.cache.read.tokens.total` | counter | `ulid`, `provider`, `model` (+ `mode` on conversation-turn path) | legacy only |
| `cline.cache.hits.total` | counter | `ulid`, `model`, `provider`="gemini" (only when `cacheHit`) | legacy only |
| `cline.tool.calls.total` / `.per_task` | counter / histogram | `ulid`, `tool`, `model`, `success`, `autoApproved` | legacy only |
| `cline.errors.total` / `cline.errors.per_task` | counter / histogram | `ulid`, `model`, `provider`, `error_status`, `error_type`, `failure_phase` (+ conditional `error_class` on legacy) | both |
| `cline.api.ttft.seconds` | histogram | `ulid`, `provider`, `model`, `apiFormat`, `mode` (gemini path: `ulid`, `model`, `provider`="gemini") | legacy only |
| `cline.api.duration.seconds` | histogram | `ulid`, `provider`, `model`, `apiFormat`, `scope`="task", `mode` (or gemini path) | legacy only |
| `cline.api.throughput.tokens_per_second` | histogram | `ulid`, `model`, `provider`="gemini" | legacy only |
| `cline.hooks.executions.total` | counter | `ulid`, `hookName`, `status`, conditional `source`, conditional `toolName` | both |
| `cline.hooks.duration.seconds` | histogram | same hook attrs | both |
| `cline.hooks.failures.total` | counter | hook attrs + `errorType` (defaults "unknown") | both |
| `cline.hooks.cancellations.total` | counter | hook attrs | both |
| `cline.hooks.context_modifications.total` | counter | hook attrs | both |
| `cline.hooks.cache.accesses.total` | counter | `hookName`, `cacheHit` = "true"/"false" | both |
| `cline.ai_output.accepted/rejected.lines_added/deleted/changed.total` | counter | `ulid`, `tool`, `provider`, `model`, `source` | both |
| `cline.ai_output.accepted/rejected.files_created/deleted/moved.total` | counter | `ulid`, `tool`, `provider`, `model`, `source` (conditional on truthy count) | both |
| `cline.grpc.response.size_bytes` | histogram | `service`, `method`, conditional `request_id` | both |
| `cline.workspace.active_roots` | gauge | `is_multi_root` | legacy only |
| `cline.cache.write/read.tokens.per_event` | histogram | `ulid`, `provider`, `model` | legacy only |
| `cline.migration.*` (10 metrics) | counter/histogram/gauge | `migration_type`="legacy_task_to_sdk_session", `outcome`, `reason` | main only |
| `cline.compaction.cancelled.total` | counter | `mode`, `strategy` | main only |

## Cursor

Verified from official docs (full attribute tables transcribed). All three
metrics are monotonic Sums, delta by default; a destination can select
cumulative.

| Metric | Type | Attributes |
| --- | --- | --- |
| `cursor.token.usage` | Monotonic Sum, `{token}` | `cursor.token.type` (Always: input/output/cache_read/cache_creation), `cursor.model.name` (Optional, routed-intent collapsed), `cursor.api.status` (Optional: success/errored/aborted), `cursor.api.billable` (Optional bool) |
| `cursor.tool.calls` | Monotonic Sum, `{call}`, value 1 | `cursor.tool.kind` (Always: builtin/mcp), `cursor.tool.name` (Always), `cursor.tool.status` (Always: success/failure/aborted), `cursor.mcp.server.name` (MCP only) |
| `cursor.cost.usage` | Monotonic Sum, USD | `cursor.model.name` (Optional, same collapse rules), `cursor.api.status` (Optional), `cursor.api.billable` (Optional bool) |

Resource attributes (not datapoint attrs): `service.name`="cursor",
`service.version`, `cursor.team.id` (Always, int), `cursor.surface`
(desktop/cli/cloud_agent/bugbot/grok_bot/sdk/unspecified), `cursor.entrypoint`,
`cursor.user.id`, `cursor.user.email`, `cursor.user.account_id`,
`cursor.project.id`. No
`cursor.session.id` attribute exists on metrics — metric datapoints carry no
correlation IDs (no conversation, request, or usage event id); those appear
on logs only. Per-conversation analysis uses the `cursor.api.request` logs,
grouped on `cursor.conversation.id` (wire reference checked 2026-12-25; see [docs/harnesses/cursor.md](harnesses/cursor.md)).

## Hermes

Verified from source at
[v1.1.1](https://github.com/NousResearch/hermes-agent/blob/v1.1.1/agent/monitoring/gateway_health_export.py) on 2026-12-25 (source
review, not a wire capture): `agent/monitoring/gateway_health.py`,
`gateway_health_export.py`, `cron_health.py`, `memory_health.py`. The only
OTel instrument creation in the Hermes tree is
`meter.create_observable_gauge(...)` under meter `hermes.gateway.health`; all
20 metrics are observable gauges. They export only when
`monitoring.gateway_health_export` and `monitoring.export.otlp` are enabled
with an endpoint.

**Base attribute set** (gateway, platform, and memory metrics):
`service.instance.id` (sha256 hashed), `service.version`,
`hermes.supervision_mode`
(systemd|s6|container|launchd|manual|unknown).

| Metric | Type | Attributes |
| --- | --- | --- |
| `hermes.gateway.up` | gauge | base |
| `hermes.gateway.state` | gauge | base + `hermes.gateway.state` (value always 1) |
| `hermes.gateway.active_agents` | gauge | base |
| `hermes.gateway.busy` | gauge | base |
| `hermes.gateway.drainable` | gauge | base |
| `hermes.gateway.restart_requested` | gauge | base |
| `hermes.gateway.background_work` | gauge | base |
| `hermes.gateway.background_delegations` | gauge | base |
| `hermes.platform.up` | gauge | base + `hermes.platform`, `hermes.platform.state` |
| `hermes.platform.degraded` | gauge | base + `hermes.platform`, `hermes.platform.state`, `hermes.error_code` (bucket: auth_failed/rate_limited/timeout/network_error/invalid_config/startup_failed/platform_fatal/unknown) |
| `hermes.cron.scheduler.heartbeat_age_seconds` | gauge | none (`{}`) |
| `hermes.cron.scheduler.last_success_age_seconds` | gauge | none (`{}`) |
| `hermes.cron.scheduler.catch_up_occurrences` | gauge | none (`{}`) |
| `hermes.cron.jobs.enabled` | gauge | none (`{}`) |
| `hermes.cron.jobs.running` | gauge | none (`{}`) |
| `hermes.cron.jobs.overdue` | gauge | none (`{}`) |
| `hermes.cron.store.writable` | gauge | none (`{}`) |
| `hermes.cron.store.skipped_runs` | gauge | none (`{}`) |
| `hermes.gateway.previous_exit` | gauge | base + `hermes.previous_exit` (none/unclean/suspected_oom/oom_kill_host/watchdog/watchdog_memory_starved/oom_kill_cgroup/unknown; value always 1) |
| `hermes.gateway.memory_pressure` | gauge | base + `hermes.memory_pressure` (ok/elevated/critical/unknown; value always 1) |

`hermes.platform.*` series exist only for platforms in the gateway's runtime
status. The two cron age gauges are absent when the ticker has no timestamp.
Every group is fail-open, so a gauge is absent when its source cannot be read.

Resource attributes (all 20 gauges): `service.name`="hermes-gateway",
`service.instance.id`, `telemetry.scope`="gateway_health", plus
config-supplied allowlisted keys (`service.namespace`, `service.version`,
`deployment.environment.name`, `cloud.provider`, `cloud.platform`,
`cloud.region`). The profile name is not exported. The
`hermes_cli/observability/` shared metrics are a separate, non-OTel usage
package.

The bundled NeMo Relay exporter is a second metrics source. It exports metric
marks, plus a `gen_ai.client.operation.time_to_first_chunk` histogram for
streamed model calls with a known provider
([otel_metrics.rs](https://github.com/NVIDIA/NeMo-Relay/blob/1.0.0/crates/observability/src/otel_metrics.rs)). See
[docs/harnesses.md](harnesses.md#hermes) for how to enable it.

## Pi

Verified from source (`mprokopov/pi-otel-telemetry`, `/tmp/pi-otel/index.ts`,
single source file). **No metric carries an `llm.model` label** — the source
comment says "no model label to avoid series fragmentation"; `llm.model` is a
trace span attribute only. This contradicts the npm README (which lists
`llm.model` labels) and refines the GitHub README (which omits the common
attrs).

**Common attrs on every metric** (`commonMetricAttrs`): `user.name` (always),
`host.name` (always), `environment` (only if `OTEL_RESOURCE_ATTRIBUTES`
contains `environment=...`). Caveat (checked 2026-10-19, per
[docs/harnesses/pi.md](harnesses/pi.md)): the common attrs exist only on the
repository's `main`
([0beaa10](https://github.com/mprokopov/pi-otel-telemetry/blob/0beaa10e5bf82865260fccd3b4bc95c117d8238f/index.ts));
the only npm release, `pi-otel-telemetry` 1.0.0 (2026-03-09), records the
same 8 instruments with only `tool.name` on the tool metrics.

| Metric | Type | Labels |
| --- | --- | --- |
| `pi.tokens.input` | Counter | `user.name`, `host.name`, `environment`? |
| `pi.tokens.output` | Counter | `user.name`, `host.name`, `environment`? |
| `pi.tool.calls` | Counter | `tool.name` + common |
| `pi.tool.errors` | Counter | `tool.name` + common (only when `isError`) |
| `pi.tool.duration` | Histogram (ms) | `tool.name` + common |
| `pi.turns` | Counter | `user.name`, `host.name`, `environment`? |
| `pi.prompts` | Counter | `user.name`, `host.name`, `environment`? |
| `pi.session.duration` | Histogram (s) | `user.name`, `host.name`, `environment`? |

`tool.name` is the raw tool name from the pi event (e.g. `bash`, `read`,
`write`, `edit`).

## OpenCode plugin

Verified from source (`@devtheops/opencode-plugin-otel`, `src/otel.ts` +
handler files; v2.1.0, checked 2026-12-25). Plugin 2.x targets OpenCode 2 only
(the OpenCode 1 plugin is on the `v1` branch). This is the extension path;
native OpenCode OTel registers only OTLP trace and log exporters — no native
metrics (see [docs/harnesses/opencode.md](harnesses/opencode.md)). Plugin 2.x
does not emit `opencode.lines_of_code.count`/`.total`.

**Common attributes on every metric point** (`ctx.commonAttrs`): `project.id`
(absent when the plugin cannot resolve the session's project) + every user-configured `OPENCODE_SPAN_ATTRIBUTES` `key=value` pair.
Every metric also carries `session.id`. Metric prefix `opencode.` is
configurable via `OPENCODE_METRIC_PREFIX`.

| Metric | Type | Attributes |
| --- | --- | --- |
| `opencode.session.count` | Counter | `session.id`, `is_subagent` (bool) |
| `opencode.token.usage` | Counter | `session.id`, `model`, `agent`, `type` ∈ {input, output, reasoning, cacheRead, cacheCreation} (no `reasoning` when `OPENCODE_COMBINE_REASONING_TOKENS` folds it into `output`) |
| `opencode.cost.usage` | Counter | `session.id`, `model`, `agent` |
| `opencode.commit.count` | Counter | `session.id` |
| `opencode.tool.duration` | Histogram | `session.id`, `tool_name`, `success` (bool) |
| `opencode.cache.count` | Counter | `session.id`, `model`, `agent`, `type` ∈ {cacheRead, cacheCreation} |
| `opencode.session.duration` | Histogram | `session.id` |
| `opencode.message.count` | Counter | `session.id`, `model`, `agent` |
| `opencode.session.token.total` | Histogram (var named `sessionTokenGauge` but is a Histogram) | `session.id` |
| `opencode.session.cost.total` | Histogram (var named `sessionCostGauge` but is a Histogram) | `session.id` |
| `opencode.model.usage` | Counter | `session.id`, `model`, `provider`, `agent` |
| `opencode.retry.count` | Counter | `session.id` |
| `opencode.subtask.count` | Counter | `session.id`, `agent.type`="subagent" |

## No OTel metrics

**Kilo** — traces and logs only. The docs' OpenTelemetry section names no
metrics, and the `v7.11.3` source wires only OTLP trace and log exporters, with
no `/v1/metrics`
([otlp.ts](https://github.com/Kilo-Org/kilocode/blob/v7.11.3/packages/core/src/observability/otlp.ts);
source review 2026-12-25).

**OpenHands** — metrics are in-process Python objects only: `llm.metrics`
(`accumulated_cost`, `accumulated_token_usage` with prompt/completion/
cache_read/cache_write/reasoning tokens + `context_window`, `costs`,
`token_usages`, `response_latencies`) and `conversation.conversation_stats`.
No OTLP metrics export. Tracing goes through Laminar (OTel instrumentation
layer).

## Doc-vs-source disagreements

- **Pi**: the npm README lists `llm.model` labels on metrics; the source
  omits the label entirely (trace-span-only attribute). The common
  `user.name`/`host.name`/`environment` attrs exist only on repo `main` —
  npm 1.0.0 records `tool.name` only (checked 2026-10-19).
- **Codex**: the Last9 doc's keys are stale — `type` vs source `token_type`,
  `mode` vs `active`/`tmp_mem_enabled`, `tool.name` vs `tool`.
- **Cursor**: `cursor.team.id` is a resource attribute, not a datapoint
  attribute, and no `cursor.session.id` exists on metrics. The resource list
  also carries `cursor.user.email` and `cursor.user.account_id`, and
  `cursor.surface` includes the `grok_bot` and `sdk` surfaces (checked
  2026-12-25).
- **OpenCode plugin**: the `@devtheops` plugin's older catalog lists
  `opencode.lines_of_code.*`; 2.x does not emit them (v2.1.0, checked
  2026-12-25).
- **Cline**: the npm/GitHub README catalog implies the turns/tokens/cost/
  cache/tools/api/workspace metrics record on `main`; the source deletes
  those call sites (v4.1.30, checked 2026-12-25).

## Sources

- Codex OTel: https://github.com/openai/codex (codex-rs/otel/README.md,
  codex-rs/otel/src/metrics/config.rs, codex-rs/core call sites); exporter
  behavior re-verified at `rust-v0.163.0` (commit `83086188`) with
  openai/codex#52278 and the
  [0.163.0 release notes](https://github.com/openai/codex/releases/tag/rust-v0.163.0)
  — checked 2026-10-19; instrument names re-checked at `rust-v0.180.0`
  (commit `cc8ab2ea`) — checked 2026-12-25
- Claude Code monitoring: https://code.claude.com/docs/en/monitoring-usage
  (eight-counter catalog — checked 2026-10-19)
- openai-v2 instrumentation:
  https://github.com/open-telemetry/opentelemetry-python-contrib/tree/main/instrumentation-genai/opentelemetry-instrumentation-openai-v2
- util-genai:
  https://github.com/open-telemetry/opentelemetry-python-genai/tree/main/util/opentelemetry-util-genai
- GenAI semconv metrics: https://github.com/open-telemetry/semantic-conventions-genai
- Strands metrics: https://strandsagents.com/docs/user-guide/sdk/observability-evaluation/metrics/
  and https://github.com/strands-agents/harness-sdk/tree/python/v1.71.0/strands-py/src/strands/telemetry
- Cline telemetry source, v4.1.30:
  https://github.com/cline/cline/tree/v4.1.30/sdk/packages/core/src/services/telemetry
  and https://github.com/cline/cline/tree/v4.1.30/apps/vscode/src/services/telemetry
- Cursor OTel Wire Reference: https://docs.grok.com/build/agents-window/enterprise/opentelemetry-export/wire
  (resource attributes — checked 2026-10-19)
- Hermes Agent v1.1.1: https://github.com/NousResearch/hermes-agent/tree/v1.1.1
  (agent/monitoring/); NeMo Relay 1.0.0:
  https://github.com/NVIDIA/NeMo-Relay/tree/1.0.0 — checked 2026-12-25
- Pi extension: https://github.com/mprokopov/pi-otel-telemetry
- OpenCode plugin: https://github.com/DEVtheOPS/opencode-plugin-otel/blob/v2.1.0/README.md
  (v2.0.1 — checked 2026-10-19)
- Kilo CLI: https://kilo.ai/docs/code-with-ai/platforms/cli
- OpenHands metrics: https://docs.openhands.dev/sdk/guides/metrics