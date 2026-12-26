# Coding-agent harness telemetry reference

This document records what each coding-agent harness exports over OpenTelemetry,
scoped to the two concerns that matter for the connector's canonical edge:
**token usage** and **project/workspace/repo identity**. It does not propose
connector support; it records what the sources say so a decision can rest on
evidence, and the summary marks which harnesses the connector sorts today.

Research refreshed 2026-08-20 against primary sources (official docs and the
harnesses' own source trees). Provider schemas are not stable APIs; treat the
attribute names below as snapshots, not contracts.
On 2026-12-25 a source and docs review (not a wire capture) updated the
harness entries; [follow-ups.md](follow-ups.md) lists what it left open.

Separate documents track what each supported harness emits after
normalization: [docs/canonical-attributes.md](canonical-attributes.md) holds
the closed canonical vocabulary, and [docs/harnesses/](harnesses/) holds one
raw → canonical mapping matrix per harness. On 2026-10-19 each supported
harness was re-audited there with pinned citations; where this file's summary
predates those audits, the matrix files are authoritative. The summary below
describes the wire, not canonical output: a "yes" in the token-usage column
means the harness can put usage on the wire, not that every emitted span
carries it.
Conditional availability lives in each harness's matrix file. For the
narrower question of which OTel signal types (traces, logs, metrics) each
harness natively supports, see [docs/otel-signals.md](otel-signals.md) — it
answers that question directly and corrects the Signal column below for
Claude Code, whose native logs signal falls outside this file's scope.

## Summary

| Harness | Signal | Token usage in OTel | Project/repo identity in OTel | OTel metrics | Connector today |
| --- | --- | --- | --- | --- | --- |
| **Claude Code** | native traces (beta) + native logs (see [docs/otel-signals.md](otel-signals.md)) | yes (vendor `*_tokens`; `gen_ai.usage.*` on spans from 2.1.331) | opt-in `vcs.*` on metrics and events (2.1.269+, `OTEL_METRICS_INCLUDE_REPOSITORY`) | yes (native) | yes (traces edge) |
| **Codex** | structured logs; native traces opt-in (`otel.trace_exporter`, 0.163.0) | provider-dependent (`response.completed` relays what the provider returns) | conversation ID, no repo path | yes (native) | yes (logs edge and traces edge) |
| **Cline** | metrics + logs (no spans) | yes (log events; not through `CLINE_OTEL_*`, see below) | no (VCS type only) | yes (native) | no |
| **Pi** | traces (via extensions) | yes | **yes, real `cwd` path** | via extensions | yes (traces edge, `@amaster.ai/pi-telemetry`) |
| **Kilo** | traces + logs | no (AI SDK spans disabled) | no (SQLite only) | no | no |
| **Cursor** | metrics + logs (native, Enterprise plan) | yes (native) | no (hooks only) | yes (native) | yes (logs edge) |
| **Hermes** | native traces + metrics + logs: gateway health, plus agent telemetry through bundled NeMo Relay (opt-in) | yes, Relay LLM spans (opt-in) | working directory only (Relay `openinference`/`full` spans); no repo | yes (health gauges; Relay metrics) | no |
| **OpenCode** | traces + logs (native, new) | yes (native spans, no cost) | no (plugins add it) | via plugins | yes (traces edge) |
| **OpenHands** | traces (native) | yes (LLM spans; streamed completions carry none) | no (pass it yourself) | no | yes (traces edge) |
| **Antigravity CLI (`agy`)** | traces (via `Stop` hook reading `transcript.jsonl`) | yes (input, output, cache_read; no cache_write/reasoning/cost) | repository name canonical (`vcs.repository.name`); cwd/branch/revision/url raw-only via hook resource attrs | no | yes (traces edge, `antigravity.otel`) |

Codex, Cursor, Claude Code, OpenCode, Pi, OpenHands, and the GenAI-semconv
scopes are the connector's supported edges; the root [README](../README.md)
lists the
required configuration for each. This file focuses on Cline and Kilo,
with Pi, Cursor, Hermes, OpenCode, and OpenHands added from the same research.
The `## OTel metrics` section below covers the metrics dimension.

## Cline

Native, opt-in OpenTelemetry. **Metrics and logs, no distributed traces.**
Source and docs review of VS Code extension v4.1.30, CLI 3.0.77, and SDK
0.2.3 (checked 2026-12-25; no wire capture).

- The docs list `Distributed tracing (not yet implemented)`. The source accepts
  a traces exporter and registers a tracer provider
  ([OpenTelemetryProvider.ts](https://github.com/cline/cline/blob/v4.1.30/sdk/packages/core/src/services/telemetry/OpenTelemetryProvider.ts)),
  but no Cline code starts a span, and the model call sets
  `telemetry: { isEnabled: false }`
  ([ai-sdk.ts](https://github.com/cline/cline/blob/v4.1.30/sdk/packages/llms/src/providers/ai-sdk.ts)).
- Configure with the enterprise Remote Configuration dashboard
  ([docs](https://docs.cline.bot/enterprise-solutions/monitoring/opentelemetry)),
  or with `CLINE_OTEL_*` env vars
  ([docs](https://docs.cline.bot/enterprise-solutions/monitoring/opentelemetry_override)).
  Set the vars in the shell that launches the editor (GUI launches do not
  inherit them). The variables include `CLINE_OTEL_TELEMETRY_ENABLED` (`true`),
  `CLINE_OTEL_METRICS_EXPORTER` / `CLINE_OTEL_LOGS_EXPORTER`
  (`otlp`/`console`), `CLINE_OTEL_EXPORTER_OTLP_PROTOCOL`
  (`grpc`/`http/protobuf`/`http/json`), `CLINE_OTEL_EXPORTER_OTLP_ENDPOINT`,
  `CLINE_OTEL_EXPORTER_OTLP_HEADERS`, plus per-signal endpoints and batch tuning.
- **`CLINE_OTEL_*` does not reach all of Cline.** Only the VS Code extension's
  own telemetry service reads these vars
  ([otel-config.ts](https://github.com/cline/cline/blob/v4.1.30/apps/vscode/src/shared/services/config/otel-config.ts)).
  The SDK core, which emits `task.tokens`, has a separate configuration: `OTEL_*`
  values that the release builds can set at build time, replaced by Remote
  Configuration when that sets OpenTelemetry
  ([sdk-telemetry.ts](https://github.com/cline/cline/blob/v4.1.30/apps/vscode/src/sdk/sdk-telemetry.ts),
  [telemetry-config.ts](https://github.com/cline/cline/blob/v4.1.30/sdk/packages/shared/src/services/telemetry-config.ts),
  [integration.ts](https://github.com/cline/cline/blob/v4.1.30/sdk/packages/core/src/remote-config/integration.ts)).
  The CLI does not read `CLINE_OTEL_*`. So, from source, an env-var collector
  gets no token usage; not confirmed on the wire.
- The SDK exporters use OTLP `http/json` only.
- `service.name` is `cline`, or `cline-hub-daemon` for the shared hub daemon
  ([daemon/telemetry.ts](https://github.com/cline/cline/blob/v4.1.30/sdk/packages/core/src/hub/daemon/telemetry.ts)).
  The source builds the resource itself; we found no code that reads
  `OTEL_SERVICE_NAME` or `OTEL_RESOURCE_ATTRIBUTES`.
- Metrics: `cline.errors.*`, `cline.hooks.*`, `cline.ai_output.*`,
  `cline.grpc.response.size_bytes`, `cline.migration.*`, and
  `cline.compaction.cancelled.total`. The turn, token, cost, cache, tool, and
  API instruments are defined but not recorded (see
  [docs/metrics.md](metrics.md#cline)).
- Logs: the record body is the event name, such as `user.*`, `task.*`,
  `workspace.*`, `ui.*`, `hooks.*`, or `host.*`.

**Token usage — yes,** on log events. The attribute names below come from
source
([core-events.ts](https://github.com/cline/cline/blob/v4.1.30/sdk/packages/core/src/services/telemetry/core-events.ts),
[agent-events.ts](https://github.com/cline/cline/blob/v4.1.30/sdk/packages/core/src/services/agent-events.ts)); the
[official events reference](https://docs.cline.bot/enterprise-solutions/monitoring/opentelemetry-events)
lists different names (`tokens_in`, `cached_tokens`, `cost`, `tokens_total`).
- `task.tokens` (primary agent usage only): `ulid`, `tokensIn` (uncached),
  `tokensOut` (without reasoning), `cacheWriteTokens`, `cacheReadTokens`,
  `provider`, `model`; `totalCost` and `reasoningTokenCount` can be absent.
- `task.conversation_turn` and `task.completed` carry no token counts.

**Project/repo identity — none found.** `workspace.initialized` carries
`root_count`, `vcs_types`, `is_multi_root`, `has_git`, and `has_mercurial`
([core-events.ts](https://github.com/cline/cline/blob/v4.1.30/sdk/packages/core/src/services/telemetry/core-events.ts)).
The docs also list `workspace.vcs_detected` with a hashed root path, but we
found no code that emits it at v4.1.30, and `workspace.path_resolved` has no
production caller. You get the VCS type, not the repo name, directory path, or
remote URL.

## Pi

No single built-in OTLP surface; telemetry comes from **third-party
extensions**, which differ in attribute naming. The relevant ones:

- `pi-otel-telemetry` (auto-discovered by pi from the extensions directory;
  [upstream README](https://github.com/mprokopov/pi-otel-telemetry), checked
  2026-10-19).
- `@the-agency/pi-observability` (GenAI-semconv spans).
- `pi-otel` (NikiforovAll) and `maxmalkin/pi-OTEL` (GenAI-semconv spans).
- `devkade/pi-opentelemetry` (traces + metrics + diagnostics, privacy profiles).

Config is via `~/.pi/agent/settings.json` (or project `.pi/settings.json`)
`otel` block, or `OTEL_*`/`PI_OTEL_*` env vars.

**Token usage — yes.**
- `pi-otel-telemetry`: `session.tokens.input`/`output` (session span),
  `llm.usage.input_tokens`/`output_tokens` (turn span), plus
  `pi.tokens.input`/`pi.tokens.output` counters.
- `@the-agency/pi-observability`: `gen_ai.usage.input_tokens`,
  `output_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`,
  `total_tokens`, plus `cost.input_usd`/`output_usd`/`total_usd`.

**Project/repo identity — yes, real path, un-hashed.**
- `pi-otel-telemetry`: `session.id` (session file path), `session.cwd`
  (**working directory**), `user.email`, `user.name`, `user.full_name`,
  `host.name`.
- `@the-agency/pi-observability`: `pi.session.id`, `pi.session.cwd`
  (**working directory**), `pi.session.file` (path to `.pi` session file), plus
  loaded skills/tools/commands.
- Upstream pi session transcripts carry `cwd` in the session header; the
  workspace label derives from the cwd basename.

Pi is the only harness of the three that exports the actual working directory
(un-hashed) alongside token usage. Caveat: attribute names are not standardized
across extensions (custom `session.cwd`/`llm.usage.*` vs `gen_ai.*` +
`pi.session.*`).

## Kilo

Kilo Code CLI (`@kilocode/cli`, a fork of OpenCode). Native OTLP export. Last
verified 2026-12-25 against `v7.11.3` by source and docs review, not a wire
capture.

- `OTEL_EXPORTER_OTLP_ENDPOINT` turns export on. The CLI posts OTLP/HTTP JSON
  traces and logs to `<endpoint>/v1/traces` and `/v1/logs`. It also reads
  `OTEL_EXPORTER_OTLP_HEADERS` and `OTEL_RESOURCE_ATTRIBUTES`
  ([otlp.ts](https://github.com/Kilo-Org/kilocode/blob/v7.11.3/packages/core/src/observability/otlp.ts)).
  `experimental.openTelemetry` does not turn export on. It controls Kilo's
  product telemetry.
- **Traces also need product telemetry.** The
  [official docs](https://github.com/Kilo-Org/kilocode/blob/v7.11.3/packages/kilo-docs/pages/code-with-ai/platforms/cli.md)
  say the product telemetry opt-out does not control OTLP export. In the
  source, only logs behave that way. A span is exported only if it starts with
  a telemetry permit
  ([exporter](https://github.com/Kilo-Org/kilocode/blob/v7.11.3/packages/core/src/kilocode/otlp.ts),
  [permit](https://github.com/Kilo-Org/kilocode/blob/v7.11.3/packages/opencode/src/kilocode/telemetry.ts)).
  Kilo issues no permit when product telemetry is off
  (`experimental.openTelemetry: false`, `KILO_TELEMETRY_LEVEL=off`) or an
  organization policy disables telemetry. A session gets one only if the
  running process created it (forked sessions do not count).
- The default `service.name` is `opencode`, not `kilo`. Other resource
  attributes include `service.version`, `deployment.environment.name`,
  `opencode.client`, `opencode.run`, and `service.instance.id`.
- Tool spans are named `Tool.execute` and carry `tool.name`, `session.id`,
  `message.id`, and `tool.call_id` (absent when the call has no ID)
  ([tools.ts](https://github.com/Kilo-Org/kilocode/blob/v7.11.3/packages/opencode/src/session/tools.ts)).
  The official docs also list request spans with `http.method`, `http.path`,
  and `opencode.*` params. This review did not find those in the source.

**Token usage — none in OTLP.**
[PR #9669](https://github.com/Kilo-Org/kilocode/pull/9669) removed the AI SDK
`ai.*`/`gen_ai.*` spans for privacy, and `v7.11.3` still sets
`experimental_telemetry: { isEnabled: false }`. No model or token attributes
were found on the remaining spans. Kilo still sends token counts and cost to
its own PostHog analytics (`trackLlmCompletion`).

**Project/repo identity — not in OTLP.** The session store holds `projectID`,
`workspaceID`, and `directory`; no span attribute carrying them was found. To
get a repo dimension, inject it via `OTEL_RESOURCE_ATTRIBUTES`.

**Connector interaction.** Kilo's trace scope name is its service name
([Effect `OtlpTracer`](https://github.com/Effect-TS/effect-smol/blob/effect%404.0.0-beta.83/packages/effect/src/unstable/observability/OtlpTracer.ts)),
so by default it is `opencode`, the exact scope the OpenCode edge claims. Kilo
emits none of the `ai.*` span names that edge rewrites, so the edge claims
these groups and produces no canonical spans. This comes from source analysis
and has not been run against a Kilo wire capture.

## Cursor

Cursor (renamed the Grok Build desktop app on 2026-11-30; wire names are still
`cursor.*`) has **native OpenTelemetry Export** on the
**Enterprise plan**, server-side, and **metrics + logs only — no traces**.
This updates the earlier assumption that Cursor's OTel only came from
hooks/plugins.

- Configured by admins in **Team Settings → OpenTelemetry Export** (server-side,
  not a client env-var toggle). OTLP/HTTP binary protobuf to `/v1/metrics` and
  `/v1/logs`; gRPC and JSON not supported. Scope `cursor.telemetry`/`0.1.0`.
- Covers the desktop, cli, cloud_agent, bugbot, grok_bot, and sdk surfaces via
  `cursor.surface`. The Grok Build TUI documents its own separate stream, not audited here.
- Normal delivery: metrics at-most-once, logs at-least-once (dedupe on
  `cursor.event.id`). No prompt or tool content unless a team opts in,
  except scrubbed shell command text and URLs on Grok Bot action records.

**Token usage — yes, natively.** Metric `cursor.token.usage` (by
`cursor.token.type` = input/output/cache_read/cache_creation) plus the
`cursor.api.request` log carrying `input_tokens`/`output_tokens`/
`cache_read_tokens`/`cache_creation_tokens`, and best-effort `cursor.cost.usage`.
Metric datapoints carry **no correlation IDs**; per-session token attribution
requires joining the `cursor.api.request` logs on `cursor.conversation.id`.

**Project/repo identity — not native.** The native wire exposes only opaque
team/user ids, surface, entrypoint, and a conversation UUID — no working
directory, repo name, branch, or project. You must use hook tooling to get repo
identity:

- **`opentelemetry-hooks`** (`o11y-dev`): installs into `~/.cursor/hooks.json`,
  emits GenAI-semconv **traces** (logs opt-in) with `o11y.client.workspace`,
  `o11y.client.repository_root`, `vcs.repository.name`, `vcs.ref.head.name`,
  and a SHA-256 of a credential-free normalized Git remote
  (`o11y.client.repository.remote.sha256`) as of v0.16.0. Reconstructed scopes
  use `execute_tool`/`invoke_agent`.
- **`last9/cursorscope`**: Node hook collector; span shape `invoke_agent Cursor`
  (attrs `cursor.repo`, `gen_ai.request.model`, `gen_ai.conversation.id`),
  `execute_tool` (with `gen_ai.tool.name`), subagent `invoke_agent`.
- **OpenLIT CLI**: supports Cursor via vendor hooks, not native.

## Hermes

Hermes Agent is **Nous Research's open-source autonomous CLI + multi-channel
messaging-gateway agent** (`github.com/NousResearch/hermes-agent`, Python),
distinct from the Hermes 3/4 model families. It tops OpenRouter token-volume
rankings (~17T+ tokens).

Last verified 2026-12-25 against Hermes Agent v1.1.1, NeMo Relay 1.0.0 (the
version v1.1.1 locks), and hermes-otel 2.1.1. This was a source and docs
review, not a wire capture.

Hermes has two separate native OTel paths, both opt-in, plus third-party
plugins.

**Gateway monitoring** (`agent/monitoring/`) covers gateway service health
and diagnostics only
([source](https://github.com/NousResearch/hermes-agent/blob/v1.1.1/agent/monitoring/events.py),
[docs](https://github.com/NousResearch/hermes-agent/blob/v1.1.1/apps/docs/content/en/developer-guide/gateway-monitoring.md)):

- Spans `hermes.gateway_health` and `hermes.cron_execution`, scope
  `hermes.monitoring`.
- Logs for `gateway_diagnostic` events, with a constant body.
- `hermes.*` gauges (see [docs/metrics.md](metrics.md#hermes)).
- OTLP/HTTP. It needs `monitoring.gateway_health_export.enabled`,
  `monitoring.export.otlp.enabled`, and `monitoring.export.otlp.endpoint` in
  `config.yaml`. The OTel SDK is the `otlp` extra, installed on first use when
  policy permits.

It carries no prompts, messages, tool arguments or results, session history,
usage analytics, or tokens.

**NeMo Relay** records the agent conversation path: sessions, turns, model
calls, tool calls, and delegated agents
([Hermes docs](https://github.com/NousResearch/hermes-agent/blob/v1.1.1/apps/docs/content/en/integrations/nemo-relay.md)). Hermes
installs `nemo-relay` only on Python 3.14, on macOS arm64, Linux x86_64 or
ARM64, and Windows x86_64 or ARM64
([pyproject.toml](https://github.com/NousResearch/hermes-agent/blob/v1.1.1/pyproject.toml)). Export needs an enabled
`observability` component in a Relay `plugins.toml` (user or system file, or
`HERMES_NEMO_RELAY_PLUGINS_TOML`). With that component active, a set
`OTEL_EXPORTER_OTLP_ENDPOINT` (or per-signal variant) also starts export
without an endpoint block, with prompt and response messages on the spans
([Hermes docs](https://github.com/NousResearch/hermes-agent/blob/v1.1.1/apps/docs/content/en/developer-guide/relay-shared-metrics.md)).

- Trace projections: `gen_ai`, `openinference`, and `full`. The default
  instrumentation scope is `opentelemetry`
  ([plugin.rs](https://github.com/NVIDIA/NeMo-Relay/blob/1.0.0/crates/observability/src/plugin.rs)).
- `gen_ai` spans are `invoke_agent`, `chat`, and `execute_tool`, with
  `gen_ai.conversation.id`
  ([otel_genai.rs](https://github.com/NVIDIA/NeMo-Relay/blob/1.0.0/crates/observability/src/otel_genai.rs)).
- Relay also exports OTLP logs (from its marks) and OTLP metrics (from metric
  marks, plus `gen_ai.client.operation.time_to_first_chunk` for streamed
  calls). It has no `gen_ai.client.token.usage` metric.
- Relay skips managed recording for a later overlapping turn in one session
  and for a model or tool call nested inside an active managed callback.

**Token usage — yes, through Relay.** `gen_ai` model spans carry
`gen_ai.usage.input_tokens`, `output_tokens`, `cache_read.input_tokens`,
`cache_write.input_tokens`, and `reasoning.output_tokens`, each only when the
provider reports it
([otel_genai.rs](https://github.com/NVIDIA/NeMo-Relay/blob/1.0.0/crates/observability/src/otel_genai.rs)). Routes other than OpenAI Chat
Completions, OpenAI Responses, and Anthropic Messages can lack normalized
model fields. The gateway monitoring path has no token data.

**Plugins.** Token data is also on Hermes's lifecycle hooks
(`post_api_request` carries a `usage` dict). Hermes's plugin catalog lists
**`briancaffey/hermes-otel`** (`hermes plugins install hermes_otel`, Hermes
0.21 or later), which exports traces, metrics, and logs. It uses Relay's span
names (`invoke_agent hermes.session` → `hermes.turn` → `chat …` /
`execute_tool …`), under scope `hermes-otel-plugin`, with `gen_ai.usage.*` and
`llm.token_count.*` tokens and `hermes.cost.*` cost
([README](https://github.com/briancaffey/hermes-otel/blob/hermes-otel-v2.1.1/README.md),
[semconv.py](https://github.com/briancaffey/hermes-otel/blob/hermes-otel-v2.1.1/hermes_otel/semconv.py)). Its content capture is `full` by
default. `nujovich/hermes-telemetry` records tokens and cost to SQLite, not
OTel.

**Project/repo identity — working directory only.** Relay scopes the session
and turn with `{"cwd": ...}` input when Hermes knows the logical working
directory
([relay_cwd.py](https://github.com/NousResearch/hermes-agent/blob/v1.1.1/agent/relay_cwd.py)). The `openinference` and `full`
projections put it on those spans as `nemo_relay.start.input.cwd`
([openinference.rs](https://github.com/NVIDIA/NeMo-Relay/blob/1.0.0/crates/observability/src/openinference.rs), [otel.rs](https://github.com/NVIDIA/NeMo-Relay/blob/1.0.0/crates/observability/src/otel.rs)); the
`gen_ai` projection does not. Neither Relay nor hermes-otel emits a repository
name, branch, or remote URL. The gateway monitoring path emits none of these.

Maintainer policy (PR #9596 closed as not-planned) keeps integrations with
external observability backends as standalone plugins, not core.

## OpenCode

OpenCode (`anomalyco/opencode`, formerly `sst/opencode`) is the most-starred
open-source coding agent (~236K GitHub stars on 2026-12-25). Two major lines
exist: 1.x (`opencode-ai`, `latest` 1.19.6) and the 2.x rewrite (`@opencode/cli`,
2.6.7). **The connector supports 1.x only.** 2.x documents OTLP traces and logs,
but ignores `experimental.openTelemetry`, emits no `ai.*` spans, and puts its
spans (some with `gen_ai.*` attributes) in the `effect` scope, which no
connector edge claims (source review of v2.6.7, 2026-12-25; see
[OpenCode 2.x](harnesses/opencode.md#opencode-2x-not-claimed)).

The rest of this section describes 1.x. There, native OTel (traces + logs only)
shipped AI SDK span export in v1.4.5 (2026-04-15,
[anomalyco/opencode#22526](https://github.com/anomalyco/opencode/pull/22526));
1.x releases since then emit the Vercel AI SDK spans the connector claims when
`experimental.openTelemetry: true` and `OTEL_EXPORTER_OTLP_ENDPOINT` is set
(source re-verified against 1.19.6, checked 2026-12-25; see
[docs/harnesses/opencode.md](harnesses/opencode.md)). The richer story
(metrics, cost, repo identity) comes from plugins. V1 plugins do not run on 2.x.

Two independent native paths:
- **Vercel AI SDK spans** (`ai.streamText`, `ai.toolCall`), enabled by
  `experimental.openTelemetry: true`; every span gets `session.id` (`ses_…`)
  via a tracer proxy.
- **Effect spans** (`Tool.execute` with `tool.name`/`message.id`/`tool.call_id`)
  and Effect logs, exported whenever `OTEL_EXPORTER_OTLP_ENDPOINT` points at a
  collector.

**Token usage — yes, native on spans.** `ai.usage.*` (input/output/
cache-read/reasoning/total) on the root span, plus
`gen_ai.usage.input_tokens`/`output_tokens` on per-step spans. No cost. Richer
per-message token+cost data exists internally (`Session.getUsage`) but is not
exported to OTel natively.

**Project/repo identity — none natively.** Only `session.id`, a user id (the
literal `unknown` unless the config sets `username`), and a random
`opencode.run` id. No cwd, repo, branch, or remote URL. Plugins add
identity:
- **`felixti/opencode-otel-plugin`** — OTel GenAI semconv matching the
  canonical model exactly (`invoke_agent opencode` → `chat {model}` →
  `execute_tool {tool}`) with full VCS identity (`vcs.repository.url.full`,
  `vcs.repository.ref.name`, `enduser.id` = git author email,
  `opencode.directory`, `opencode.worktree`). No cost.
- **`@devtheops/opencode-plugin-otel`** — de-facto standard (SigNoz/Grafana/
  Honeycomb/Datadog docs); plugin 2.x targets OpenCode 2 only, with the
  OpenCode 1 plugin on its `v1` branch. Metrics + logs + traces using **OpenInference**
  conventions; full token/cost metrics; repo identity only as a hashed
  `project.id` (`Hash.fast("git-remote:<normalized-remote>")`).
- **`opentelemetry-hooks`** — traces + logs with `cwd` + `session_id`; no tokens.

## OpenHands

OpenHands (`OpenHands/OpenHands`, formerly All-Hands-AI) runs on the
`software-agent-sdk` (Python), which is where native OTel lives — via the
Laminar SDK (`lmnr`) as the OTel layer, exporting standard OTLP traces. The
main repo itself is now Agent Canvas, a TypeScript web app with an optional
Electron desktop build and PostHog analytics, not OTel.

**Token usage — yes, on LLM spans.** `gen_ai.usage.input_tokens`,
`gen_ai.usage.output_tokens`, `llm.usage.total_tokens`, `gen_ai.usage.cost`,
`gen_ai.system`, `gen_ai.request.model`, `gen_ai.response.model`. Each LLM
call produces two chat spans — the SDK's `llm.<model>` wrapper and lmnr's
nested `litellm.completion` — and the wrapper carries the cache-token counts
(`gen_ai.usage.cache_read_input_tokens`/`cache_creation_input_tokens`, `0`
when nothing hit the cache); both spans carry the same values, so summing
cache tokens across all chat spans counts each call twice. Reasoning tokens
stay in-process only. Wire inspection on 2026-10-19 (SDK 1.56.0, lmnr 0.7.67)
found streamed completions carrying no token usage upstream at all; the
per-request dollar cost (`gen_ai.usage.cost`) rides the wrapper spans (see
[docs/harnesses/openhands.md](harnesses/openhands.md)).

**Project/repo identity — not attached.** The workspace working dir exists
in-process but is never written to spans; the desktop app deliberately does not
forward repo/branch/workspace to the agent-server. You get
`lmnr.association.properties.session_id` (conversation UUID), `user_id` (if set
by the deployment), and `conversation.tags.*` (automation run identity, not
repo). To get repo identity you must pass it yourself via `observability_metadata`
or `tags` at conversation start.

**Desktop UI environment.** In the local Canvas stack (the `agent-canvas`
command and the Electron app, which imports the same launcher in-process),
the agent-server child starts with Canvas's own process environment merged
in, so OTLP variables set where Canvas starts reach the SDK (checked
2026-10-19; see [docs/harnesses/openhands.md](harnesses/openhands.md)). An
app launched from a desktop launcher sees the desktop session's environment,
not a shell's.

## OTel metrics

Whether each harness emits OTel metrics, with the instrument names. Research
refreshed 2026-08-21; instrument names come from source or vendor docs unless
noted.

**Native OTel metrics:**
- **Codex** — in-tree `codex-rs/otel` crate. Counters `codex.thread.started`,
  `codex.conversation.turn.count`, `codex.tool.call`, `codex.tool.unified_exec`,
  `codex.websocket.request`, `codex.plugins.startup_sync`; histograms
  `codex.turn.e2e_duration_ms`, `codex.turn.ttft/ttfm.duration_ms`,
  `codex.turn.token_usage` (by `token_type`), `codex.turn.tool.call`,
  `codex.mcp.tools.*.duration_ms`, `codex.websocket.request.duration_ms`. The
  default `otel.metrics_exporter` is `statsig`, which sends to OpenAI and
  follows `[analytics] enabled`; since Codex 0.163.0
  ([openai/codex#52278](https://github.com/openai/codex/issues/52278)) a
  custom OTLP metrics exporter works even with analytics turned off — set
  `[otel.metrics_exporter.otlp-http]` in `~/.codex/config.toml`, or
  `otel.metrics_exporter = "none"` to disable (checked 2026-10-19; see
  [docs/harnesses/codex.md](harnesses/codex.md)).
- **Claude Code** — eight counters under meter scope
  `com.anthropic.claude_code`: `claude_code.session.count`,
  `claude_code.lines_of_code.count`, `claude_code.pull_request.count`,
  `claude_code.commit.count`, `claude_code.cost.usage`,
  `claude_code.token.usage` (by `type`),
  `claude_code.code_edit_tool.decision`, `claude_code.active_time.total`
  (delta temporality by default).
  `CLAUDE_CODE_ENABLE_TELEMETRY=1` + `OTEL_METRICS_EXPORTER=otlp`
  (checked 2026-10-19; see
  [docs/harnesses/claude-code.md](harnesses/claude-code.md)).
- **openai-v2 / util-genai** — histograms `gen_ai.client.operation.duration`,
  `gen_ai.client.token.usage`; util-genai additionally defines
  `gen_ai.client.operation.time_to_first_chunk` and
  `gen_ai.client.operation.time_per_output_chunk`, recorded only by
  instrumentations that use its shared stream wrappers (openai-v2 2.4b0
  never records them). util-genai 1.4b0 renames most of these (see
  [docs/metrics.md](metrics.md)), and `opentelemetry-instrumentation-genai-openai`
  1.2b0 and later uses a scope the connector does not claim (source review
  2026-12-25). util-genai ≥ 1.0b0 ignores
  `OTEL_SEMCONV_STABILITY_OPT_IN` (checked 2026-10-19; see
  [docs/harnesses/genai-scopes.md](harnesses/genai-scopes.md)). Standard
  OTel SDK config.
- **Strands** — in-tree `MetricsClient`. Counters `strands.event_loop.cycle_count`,
  `strands.event_loop.start_cycle`/`end_cycle`, `strands.tool.call_count`/
  `success_count`/`error_count`; histograms `strands.event_loop.latency`,
  `strands.event_loop.cycle_duration`, `strands.tool.duration`,
  `strands.event_loop.{input,output,cache_read,
  cache_write}.tokens`, `strands.model.time_to_first_token`.
- **Cline** — `cline.errors.*`, `cline.hooks.*`, `cline.ai_output.*`,
  `cline.grpc.response.size_bytes`, `cline.migration.*`, and
  `cline.compaction.cancelled.total` (v4.1.30 source, checked 2026-12-25; see
  [docs/metrics.md](metrics.md#cline)).
- **Cursor** — Enterprise plan, server-side: `cursor.token.usage` (by
  `cursor.token.type`), `cursor.tool.calls` (by `cursor.tool.kind`),
  `cursor.cost.usage`. Delta (default) or cumulative temporality. Metrics + logs
  only, no traces.
- **Hermes** — gateway monitoring records gauges only:
  `hermes.gateway.up/state/busy/drainable/active_agents/background_work/
  background_delegations/restart_requested/previous_exit/memory_pressure`,
  `hermes.platform.up/degraded`, and cron scheduler and store gauges, with no
  token, cost, or usage metrics. The bundled NeMo Relay exporter adds
  `gen_ai.client.operation.time_to_first_chunk` and metric marks (checked
  2026-12-25; see [Hermes](#hermes)).

**No native OTel metrics:**
- **Kilo** — native OTLP traces + logs only; internal telemetry goes to PostHog.
- **OpenHands** — OTel traces only (via Laminar); token/cost/latency metrics
  exist only in-process (`llm.metrics`, `conversation.conversation_stats`), not
  as an OTel/Prometheus endpoint.

**Metrics via third-party extensions/plugins:**
- **Pi** — no native telemetry; every instrument comes from an extension
  (checked 2026-10-19; see [docs/harnesses/pi.md](harnesses/pi.md)).
  `pi-otel-telemetry` (mprokopov): 8 instruments — counters
  `pi.tokens.input`/`output`, `pi.tool.calls`, `pi.tool.errors`, `pi.turns`,
  `pi.prompts`; histograms `pi.tool.duration` (ms), `pi.session.duration` (s)
  (npm 1.0.0 carries only `tool.name` labels; the common
  `user.name`/`host.name`/`environment` attrs exist only on repo `main`).
  `devkade/pi-opentelemetry`: counters `pi.session.count`, `pi.turn.count`,
  `pi.tool_call.count`, `pi.tool_result.count`, `pi.prompt.count`,
  `pi.token.usage`, `pi.cost.usage`; histograms `pi.session.duration`,
  `pi.turn.duration`, `pi.tool.duration`. `pi-otel` (NikiforovAll): opt-in
  `PI_OTEL_METRICS=1` — histograms `gen_ai.client.operation.duration`,
  `gen_ai.client.token.usage`, `gen_ai.client.tool_calls_per_operation` and
  counter `gen_ai.client.tool.calls`. `maxmalkin/pi-OTEL`: counters
  `gen_ai.client.token.usage`, `gen_ai.client.cost`, `pi.tool.calls`,
  `pi.session.compactions`, `pi.provider.retries`, `pi.turn.cancellations`;
  histograms `gen_ai.client.operation.duration`, `pi.tool.duration`.
  `@the-agency/pi-observability`: no metrics.
- **OpenCode** — none native (OpenCode registers only OTLP trace and log
  exporters). Metrics come from plugins:
  `@devtheops/opencode-plugin-otel` v2.1.0 (`opencode.session.count`,
  `opencode.token.usage`, `opencode.cost.usage`, `opencode.commit.count`,
  `opencode.tool.duration`, `opencode.cache.count`,
  `opencode.session.duration`, `opencode.message.count`,
  `opencode.session.token.total`, `opencode.session.cost.total`,
  `opencode.model.usage`, `opencode.retry.count`, `opencode.subtask.count`;
  plugin 2.x does not emit `opencode.lines_of_code.count`/`.total`);
  `@gcornut/opencode-otel` offers 8 counters with a
  `telemetryProfile: "claude-code"` rename (checked 2026-12-25; see
  [docs/harnesses/opencode.md](harnesses/opencode.md)).

## Relevance to the connector

The native OpenCode path is now handled: the connector's traces edge claims
groups whose instrumentation scope is exactly `opencode` and normalizes the
Vercel AI SDK spans. Plugin surfaces (`felixti/opencode-otel-plugin` GenAI
semconv, `@devtheops/opencode-plugin-otel` OpenInference) remain future work.

GitHub Copilot native traces follow the same path: the GenAI edge claims
instrumentation scope `github.copilot`, the Copilot runtime's default (CLI since
v1.0.4, the GitHub Copilot app, and VS Code Agent Host and extension-hosted
sessions). VS Code's deprecated Local harness scopes its spans `copilot-chat`,
so the edge does not claim it. The cloud coding agent has no OTLP export,
so its hooks path stays out of scope; the JetBrains extension shows no
telemetry at all. Research record: verified against primary sources on
2026-08-22.

Pi has support too, through a different extension than this section's
2026-08-20 research surveyed: the traces edge claims groups scoped
`@amaster.ai/pi-telemetry` (the only maintained open OTLP exporter found in the
npm ecosystem on 2026-08-22) and normalizes its custom vocabulary. The other
extensions below (`pi-otel-telemetry`, `@the-agency/pi-observability`,
`devkade/pi-opentelemetry`, …) emit different span names and scopes; each would
need its own claim profile if it gains adoption worth tracking. The repo-level
repo/cwd identity these extensions carry is not yet mapped into canonical
output — the connector drops nothing from the raw pipeline, so identity stays
available there.

OpenHands has support too: the traces edge claims `lmnr.tracer` scope groups
carrying OpenHands markers (the SDK's conversation/step span names or its
delegate flag) and normalizes them into the canonical vocabulary. The
2026-10-19 wire inspection (SDK 1.56.0, lmnr 0.7.67) found streamed
completions carrying no token usage upstream, with the SDK's per-request
dollar cost riding the `llm.<model>` wrapper spans. The desktop UI merges
its own process environment into the agent-server, so OTLP variables set
where Canvas starts reach the SDK; an app launched from a desktop launcher
sees the desktop session's environment, not a shell's.

Antigravity CLI (`agy` 1.6.4) documents no native OTLP exporter; the reference
zero-dependency `Stop` hook (`examples/antigravity-hook/agy_otel_hook.py`)
reads per-step model, token usage, and tool calls from `transcript.jsonl` and
emits bare-named GenAI-semconv spans under scope `antigravity.otel`, which the
GenAI edge claims and normalizes. See
[docs/harnesses/genai-scopes.md](harnesses/genai-scopes.md#antigravityotel).

The connector does not support Cline, Kilo, or Hermes today, and
the approved GenAI semconv design (which claims by instrumentation scope:
`opentelemetry.instrumentation.openai_v2`, `opentelemetry.util.genai`,
`strands.telemetry`, `github.copilot`, `antigravity.otel`) does not cover them
either.

- **Cline** emits metrics/logs, not traces, so it does not fit a traces-edge
  normalizer.
- **Kilo** emits no `ai.*`/`gen_ai.*` spans. Its default scope `opencode` does
  match the OpenCode edge, which then produces nothing (see [Kilo](#kilo)).
- **Cursor**: the native logs surface already feeds the connector's logs edge
  (re-verified against the wire reference on 2026-12-25; `plugin.installed`
  carries no conversation id, so the standing no-conversation-id policy
  declines it).
  Correction records annotate the joined chat span with the correction kind
  rather than dropping its token totals — downstream decides billing
  semantics. Traces and repo identity come only from hook tooling
  (opentelemetry-hooks/cursorscope), whose `gen_ai.*` scopes would need the
  allowlist extension.
- **Hermes** can export token usage in-tree through NeMo Relay, under the
  generic scope `opentelemetry`, which the GenAI edge does not claim. It has no
  repo identity (checked 2026-12-25; see [Hermes](#hermes)).

The third-party `o11y-dev/opentelemetry-hooks` project already normalizes
Antigravity, Claude Code, Codex, Cursor, Gemini CLI, Copilot, OpenCode, and
Windsurf into `gen_ai.*` spans. Worth studying before building more
normalizers; it may be a reference implementation or a reuse/collaboration
candidate.

## Sources

- Cline OpenTelemetry: https://docs.cline.bot/enterprise-solutions/monitoring/opentelemetry
- Cline OTel events reference: https://docs.cline.bot/enterprise-solutions/monitoring/opentelemetry-events
- Cline OTel environment variables: https://docs.cline.bot/enterprise-solutions/monitoring/opentelemetry_override
- Cline source (telemetry), v4.1.30:
  https://github.com/cline/cline/tree/v4.1.30/sdk/packages/core/src/services/telemetry
  and https://github.com/cline/cline/tree/v4.1.30/apps/vscode/src/services/telemetry
- Pi extensions: `pi-otel-telemetry`, `@the-agency/pi-observability`,
  `pi-otel` (NikiforovAll), `maxmalkin/pi-OTEL`, `devkade/pi-opentelemetry`
  (pi.dev / npm); supported exporter:
  https://www.npmjs.com/package/@amaster.ai/pi-telemetry
- Pi session transcript format (cwd header): https://openusage.sh/docs/providers/pi/
- Kilo Code CLI: https://kilo.ai/docs/code-with-ai/platforms/cli
- Kilo telemetry source: https://github.com/Kilo-Org/kilocode (packages/kilo-telemetry)
- Kilo PR #9669 (removes `ai.*`/`gen_ai.*` span emission):
  https://github.com/Kilo-Org/kilocode/pull/9669
- Cursor OpenTelemetry Export: https://docs.grok.com/build/agents-window/enterprise/opentelemetry-export
- Cursor OTel Wire Reference: https://docs.grok.com/build/agents-window/enterprise/opentelemetry-export/wire
- Cursor hook tooling: https://github.com/o11y-dev/opentelemetry-hooks,
  https://github.com/last9/cursorscope, https://github.com/openlit/openlit
- Hermes Agent v1.1.1: https://github.com/NousResearch/hermes-agent/tree/v1.1.1
  (agent/monitoring/, agent/relay_runtime.py, agent/relay_cwd.py)
- NeMo Relay 1.0.0: https://github.com/NVIDIA/NeMo-Relay/tree/1.0.0
- Hermes OTel plugin 2.1.1: https://github.com/briancaffey/hermes-otel/tree/hermes-otel-v2.1.1
- Hermes rejected in-tree OTel PR (policy): https://github.com/NousResearch/hermes-agent/pull/9596
- Cross-harness OTel normalization: https://github.com/o11y-dev/opentelemetry-hooks
- OpenCode: https://github.com/anomalyco/opencode (formerly `sst/opencode`);
  plugin https://github.com/DEVtheOPS/opencode-plugin-otel (v2.1.0, checked
  2026-12-25)
- OpenHands SDK observability: https://docs.openhands.dev/sdk/guides/observability,
  https://docs.openhands.dev/sdk/guides/metrics
- Codex OTel metrics: https://github.com/openai/codex/blob/main/codex-rs/otel/README.md
- Claude Code monitoring (metrics): https://code.claude.com/docs/en/monitoring-usage
- Strands metrics: https://strandsagents.com/docs/user-guide/sdk/observability-evaluation/metrics/
