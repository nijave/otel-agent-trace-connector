# Canonical attribute vocabulary

Every span the connector emits on its canonical edge carries attributes from
this list and nothing else. The list is the single source of truth in
[`connector/codingagentconnector/internal/canonical/vocabulary.go`](../connector/codingagentconnector/internal/canonical/vocabulary.go);
this page mirrors it.

Most of the vocabulary comes from the upstream
[OpenTelemetry GenAI semantic conventions](https://github.com/open-telemetry/semantic-conventions-genai),
audited against commit `67dff024` of that repo; [Provenance](#provenance)
records the exact split. Canonical output optimizes for tracking LLM usage,
cost, and performance uniformly across harnesses. Vendor detail outside that
scope is deliberately dropped rather than carried through — see
[Raw preservation](#raw-preservation) for how to recover it.

## Policy

> Every supported harness MUST remap ALL attributes from its raw representation
> into the canonical form. Prefix pass-through is not permitted.

A normalizer may emit only attributes it writes explicitly under a canonical
key. No `gen_ai.usage.` wildcard exists: unknown usage-family keys are vendor
keys and never reach canonical output. Each emitted span must carry the three
required keys: `gen_ai.operation.name`, `coding_agent.source`, and
`coding_agent.client.name`. A cross-harness conformance test
([`connector/codingagentconnector/conformance_test.go`](../connector/codingagentconnector/conformance_test.go))
enforces the contract per harness in CI, and each edge package carries its own
conformance test against a captured native fixture.

### Conditional coverage in the matrices

The per-harness matrices in [docs/harnesses/](harnesses/) record presence,
not just mapping. When a realistic wire condition omits a source field — a
provider that reports no usage, a streamed completion without token counts,
an optional wire attribute — the matrix row must say so inline:
`mapped (absent when …)`, never bare `mapped`. Each harness's headline
coverage caveats (conditional usage, missing tool spans, missing durations)
must appear in its own matrix file even when the README or
[docs/design.md](design.md) also state them; the matrix is where a reader
checks what a harness can answer, and a caveat recorded only elsewhere goes
unread. Derive statuses from the code's presence guards and the pinned
fixtures, not from the happy path alone.

## Resource attributes

Resource attributes follow the same fail-closed rule as span attributes. The
canonical resource vocabulary is the standard OTel identity keys plus the
repository name:

- `service.name` (required on every emitted resource group; it feeds
  `coding_agent.client.name`)
- `service.version`
- `telemetry.sdk.name`
- `telemetry.sdk.language`
- `telemetry.sdk.version`
- `host.name` (an identity key; `FilterResource` keeps it only when
  `capture_identity` is on and strips it otherwise)
- `vcs.repository.name` (names the workspace repository; `FilterResource`
  keeps it regardless of `capture_identity` — only `host.name` is
  identity-gated. Other `vcs.*` resource keys and `process.working_directory`
  stay out)

Every other key — vendor resources such as `cursor.surface`, raw keys such as
`session.id` — stays out of canonical output. Edges that consume raw
resource values (for example `session.id` → `gen_ai.conversation.id`) read them
before the strip.

## Vocabulary

`TestVocabularyDocsMirror` keeps the block below identical to
`canonicalAttributeKeys` in
[`connector/codingagentconnector/internal/canonical/vocabulary.go`](../connector/codingagentconnector/internal/canonical/vocabulary.go)
and fails CI on drift. Edit the vocabulary
there, never here. Keys appear in declaration order:

<!-- vocabulary:generated -->
- `gen_ai.operation.name`
- `gen_ai.provider.name`
- `gen_ai.request.model`
- `gen_ai.request.max_tokens`
- `gen_ai.request.stream`
- `gen_ai.request.reasoning.level`
- `gen_ai.response.finish_reasons`
- `gen_ai.response.id`
- `gen_ai.response.model`
- `gen_ai.response.time_to_first_chunk`
- `gen_ai.agent.id`
- `gen_ai.agent.name`
- `gen_ai.agent.version`
- `gen_ai.conversation.id`
- `gen_ai.tool.call.id`
- `gen_ai.tool.name`
- `gen_ai.tool.type`
- `gen_ai.tool.status`
- `gen_ai.event.start_time`
- `gen_ai.event.end_time`
- `gen_ai.usage.input_tokens`
- `gen_ai.usage.output_tokens`
- `gen_ai.usage.total_tokens`
- `gen_ai.usage.cache_read.input_tokens`
- `gen_ai.usage.cache_write.input_tokens`
- `gen_ai.usage.reasoning.output_tokens`
- `server.address`
- `server.port`
- `exception.type`
- `exception.escaped`
- `coding_agent.request.service_tier`
- `coding_agent.request.attempt`
- `coding_agent.usage.cost`
- `coding_agent.source`
- `coding_agent.source.scope`
- `coding_agent.source.event`
- `coding_agent.client.name`
- `coding_agent.client.version`
- `coding_agent.user.id`
- `coding_agent.user.email`
- `coding_agent.team.id`
- `coding_agent.terminal.type`
- `coding_agent.agent.parent_id`
<!-- /vocabulary:generated -->

`gen_ai.response.time_to_first_chunk` is seconds, double — every edge converts its wire unit to seconds at normalization time.

`gen_ai.usage.input_tokens` is the whole prompt, cached tokens included, as the
GenAI semantic conventions define it: `cache_read.input_tokens` and
`cache_write.input_tokens` are parts of it, not additions to it. Uncached input
is `input_tokens` minus both, so a cost query must subtract before it prices the
three at their own rates, and must not add them to `input_tokens`. Where a wire
reports an uncached count (Claude Code's traces and logs, Pi, the Antigravity
hook, and older Strands releases with Bedrock), the edge adds the cache
counters. Other edges copy a count that already includes them. There are two
exceptions, where `input_tokens` can be smaller than the cache counters. Cursor's
export does not say which count it sends, so the edge copies it
[unverified](harnesses/cursor.md). The Strands Anthropic provider before 1.58
sends an uncached count with a `total_tokens` that also leaves the cache out, so
the edge [cannot detect it](harnesses/genai-scopes.md#strandstelemetry).

`gen_ai.usage.cache_write.input_tokens` follows the current GenAI registry
name. The pre-rename `gen_ai.usage.cache_creation.input_tokens` spelling still
appears on some wires; the GenAI edge remaps it onto the registry key, and the
other edges map their native cache-write counters onto it directly.

`gen_ai.request.reasoning.level` records the reasoning effort the request asked for (Codex's `model_reasoning_effort`; it corresponds to OpenAI's `reasoning.effort` request parameter), copied verbatim from the wire when present.

`coding_agent.request.attempt` records the 1-based attempt number of the request as the harness reports it (Claude Code's `attempt` on `llm_request` spans and `api_error` log records), absent when the wire has none. A first, unretried request is attempt 1; the key says nothing about success, so a failed attempt maps too. Harnesses that count retries 0-based (Codex) do not fit the definition and stay absent.

`coding_agent.request.service_tier` records the provider service tier a request ran in, copied verbatim from the wire when present. The connector namespace holds it rather than a provider namespace because providers beyond OpenAI have tier concepts and other harnesses pass tiers through; one key keeps cross-provider queries uniform.

`coding_agent.usage.cost` records the per-request cost in US dollars as a double, copied verbatim from the wire onto chat spans when the harness reports one (OpenCode 2.x's `opencode.usage.cost_usd`, on its `invoke_agent` span because the wire has no cost on the chat call; Pi's serialized `usage.cost.total`, OpenHands' `gen_ai.usage.cost`, Copilot's `github.copilot.cost`, which is a billing multiplier and not dollars, and Claude Code's `cost_usd` on its `api_request` log records — the Claude traces wire carries no cost, so that source requires `claude_code.chat_source: logs`) and absent otherwise. Every source is the harness's own estimate from its pricing table, not an invoice, so the key serves trend and comparison queries, not billing. It sits in the connector namespace because the GenAI registry defines no cost attribute.

`gen_ai.agent.id` names the agent that produced a span, verbatim from the wire: Claude Code's `agent_id` (a subagent's id; the main agent omits it), Codex's `agent_name` on tool results (`/root` for the main agent, a subagent's path, nickname, or conversation id otherwise), OpenHands' `…metadata.subagent_type` on a delegate's root, and Pi's `childSessionId` on the spans a subagent process emits (the subagent's own session id — the same wire field that switches the raw span name to `llm-generation [subagent] …`; it equals that span's `gen_ai.conversation.id`, since a Pi subagent runs as its own session, and main-agent spans omit it). `coding_agent.agent.parent_id` names the agent that spawned it, where the wire says so: Claude Code's `parent_agent_id`, OpenHands' `…metadata.parent_session_id`, and Pi's `parentSessionId` (the spawning session's id, joinable to the parent's `gen_ai.conversation.id`). Both are absent on the main agent's spans and whenever the wire omits them; neither is identity, so `capture_identity` does not control them. The connector synthesizes no per-subagent spans: the two keys join a subagent's existing chat and tool spans to the agent that spawned it.


`exception.message` and `exception.stacktrace` are not canonical: they are
free-form error text that can carry tool output. The same rule covers span
status messages on every edge: canonical spans keep the wire's status code, and
carry a status message only when it is a constant the connector writes itself
(`tool execution failed`, `model request errored`, and the two turn-timeout
messages). Error text stays in the raw pipeline.

That is the complete list. Everything else — vendor namespaces such as
`github.copilot.*`, `ai.*`, `claude_code.*`, `lmnr.*`, `llm.usage.*`,
`event_loop.*`, `coding_agent.cursor.*`, `coding_agent.openhands.*`, and raw
pass-through leftovers — stays out of canonical output. Nothing disappears
silently: each harness document records every dropped key and where it came
from.

## Provenance

- **GenAI registry**: 22 of the 26 `gen_ai.*` keys above come verbatim from
  the GenAI semantic-conventions registry at commit `67dff024` of
  [open-telemetry/semantic-conventions-genai](https://github.com/open-telemetry/semantic-conventions-genai).
- **General OTel semconv**: `server.address`, `server.port`, and the
  `exception.*` keys come from the main
  [open-telemetry/semantic-conventions](https://github.com/open-telemetry/semantic-conventions)
  registry, not the GenAI registry.
- **Connector extensions under `gen_ai.`** — not in the registry, and kept
  spelled as the wire spells them; renaming pass-through keys would add remap
  complexity without a query benefit:
  - `gen_ai.usage.total_tokens`: the registry defines no total-tokens key
    (consumers sum input+output), but five sources report a provider total on
    the wire — Codex `tool_token_count`, OpenHands `llm.usage.total_tokens`,
    OpenCode `ai.usage.totalTokens`, Pi `usage.total_tokens`, and Strands'
    native `gen_ai.usage.total_tokens` on the GenAI edge. A provider total is
    not always input+output, so dropping it would lose information.
  - `gen_ai.tool.status`: Strands emits it natively on execute_tool spans and
    the GenAI edge keeps it verbatim, distinct from the registry's
    `gen_ai.response.status`, which tracks response lifecycle.
  - `gen_ai.event.start_time`, `gen_ai.event.end_time`: Strands emits them
    natively on its spans (not on `execute_structured_output` or `decision`) and
    the GenAI edge keeps them verbatim.
- **Connector namespace**: `coding_agent.request.service_tier`,
  `coding_agent.request.attempt`, `coding_agent.usage.cost`, `coding_agent.source`, `coding_agent.source.scope`,
  `coding_agent.source.event`, `coding_agent.client.name`,
  `coding_agent.client.version`, `coding_agent.user.id`,
  `coding_agent.user.email`, `coding_agent.team.id`,
  `coding_agent.terminal.type`, and `coding_agent.agent.parent_id` are
  connector-defined.

## Raw preservation

Canonical output is deliberately lossy. Dropped vendor detail is recoverable
only via a raw-preservation pipeline branch: route the original OTLP to storage
before the connector normalizes it, then extract specific fields case by case
downstream. The connector adds no components for this.
[`examples/otelcol-s3.yaml`](../examples/otelcol-s3.yaml) shows the pattern:
parallel raw logs/traces pipelines exporting beside the normalizing connector.

## Per-harness mapping matrices

One document per supported harness records its raw → canonical matrix, with a
status column for mapped / not-provided / dropped-deliberate:

- [Claude Code](harnesses/claude-code.md)
- [Codex](harnesses/codex.md)
- [Cursor](harnesses/cursor.md)
- [GenAI-semconv scopes](harnesses/genai-scopes.md) (openai-v2, util-genai,
  Strands, GitHub Copilot, Antigravity)
- [OpenCode](harnesses/opencode.md)
- [OpenHands](harnesses/openhands.md)
- [Pi](harnesses/pi.md)

[docs/harnesses.md](harnesses.md) remains the upstream research record for what
each harness exports before normalization.
