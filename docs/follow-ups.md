# Open follow-ups from the harness documentation audit

Status as of 2026-12-25. The audit (PRs #149 to #161) reviewed source and
official docs; it made no live wire capture unless a line says so. Verify an
item before you act on it, and delete it here when it is done.

## Fixes in progress

| Problem | Where | State |
| --- | --- | --- |
| Pi tool arguments reach `coding_agent.source.event` when `includePayloads` is on | PR #162 | Open. Live e2e passed through OpenRouter, not `opencode-go`, with payloads off |
| `github.copilot.cost` is a billing multiplier but is mapped to `coding_agent.usage.cost` | branch `fix/copilot-cost-not-money` | No PR: live e2es not run. Spans already exported may hold multipliers as cost |
| `opentelemetry.instrumentation.genai.openai` (1.2b0+) is not claimed | branch `fix/genai-openai-scope` | No PR: live e2es not run |
| OpenCode 2.x (scope `effect`) produces no canonical spans | branch `fix/opencode-2x` | No PR: live e2e not run. In the branch, 2.x chat spans carry no usage (it is on the `invoke_agent` span), and no live stack runs 2.x |
| `gen_ai.usage.input_tokens` includes cache tokens for some sources and excludes them for others | branch `fix/input-tokens-include-cache` | No PR: live e2es not run. Makes all edges cache-inclusive, as the GenAI semconv does |

## Code follow-ups

- **Pi**
  - A failed tool's result text can reach canonical output through the span
    status message, even with `includePayloads` off (source review). Other edges
    also pass status messages through.
  - Auxiliary spans (compaction, branch summary, tool-internal usage) are
    dropped with their usage and cost.
  - A cost of `0` with `costSource: unknown` is mapped as a real `0`.
  - Dropping the `subagent …` span can leave children with a missing parent.
- **Claude Code**
  - `claudelogs` does not map `parent_agent_id`.
  - Logs put `request_id` in `gen_ai.response.id`; traces carry the message ID.
  - Logs can emit several chat spans per request and spans for background
    checks. Check for span ID collisions.
- **Cursor**
  - `cloud_agent.project_invite` and `cloud_agent.environment_build` events lose
    their kind suffix.
  - Chat spans ignore `cursor.api.request.duration_ms` (`grok_bot`).
  - `execute_tool` spans could be built from `conversation.tool_io` metadata.
- **Antigravity:** the hook could use `modelName` when a step has no `model`.
- **OpenCode edge:** it claims Kilo's scope (`opencode`) and emits nothing for
  it. The comment in `internal/opencode/normalizer.go` and a `com.opencode`
  test case rest on an old claim about Kilo's scope.
- **Copilot:** `TestGenAINormalizerClaimsCopilotChatFlavor` uses a scope and
  `service.name` pair that the extension does not produce by default.

## Decisions for a maintainer

- Input tokens: the Cursor change in `fix/input-tokens-include-cache` is
  inferred. If Cursor's export already includes cache tokens, it double counts.
  Strands' Anthropic provider before 1.58 still sends an uncached count. Cost
  queries that add cache counters to `input_tokens` will double count, and
  stored data keeps the old mixed meaning.
- Claim the VS Code Copilot Chat Local harness scope (`copilot-chat`)?
- Support the Strands TypeScript and Rust SDKs, whose scope is the service name?
- Support Hermes through NeMo Relay (generic scope `opentelemetry`)?
- Map the OpenAI `service_tier` keys? (`fix/genai-openai-scope` maps the
  response tier.)
- Audit Grok Build's `grok_code.*` stream?
- Rename the remaining "Cursor" references now that the product is Grok Build?
- Keep a live stack for `opentelemetry-instrumentation-openai-v2` if
  `e2e/openai-adhoc` moves to the new package?
- Add an Antigravity live e2e with `GEMINI_API_KEY` and headless mode?

## Stale e2e pins

Each bump needs a live run and may need new fixtures.

| Stack | Pinned | Latest at audit |
| --- | --- | --- |
| Claude Code | 2.1.304 | 2.1.358 |
| Codex | 0.163.0 | 0.180.0 |
| Pi (`pi-telemetry` / pi) | 0.1.28 / 1.3.0 | 0.1.49 / 1.12.0 |
| Copilot CLI | 1.0.100 | 1.0.129 (use 1.0.119 or later) |
| Strands | 1.61.1 | 1.71.0 |
| OpenHands SDK | 1.56.0 | 1.73.1 |
| OpenCode | 1.19.3 | 1.19.6 and 2.6.7 |

A fresh unpinned install of `openai-v2` 2.4b0 fails at import, because it pulls
util-genai 1.4b0.

## Not verified

- **Claude Code:** the monitoring docs and changelog disagree on
  `gen_ai.usage.*` and `gen_ai.response.id`; whether traces carry cost; whether
  retries share a `request_id`.
- **Antigravity:** transcript fields and hook behavior on 1.6.4.
- **Copilot:** when `gen_ai.usage.text.*` and `image.*` appear; whether `plan`
  and `vscode.agent_host.session` spans leave missing parents; `http://` export
  (reference and changelog disagree).
- **Cursor:** which OTLP field carries the event name.
- **Cline:** the `CLINE_OTEL_*` token gap; per-metric attributes in
  [metrics.md](metrics.md).
- **Kilo:** the telemetry permission gate.
- **Hermes:** NeMo Relay 1.0.1; the OpenRouter ranking claim.
- **Codex:** every metric tag set; `OTEL_RESOURCE_ATTRIBUTES` on the wire.
- **OpenAI:** runtime output of 1.2b0 and 1.3b0.
- **OpenHands:** token, cost and decision-span behavior on 1.73.1.
