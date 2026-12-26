# Open follow-ups from the harness documentation audit

Status as of 2026-12-25. The audit (PRs #149 to #161) reviewed source and
official docs; it made no live wire capture unless a line says so. Verify an
item before you act on it, and delete it here when it is done. PRs #162 and
#164 to #166 fixed the Pi content leaks, Claude Code `api_error` span ID
collisions, and Pi compaction usage and unknown cost.

## Fixes in progress

Each branch is pushed without a PR, waiting for its live e2es, and needs
`main` merged into it.

| Problem | Branch |
| --- | --- |
| `gen_ai.usage.input_tokens` includes cache tokens for some sources and excludes them for others | `fix/input-tokens-include-cache` |
| `github.copilot.cost` is a billing multiplier but is mapped to `coding_agent.usage.cost`. Spans already exported may hold multipliers as cost | `fix/copilot-cost-not-money` |
| `opentelemetry.instrumentation.genai.openai` (1.2b0+) is not claimed | `fix/genai-openai-scope` |
| OpenCode 2.x (scope `effect`) produces no canonical spans. In the branch, 2.x chat spans carry no usage (it is on the `invoke_agent` span), and no live stack runs 2.x | `fix/opencode-2x` |

## Code follow-ups

- **Pi**
  - `Tool LLM Usage` spans are dropped. Mapping them could double count
    subagent usage (source review), and dropping them loses nested calls that
    nothing else traces.
  - Dropping the `subagent …` span can leave children with a missing parent.
- **Claude Code**
  - `claudelogs` does not map `parent_agent_id`.
  - Logs put `request_id` in `gen_ai.response.id`; traces carry the message ID.
  - A failure logged as both `api_request` and `api_error` gives two chat
    spans.
  - Some `api_error` records have no `request_id` and are dropped.
  - Background requests (`model_validation`, `quota_check`,
    `verify_api_key`) were not probed for chat spans.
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

- **All edges:** link attributes, scope attributes and span event names pass
  through unfiltered on some edges. No emitter is known to put content there.

## Decisions for a maintainer

- Cursor does not say whether its exported `input_tokens` includes cache
  tokens. `fix/input-tokens-include-cache` leaves that edge unchanged. The
  same branch cannot correct Strands' Anthropic provider before 1.58. Cost
  queries that add cache counters to `input_tokens` will double count once it
  merges, and stored data keeps the old mixed meaning.
- Should failed and cancelled Claude Code `api_request` spans have status
  Error? `request_status` is dropped, so they are Unset.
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

- **Paid e2es on 2026-12-25** ran through OpenRouter, so the `opencode-go`
  provider paths were not exercised. No live run had a failed tool or model
  call, so error-text stripping rests on a replayed capture and unit tests.
- **Claude Code:** the monitoring docs and changelog disagree on
  `gen_ai.usage.*` and `gen_ai.response.id`; whether traces carry cost; whether
  retries share a `request_id`.
- **Security:** Dependabot alert 25 (moderate) was not examined.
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
