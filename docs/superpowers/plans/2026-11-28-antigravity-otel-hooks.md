# Antigravity CLI (`agy`) OpenTelemetry Support Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Export Antigravity CLI (`agy`) turn, LLM chat, and tool spans with token usage to `agents-otel.k8s.somemissing.info:4318` via a zero-dependency `Stop` hook, claim its `antigravity.otel` scope in `otel-agent-trace-connector`, and roll the release out to `vmubtkube-a`.

**Architecture:** A pure Python 3 stdlib `Stop` hook (`examples/antigravity-hook/agy_otel_hook.py`) reads unread entries from `transcriptPath` (`transcript.jsonl`) using a locked per-conversation cursor and POSTs bare-named GenAI-semconv spans (`invoke_agent`, `chat`, `execute_tool`) as OTLP/HTTP JSON under scope `antigravity.otel`. One scope entry added to `internal/genai/normalizer.go` claims and renames those spans into the canonical vocabulary without adding packages, config keys, or vocabulary entries; both the Python suite and Go conformance fixtures run in `scripts/check.sh` and CI.

**Tech Stack:** Go ≥ 1.27.0 (OpenTelemetry Collector pdata, testify), Python 3.12 stdlib (`unittest`, `urllib.request`, `fcntl`), Kubernetes (`vmubtkube-a` manifests), ClickHouse verification.

**Spec:** `docs/superpowers/specs/2026-11-28-antigravity-otel-hooks-design.md`

## Global Constraints

- **Go toolchain prerequisite:** Both `go.mod` files require `go >= 1.27.0`. This host currently ships distro `go1.26.10` with `GOTOOLCHAIN=local`; user approved enabling `GOTOOLCHAIN=auto` (`go env -w GOTOOLCHAIN=auto`) before running Go commands and `./scripts/check.sh`.
- **Shared-surface live-E2E policy (`AGENTS.md`):** Task 1 modifies `connector/codingagentconnector/internal/genai/normalizer.go` (a shared normalizer). User confirmed running **all live E2E stacks** locally before opening the PR (`e2e.sh`, `e2e-claude.sh`, `e2e-opencode.sh`, `e2e-pi.sh`, `e2e-openai.sh`, `e2e-strands.sh`, `e2e-copilot.sh`, `e2e-openhands.sh`, and zero-cost `e2e-routing.sh`).
- Route inside `connector/codingagentconnector/internal/genai`; no new Go package, no new connector config surface, no edits to `vocabulary.go` (spec decision).
- `agy_otel_hook.py` MUST use Python 3 standard library only — zero pip dependencies, no virtualenv (spec decision).
- Raw wire spans emitted by `agy_otel_hook.py` MUST use bare operation names (`"invoke_agent"`, `"chat"`, `"execute_tool"`) so raw traces never match HyperDX `SpanName LIKE 'chat %'` / `SpanName LIKE 'execute_tool %'` filters (prevents 2× double-counting).
- Parse transcript JSONL metadata only; never extract or export `content`, `thinking`, `lastUserInput`, `tool_calls[].args`, or raw `error` strings on either raw or canonical traces.
- `agy_otel_hook.py` MUST always print `{"decision": "allow"}` to stdout and exit `0` so telemetry failures never block `agy`.
- Matrix rows in `docs/harnesses/genai-scopes.md` must record conditional availability inline using the appropriate status (`mapped (absent when …)` / `kept (absent when …)`) and list headline caveats (hook-based, at-least-once retry duplication, split traces on forced continuations, 1s timestamp resolution, missing cost/TTFT/cache-write/reasoning/tool-call-id).
- All Go commands for the connector run with `connector/codingagentconnector/` as working directory; `./scripts/check.sh` runs from repo root before pushing.
- The repo requires pull requests; direct pushes to `main` are rejected. Commit atomic units on a branch and stage explicit paths only.

## Review Focus

- **Unreachable collector or non-2xx HTTP response:** `agy_otel_hook.py` must still emit `{"decision": "allow"}` and exit `0`, and MUST NOT advance the cursor so the failed turn retries on the next `Stop` (pinned by `test_http_failure_does_not_advance_cursor_and_exits_zero` in Task 2).
- **Multi-turn & continuation `Stop` invocations:** Repeated `Stop` calls on the same `conversationId` must export each `step_index` at most once, and a turn with zero `PLANNER_RESPONSE` steps (e.g. canceled before model reply) must emit no empty trace while advancing the cursor past the canceled step (pinned by `test_incremental_cursor_and_empty_turn_skipped` in Task 2).
- **Interleaved `SYSTEM_MESSAGE` steps and mismatched `tool_calls` vs. `GENERIC` counts:** Pairing must ignore `SYSTEM_MESSAGE` entries and cap at `min(len(tool_calls), len(generic_steps))` when a turn stops mid-batch without raising `IndexError` (pinned by `test_interleaved_system_messages_and_truncated_tool_results` in Task 2).
- **Raw vs. canonical double-counting in ClickHouse dashboards:** Raw spans carry bare `"invoke_agent"`/`"chat"`/`"execute_tool"` names; only the connector's GenAI edge renames them to `"invoke_agent antigravity"`, `"chat <model>"`, `"execute_tool <tool>"` (pinned by `TestGenAINormalizerClaimsAntigravityScope` in Task 1 and `test_raw_spans_use_bare_operation_names_and_no_content` in Task 2).
- **Malformed/truncated JSONL lines, string/float numeric coercion, timing clamp, and missing files:** Corrupt JSONL lines are skipped, numeric string/float `step_index` and token counters coerce cleanly (booleans/garbage rejected), timestamps use exact integer math and clamp `end >= start`, and missing files or non-git directories degrade gracefully (pinned by `test_malformed_transcript_coercion_and_missing_files_degrade_gracefully`, `test_timing_boundaries_and_clamp`, and `test_endpoint_and_timeout_resolution` in Task 2).

---

### Task 1: Claim the `antigravity.otel` scope in the GenAI normalizer

**Files:**
- Modify: `connector/codingagentconnector/internal/genai/normalizer.go:41-47`
- Test: `connector/codingagentconnector/internal/genai/normalizer_test.go`

**Interfaces:**
- Consumes: existing `New(next consumer.Traces, captureIdentity bool) connector.Traces`; test helpers `newGroup(traces ptrace.Traces, scopeName, spanName string) ptrace.Span`, `traceSink`, `fixtureAttrString`, `attrInt`, `attrString`.
- Produces: the GenAI edge claims resource groups whose instrumentation scope starts with `antigravity.otel`. No exported API changes.

- [ ] **Step 0: Create feature branch and verify Go ≥ 1.27 toolchain**

Run from repo root:
```bash
git checkout -b feat/antigravity-otel-support
go version
```
If `go version` reports `< 1.27.0` and `go env GOTOOLCHAIN` is `local`, enable Go 1.27 before proceeding (either install Go 1.27+ or run `go env -w GOTOOLCHAIN=auto` and re-verify with `(cd connector/codingagentconnector && go version)`).

- [ ] **Step 1: Write the failing tests**

Add `"antigravity.otel"` to the slice in `TestGenAINormalizerClaimsKnownScopes` in `connector/codingagentconnector/internal/genai/normalizer_test.go:53-68`:

```go
func TestGenAINormalizerClaimsKnownScopes(t *testing.T) {
	for _, scope := range []string{
		"opentelemetry.instrumentation.openai_v2",
		"opentelemetry.util.genai.handler",
		"strands.telemetry.tracer",
		"github.copilot",
		"antigravity.otel",
	} {
```

Append `TestGenAINormalizerClaimsAntigravityScope` to `connector/codingagentconnector/internal/genai/normalizer_test.go`:

```go
func TestGenAINormalizerClaimsAntigravityScope(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "antigravity")
	rs.Resource().Attributes().PutStr("service.version", "1.5.19")
	rs.Resource().Attributes().PutStr("host.name", "workstation")
	rs.Resource().Attributes().PutStr("vcs.repository.name", "otel-agent-trace-connector")
	ss := rs.ScopeSpans().AppendEmpty()
	ss.Scope().SetName("antigravity.otel")
	ss.Scope().SetVersion("0.1.0")

	root := ss.Spans().AppendEmpty()
	root.SetName("invoke_agent")
	root.SetKind(ptrace.SpanKindInternal)
	root.Attributes().PutStr("gen_ai.operation.name", "invoke_agent")
	root.Attributes().PutStr("gen_ai.agent.name", "antigravity")
	root.Attributes().PutStr("gen_ai.provider.name", "google")
	root.Attributes().PutStr("gen_ai.conversation.id", "conv-agy-1")
	root.Attributes().PutStr("gen_ai.input.messages", "secret prompt")

	chat := ss.Spans().AppendEmpty()
	chat.SetName("chat")
	chat.SetKind(ptrace.SpanKindClient)
	chat.Attributes().PutStr("gen_ai.operation.name", "chat")
	chat.Attributes().PutStr("gen_ai.provider.name", "google")
	chat.Attributes().PutStr("gen_ai.conversation.id", "conv-agy-1")
	chat.Attributes().PutStr("gen_ai.request.model", "gemini-4-neon-high")
	chat.Attributes().PutStr("gen_ai.response.model", "gemini-4-neon-high")
	chat.Attributes().PutInt("gen_ai.usage.input_tokens", 12026)
	chat.Attributes().PutInt("gen_ai.usage.output_tokens", 693)
	chat.Attributes().PutInt("gen_ai.usage.cache_read.input_tokens", 13559)

	tool := ss.Spans().AppendEmpty()
	tool.SetName("execute_tool")
	tool.SetKind(ptrace.SpanKindInternal)
	tool.Status().SetCode(ptrace.StatusCodeError)
	tool.Attributes().PutStr("gen_ai.operation.name", "execute_tool")
	tool.Attributes().PutStr("gen_ai.provider.name", "google")
	tool.Attributes().PutStr("gen_ai.conversation.id", "conv-agy-1")
	tool.Attributes().PutStr("gen_ai.tool.name", "read_file")
	tool.Attributes().PutStr("gen_ai.tool.type", "function")
	tool.Attributes().PutStr("gen_ai.tool.call.arguments", "{\"Path\":\"/secret\"}")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1)

	outRS := sink.all()[0].ResourceSpans().At(0)
	// Raw VCS resource attrs stay on raw traces only; canonical strips them.
	_, hasRepo := outRS.Resource().Attributes().Get("vcs.repository.name")
	require.False(t, hasRepo, "non-canonical VCS resource attribute must be stripped")
	require.Equal(t, "workstation", fixtureAttrString(t, outRS.Resource().Attributes(), "host.name"))

	spans := outRS.ScopeSpans().At(0).Spans()
	require.Equal(t, 3, spans.Len())
	require.Equal(t, "invoke_agent antigravity", spans.At(0).Name())
	require.Equal(t, "chat gemini-4-neon-high", spans.At(1).Name())
	require.Equal(t, "execute_tool read_file", spans.At(2).Name())

	rootAttrs := spans.At(0).Attributes()
	require.Equal(t, "native", fixtureAttrString(t, rootAttrs, "coding_agent.source"))
	require.Equal(t, "antigravity.otel", fixtureAttrString(t, rootAttrs, "coding_agent.source.scope"))
	require.Equal(t, "antigravity", fixtureAttrString(t, rootAttrs, "coding_agent.client.name"))
	require.Equal(t, "1.5.19", fixtureAttrString(t, rootAttrs, "coding_agent.client.version"))
	_, hasSecret := rootAttrs.Get("gen_ai.input.messages")
	require.False(t, hasSecret, "content attribute must be stripped")

	chatOut := spans.At(1)
	require.Equal(t, int64(12026), attrInt(t, chatOut, "gen_ai.usage.input_tokens"))
	require.Equal(t, int64(693), attrInt(t, chatOut, "gen_ai.usage.output_tokens"))
	require.Equal(t, int64(13559), attrInt(t, chatOut, "gen_ai.usage.cache_read.input_tokens"))

	toolOut := spans.At(2)
	require.Equal(t, ptrace.StatusCodeError, toolOut.Status().Code())
	_, hasArgs := toolOut.Attributes().Get("gen_ai.tool.call.arguments")
	require.False(t, hasArgs, "tool arguments must be stripped")

	// Input is never mutated (raw pipeline receives bare span names + VCS attrs).
	require.Equal(t, "chat", input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(1).Name())
	_, stillHasRepo := input.ResourceSpans().At(0).Resource().Attributes().Get("vcs.repository.name")
	require.True(t, stillHasRepo)
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run from `connector/codingagentconnector/`:
```bash
go test ./internal/genai/ -run 'TestGenAINormalizerClaims(KnownScopes|AntigravityScope)' -v
```
Expected: FAIL — `TestGenAINormalizerClaimsKnownScopes` fails on `"antigravity.otel"` and `TestGenAINormalizerClaimsAntigravityScope` gets an empty sink.

- [ ] **Step 3: Add `antigravity.otel` to `scopePrefixes`**

Edit `connector/codingagentconnector/internal/genai/normalizer.go:41-47`:

```go
var scopePrefixes = []string{
	"opentelemetry.instrumentation.openai_v2",
	"opentelemetry.util.genai",
	"strands.telemetry",
	// GitHub Copilot CLI / VS Code Chat; prefix form tolerates sub-scopes.
	"github.copilot",
	// Antigravity CLI (agy) Stop-hook OTLP exporter.
	"antigravity.otel",
}
```

- [ ] **Step 4: Run the package tests**

Run from `connector/codingagentconnector/`:
```bash
go test -race ./internal/genai/ -v
```
Expected: PASS across the entire `internal/genai` package.

- [ ] **Step 5: Commit**

```bash
git add connector/codingagentconnector/internal/genai/normalizer.go connector/codingagentconnector/internal/genai/normalizer_test.go
git commit -m "feat(genai): claim antigravity.otel scope"
```

---

### Task 2: Build and test the zero-dependency `agy` `Stop`-hook OTLP/HTTP JSON exporter and wire it into `check.sh` + CI

**Files:**
- Create: `examples/antigravity-hook/agy_otel_hook.py`
- Create: `examples/antigravity-hook/test_agy_otel_hook.py`
- Create: `examples/antigravity-hook/README.md`
- Modify: `scripts/check.sh:44-49`
- Modify: `.github/workflows/ci.yml:63-69`

**Interfaces:**
- Consumes: `agy` `Stop` hook JSON on stdin (`conversationId`, `transcriptPath`, `cwd`, `workspacePaths`, `terminationReason`, `error`), `transcript.jsonl` entries (`step_index`, `type`, `status`, `created_at`, `model`, `input_tokens`, `cache_read_tokens`, `output_tokens`, `tool_calls`), and env vars `AGY_OTEL_ENDPOINT` / `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` / `OTEL_EXPORTER_OTLP_ENDPOINT`, `AGY_OTEL_STATE_DIR`, `AGY_OTEL_TIMEOUT_SECS`, `AGY_OTEL_CLIENT_VERSION`.
- Produces:
  - Python module `agy_otel_hook` exporting `build_otlp_payload(hook_input: dict, entries: list[dict], *, now_ns: int, service_version: str = "", host_name: str = "", vcs_attrs: dict[str, str] | None = None) -> dict | None` and `process_stop_event(hook_input: dict, *, endpoint: str, state_dir: Path, timeout_secs: float = 5.0, now_ns: int | None = None) -> bool`.
  - Executable CLI script writing `{"decision": "allow"}` to stdout and exiting `0`.
  - OTLP/HTTP JSON (`resourceSpans` with scope `antigravity.otel`, version `0.1.0`, bare span names `"invoke_agent"`, `"chat"`, `"execute_tool"`).
  - CI + `scripts/check.sh` running `python3 -m unittest discover -s examples/antigravity-hook -v`.

- [ ] **Step 1: Write the failing unit test suite**

Create `examples/antigravity-hook/test_agy_otel_hook.py`:

```python
import json
import os
import subprocess
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import agy_otel_hook  # noqa: E402


def _write_jsonl(path: Path, rows: list[object]) -> None:
    lines = [r if isinstance(r, str) else json.dumps(r) for r in rows]
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


def _attr_map(attrs: list[dict]) -> dict[str, object]:
    out: dict[str, object] = {}
    for item in attrs:
        val = item["value"]
        if "stringValue" in val:
            out[item["key"]] = val["stringValue"]
        elif "intValue" in val:
            out[item["key"]] = int(val["intValue"])
        elif "boolValue" in val:
            out[item["key"]] = val["boolValue"]
        elif "arrayValue" in val:
            out[item["key"]] = [
                v.get("stringValue") for v in val["arrayValue"].get("values", [])
            ]
    return out


class _CaptureServer:
    def __init__(self, status_code: int = 200) -> None:
        self.status_code = status_code
        self.received: list[dict] = []
        self.content_types: list[str] = []
        parent = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers.get("Content-Length", "0"))
                body = self.rfile.read(length)
                parent.content_types.append(self.headers.get("Content-Type", ""))
                parent.received.append(json.loads(body.decode("utf-8")))
                self.send_response(parent.status_code)
                self.end_headers()
                self.wfile.write(b"{}")

            def log_message(self, format, *args):
                return

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_port
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *args):
        self.server.shutdown()
        self.server.server_close()


class TestAgyOtelHook(unittest.TestCase):
    def test_raw_spans_use_bare_operation_names_and_no_content(self) -> None:
        entries = [
            {
                "step_index": 0,
                "source": "USER_EXPLICIT",
                "type": "USER_INPUT",
                "status": "DONE",
                "created_at": "2026-11-28T20:24:31Z",
                "content": "TOP SECRET USER PROMPT",
            },
            {
                "step_index": 1,
                "source": "MODEL",
                "type": "PLANNER_RESPONSE",
                "status": "DONE",
                "created_at": "2026-11-28T20:24:31Z",
                "model": "gemini-4-neon-high",
                "input_tokens": 13558,
                "cache_read_tokens": 0,
                "output_tokens": 657,
                "thinking": "SECRET THOUGHTS",
                "tool_calls": [
                    {"name": "read_file", "args": {"Path": "/etc/secret"}},
                    {"name": "run_command", "args": {"CommandLine": "echo secret"}},
                ],
            },
            {
                "step_index": 2,
                "source": "MODEL",
                "type": "GENERIC",
                "status": "DONE",
                "created_at": "2026-11-28T20:24:37Z",
                "content": "SECRET FILE CONTENTS",
            },
            {
                "step_index": 3,
                "source": "MODEL",
                "type": "GENERIC",
                "status": "ERROR",
                "created_at": "2026-11-28T20:24:38Z",
                "error": "permission denied for /etc/secret",
            },
            {
                "step_index": 4,
                "source": "MODEL",
                "type": "PLANNER_RESPONSE",
                "status": "DONE",
                "created_at": "2026-11-28T20:24:39Z",
                "model": "gemini-4-neon-high",
                "input_tokens": 12026,
                "cache_read_tokens": 13559,
                "output_tokens": 693,
                "content": "SECRET FINAL REPLY",
            },
        ]
        hook_input = {
            "conversationId": "conv-123",
            "cwd": "/tmp/demo",
            "lastUserInput": "TOP SECRET USER PROMPT",
            "terminationReason": "NO_TOOL_CALL",
        }
        now_ns = 1795897485_000_000_000  # 2026-11-28T20:24:45Z
        payload = agy_otel_hook.build_otlp_payload(
            hook_input,
            entries,
            now_ns=now_ns,
            service_version="1.5.19",
            host_name="devbox",
            vcs_attrs={
                "process.working_directory": "/tmp/demo",
                "vcs.repository.name": "demo",
            },
        )
        self.assertIsNotNone(payload)
        raw_text = json.dumps(payload)
        for forbidden in (
            "TOP SECRET",
            "SECRET THOUGHTS",
            "SECRET FILE",
            "SECRET FINAL",
            "/etc/secret",
            "echo secret",
            "permission denied",
        ):
            self.assertNotIn(forbidden, raw_text)

        rs = payload["resourceSpans"][0]
        res_attrs = _attr_map(rs["resource"]["attributes"])
        self.assertEqual(res_attrs["service.name"], "antigravity")
        self.assertEqual(res_attrs["service.version"], "1.5.19")
        self.assertEqual(res_attrs["host.name"], "devbox")
        self.assertEqual(res_attrs["vcs.repository.name"], "demo")

        ss = rs["scopeSpans"][0]
        self.assertEqual(ss["scope"]["name"], "antigravity.otel")
        spans = ss["spans"]
        # 1 root + 2 chat + 2 execute_tool
        self.assertEqual(len(spans), 5)
        self.assertEqual(
            [s["name"] for s in spans],
            ["invoke_agent", "chat", "execute_tool", "execute_tool", "chat"],
        )

        root = spans[0]
        self.assertEqual(root["kind"], 1)
        self.assertNotIn("parentSpanId", root)
        root_attrs = _attr_map(root["attributes"])
        self.assertEqual(root_attrs["gen_ai.operation.name"], "invoke_agent")
        self.assertEqual(root_attrs["gen_ai.agent.name"], "antigravity")
        self.assertEqual(root_attrs["gen_ai.provider.name"], "google")
        self.assertEqual(root_attrs["gen_ai.conversation.id"], "conv-123")

        chat1 = spans[1]
        self.assertEqual(chat1["parentSpanId"], root["spanId"])
        self.assertEqual(chat1["traceId"], root["traceId"])
        self.assertEqual(chat1["kind"], 3)
        c1_attrs = _attr_map(chat1["attributes"])
        self.assertEqual(c1_attrs["gen_ai.request.model"], "gemini-4-neon-high")
        self.assertEqual(c1_attrs["gen_ai.usage.input_tokens"], 13558)
        self.assertEqual(c1_attrs["gen_ai.usage.output_tokens"], 657)
        self.assertEqual(c1_attrs["gen_ai.usage.cache_read.input_tokens"], 0)
        self.assertEqual(c1_attrs["gen_ai.response.finish_reasons"], ["tool_calls"])

        tool1, tool2 = spans[2], spans[3]
        self.assertEqual(_attr_map(tool1["attributes"])["gen_ai.tool.name"], "read_file")
        self.assertEqual(tool1["status"], {})
        self.assertEqual(_attr_map(tool2["attributes"])["gen_ai.tool.name"], "run_command")
        self.assertEqual(tool2["status"], {"code": 2})

        chat2 = spans[4]
        c2_attrs = _attr_map(chat2["attributes"])
        self.assertEqual(c2_attrs["gen_ai.usage.input_tokens"], 12026)
        self.assertEqual(c2_attrs["gen_ai.usage.cache_read.input_tokens"], 13559)
        self.assertEqual(c2_attrs["gen_ai.usage.output_tokens"], 693)
        self.assertEqual(c2_attrs["gen_ai.response.finish_reasons"], ["stop"])

    def test_timing_boundaries_and_clamp(self) -> None:
        t0 = 1795897471_000_000_000  # 2026-11-28T20:24:31Z
        t1 = 1795897477_000_000_000  # 2026-11-28T20:24:37Z
        t2 = 1795897479_000_000_000  # 2026-11-28T20:24:39Z
        t_now = 1795897485_000_000_000  # 2026-11-28T20:24:45Z
        entries = [
            {"step_index": 0, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:24:31Z"},
            {
                "step_index": 1,
                "type": "PLANNER_RESPONSE",
                "status": "DONE",
                "created_at": "2026-11-28T20:24:31Z",
                "model": "gemini-4-neon-high",
                "input_tokens": 100,
                "output_tokens": 10,
                "tool_calls": [{"name": "read_file"}],
            },
            {"step_index": 2, "type": "GENERIC", "status": "DONE", "created_at": "2026-11-28T20:24:37Z"},
            {
                "step_index": 3,
                "type": "PLANNER_RESPONSE",
                "status": "DONE",
                "created_at": "2026-11-28T20:24:39Z",
                "model": "gemini-4-neon-high",
                "input_tokens": 50,
                "output_tokens": 5,
            },
        ]
        payload = agy_otel_hook.build_otlp_payload(
            {"conversationId": "conv-time", "terminationReason": "NO_TOOL_CALL"},
            entries,
            now_ns=t_now,
        )
        self.assertIsNotNone(payload)
        root, chat1, tool1, chat2 = payload["resourceSpans"][0]["scopeSpans"][0]["spans"]
        self.assertEqual((int(root["startTimeUnixNano"]), int(root["endTimeUnixNano"])), (t0, t_now))
        self.assertEqual((int(chat1["startTimeUnixNano"]), int(chat1["endTimeUnixNano"])), (t0, t1))
        self.assertEqual((int(tool1["startTimeUnixNano"]), int(tool1["endTimeUnixNano"])), (t1, t2))
        self.assertEqual((int(chat2["startTimeUnixNano"]), int(chat2["endTimeUnixNano"])), (t2, t_now))

        # Clock skew: now_ns earlier than step start must clamp root, chat, and tool end >= start.
        skew_payload = agy_otel_hook.build_otlp_payload(
            {"conversationId": "conv-skew", "terminationReason": "USER_CANCELED"},
            [entries[0], entries[1], entries[2]],
            now_ns=t0 - 5_000_000_000,
        )
        self.assertIsNotNone(skew_payload)
        skew_root, skew_chat, skew_tool = skew_payload["resourceSpans"][0]["scopeSpans"][0]["spans"]
        self.assertGreaterEqual(int(skew_root["endTimeUnixNano"]), int(skew_root["startTimeUnixNano"]))
        self.assertGreaterEqual(int(skew_chat["endTimeUnixNano"]), int(skew_chat["startTimeUnixNano"]))
        self.assertGreaterEqual(int(skew_tool["endTimeUnixNano"]), int(skew_tool["startTimeUnixNano"]))
        # USER_CANCELED is an intentional abort, not an error status.
        self.assertEqual(skew_root["status"], {})

        # Intervening SYSTEM_MESSAGE between planner steps supplies chat1's end time.
        t_sys = 1795897475_000_000_000  # 2026-11-28T20:24:35Z
        sys_entries = [
            {"step_index": 0, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:24:31Z"},
            {"step_index": 1, "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-11-28T20:24:31Z", "model": "gemini-4-neon-high", "input_tokens": 10, "output_tokens": 2},
            {"step_index": 2, "type": "SYSTEM_MESSAGE", "source": "SYSTEM", "status": "DONE", "created_at": "2026-11-28T20:24:35Z"},
            {"step_index": 3, "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-11-28T20:24:39Z", "model": "gemini-4-neon-high", "input_tokens": 12, "output_tokens": 3},
        ]
        sys_payload = agy_otel_hook.build_otlp_payload(
            {"conversationId": "conv-sys", "terminationReason": "NO_TOOL_CALL"},
            sys_entries,
            now_ns=t_now,
        )
        self.assertIsNotNone(sys_payload)
        _, sys_chat1, _ = sys_payload["resourceSpans"][0]["scopeSpans"][0]["spans"]
        self.assertEqual(int(sys_chat1["endTimeUnixNano"]), t_sys)

    def test_interleaved_system_messages_and_truncated_tool_results(self) -> None:
        entries = [
            {
                "step_index": 0,
                "type": "USER_INPUT",
                "status": "DONE",
                "created_at": "2026-11-28T20:27:00Z",
            },
            {
                "step_index": 1,
                "type": "PLANNER_RESPONSE",
                "status": "DONE",
                "created_at": "2026-11-28T20:27:01Z",
                "model": "gemini-4-neon-high",
                "input_tokens": 100,
                "output_tokens": 20,
                "tool_calls": [
                    {"name": "run_command"},
                    {"name": "read_file"},
                    {"name": "edit_file"},
                ],
            },
            {
                "step_index": 2,
                "type": "GENERIC",
                "status": "DONE",
                "created_at": "2026-11-28T20:27:02Z",
            },
            {
                "step_index": 3,
                "type": "SYSTEM_MESSAGE",
                "source": "SYSTEM",
                "status": "DONE",
                "created_at": "2026-11-28T20:27:03Z",
            },
            # Only 2 GENERIC results for 3 tool_calls (interrupted turn).
            {
                "step_index": 4,
                "type": "GENERIC",
                "status": "ERROR",
                "created_at": "2026-11-28T20:27:04Z",
            },
        ]
        payload = agy_otel_hook.build_otlp_payload(
            {"conversationId": "conv-trunc", "terminationReason": "ERROR"},
            entries,
            now_ns=1795897626_000_000_000,  # 2026-11-28T20:27:06Z
        )
        self.assertIsNotNone(payload)
        spans = payload["resourceSpans"][0]["scopeSpans"][0]["spans"]
        self.assertEqual([s["name"] for s in spans], ["invoke_agent", "chat", "execute_tool", "execute_tool"])
        self.assertEqual(spans[0]["status"], {"code": 2})
        self.assertEqual(_attr_map(spans[2]["attributes"])["gen_ai.tool.name"], "run_command")
        self.assertEqual(_attr_map(spans[3]["attributes"])["gen_ai.tool.name"], "read_file")
        self.assertEqual(spans[3]["status"], {"code": 2})

    def test_incremental_cursor_and_empty_turn_skipped(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            transcript = tmp_path / "transcript.jsonl"
            state_dir = tmp_path / "state"

            turn1 = [
                {"step_index": 0, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:24:31Z"},
                {"step_index": 1, "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-11-28T20:24:32Z", "model": "gemini-4-neon-high", "input_tokens": 50, "output_tokens": 10},
            ]
            _write_jsonl(transcript, turn1)

            with _CaptureServer(200) as srv:
                endpoint = f"http://127.0.0.1:{srv.port}/v1/traces"
                hook_in = {"conversationId": "conv-multi", "transcriptPath": str(transcript), "cwd": tmp}

                self.assertTrue(agy_otel_hook.process_stop_event(hook_in, endpoint=endpoint, state_dir=state_dir))
                self.assertEqual(len(srv.received), 1)
                self.assertEqual(srv.content_types[0], "application/json")

                # Re-running with no new steps sends nothing.
                self.assertTrue(agy_otel_hook.process_stop_event(hook_in, endpoint=endpoint, state_dir=state_dir))
                self.assertEqual(len(srv.received), 1)

                # Turn with USER_INPUT only (canceled before model) sends nothing and advances cursor.
                _write_jsonl(
                    transcript,
                    turn1 + [{"step_index": 2, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:25:00Z"}],
                )
                self.assertTrue(agy_otel_hook.process_stop_event(hook_in, endpoint=endpoint, state_dir=state_dir))
                self.assertEqual(len(srv.received), 1)

                # Turn 3 adds a new USER_INPUT + PLANNER_RESPONSE: only turn 3 exports.
                _write_jsonl(
                    transcript,
                    turn1
                    + [
                        {"step_index": 2, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:25:00Z"},
                        {"step_index": 3, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:26:00Z"},
                        {"step_index": 4, "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-11-28T20:26:01Z", "model": "gemini-4-neon-high", "input_tokens": 80, "output_tokens": 15},
                    ],
                )
                self.assertTrue(agy_otel_hook.process_stop_event(hook_in, endpoint=endpoint, state_dir=state_dir))
                self.assertEqual(len(srv.received), 2)
                spans2 = srv.received[1]["resourceSpans"][0]["scopeSpans"][0]["spans"]
                self.assertEqual(len(spans2), 2)
                self.assertEqual(_attr_map(spans2[1]["attributes"])["gen_ai.usage.input_tokens"], 80)

    def test_http_failure_does_not_advance_cursor_and_exits_zero(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            transcript = tmp_path / "transcript.jsonl"
            state_dir = tmp_path / "state"
            _write_jsonl(
                transcript,
                [
                    {"step_index": 0, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:24:31Z"},
                    {"step_index": 1, "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-11-28T20:24:32Z", "model": "gemini-4-neon-high", "input_tokens": 50, "output_tokens": 10},
                ],
            )
            hook_in = {"conversationId": "conv-retry", "transcriptPath": str(transcript), "cwd": tmp}

            with _CaptureServer(503) as failing_srv:
                proc = subprocess.run(
                    [sys.executable, str(Path(__file__).resolve().parent / "agy_otel_hook.py")],
                    input=json.dumps(hook_in),
                    text=True,
                    capture_output=True,
                    env={
                        **os.environ,
                        "AGY_OTEL_ENDPOINT": f"http://127.0.0.1:{failing_srv.port}/v1/traces",
                        "AGY_OTEL_STATE_DIR": str(state_dir),
                    },
                    check=False,
                )
                self.assertEqual(proc.returncode, 0)
                self.assertEqual(json.loads(proc.stdout), {"decision": "allow"})

            # Cursor did not advance, so a subsequent healthy server receives the turn.
            with _CaptureServer(200) as ok_srv:
                ok = agy_otel_hook.process_stop_event(
                    hook_in,
                    endpoint=f"http://127.0.0.1:{ok_srv.port}/v1/traces",
                    state_dir=state_dir,
                )
                self.assertTrue(ok)
                self.assertEqual(len(ok_srv.received), 1)

    def test_malformed_transcript_coercion_and_missing_files_degrade_gracefully(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            state_dir = tmp_path / "state"
            transcript = tmp_path / "transcript.jsonl"
            _write_jsonl(
                transcript,
                [
                    "{not valid json",
                    {"step_index": "0", "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:24:31Z"},
                    {
                        "step_index": 1.0,
                        "type": "PLANNER_RESPONSE",
                        "status": "DONE",
                        "created_at": "2026-11-28T20:24:32Z",
                        "input_tokens": "12",
                        "output_tokens": 3.0,
                        "cache_read_tokens": True,  # bool must not coerce to 1
                    },
                ],
            )

            with _CaptureServer(200) as srv:
                endpoint = f"http://127.0.0.1:{srv.port}/v1/traces"
                # Missing transcriptPath degrades gracefully without crashing.
                self.assertTrue(
                    agy_otel_hook.process_stop_event(
                        {"conversationId": "conv-missing", "transcriptPath": str(tmp_path / "nope.jsonl"), "cwd": tmp},
                        endpoint=endpoint,
                        state_dir=state_dir,
                    )
                )
                self.assertEqual(len(srv.received), 0)

                # Corrupt JSONL line is skipped; string/float step_index and token counts coerce; bool drops.
                self.assertTrue(
                    agy_otel_hook.process_stop_event(
                        {"conversationId": "conv-corrupt", "transcriptPath": str(transcript), "cwd": tmp},
                        endpoint=endpoint,
                        state_dir=state_dir,
                    )
                )
                self.assertEqual(len(srv.received), 1)
                chat = srv.received[0]["resourceSpans"][0]["scopeSpans"][0]["spans"][1]
                chat_attrs = _attr_map(chat["attributes"])
                self.assertNotIn("gen_ai.request.model", chat_attrs)
                self.assertEqual(chat_attrs["gen_ai.usage.input_tokens"], 12)
                self.assertEqual(chat_attrs["gen_ai.usage.output_tokens"], 3)
                self.assertNotIn("gen_ai.usage.cache_read.input_tokens", chat_attrs)

                # String-encoded cursor value coerces cleanly and suppresses re-export.
                (state_dir / "conv-corrupt.json").write_text('{"last_exported_step_index": "1"}', encoding="utf-8")
                self.assertTrue(
                    agy_otel_hook.process_stop_event(
                        {"conversationId": "conv-corrupt", "transcriptPath": str(transcript), "cwd": tmp},
                        endpoint=endpoint,
                        state_dir=state_dir,
                    )
                )
                self.assertEqual(len(srv.received), 1)

    def test_endpoint_and_timeout_resolution(self) -> None:
        with mock.patch.dict(os.environ, {}, clear=True):
            self.assertEqual(agy_otel_hook._resolve_endpoint(), agy_otel_hook.DEFAULT_ENDPOINT)
            self.assertEqual(agy_otel_hook._resolve_timeout(), agy_otel_hook.DEFAULT_TIMEOUT_SECS)
        with mock.patch.dict(os.environ, {"OTEL_EXPORTER_OTLP_ENDPOINT": "https://otel.example:4318/", "AGY_OTEL_TIMEOUT_SECS": "2.5"}, clear=True):
            self.assertEqual(agy_otel_hook._resolve_endpoint(), "https://otel.example:4318/v1/traces")
            self.assertEqual(agy_otel_hook._resolve_timeout(), 2.5)
        with mock.patch.dict(
            os.environ,
            {
                "OTEL_EXPORTER_OTLP_ENDPOINT": "https://base.example:4318",
                "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example/v1/traces",
            },
            clear=True,
        ):
            self.assertEqual(agy_otel_hook._resolve_endpoint(), "https://traces.example/v1/traces")
        with mock.patch.dict(
            os.environ,
            {
                "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://traces.example/v1/traces",
                "AGY_OTEL_ENDPOINT": "https://agy.example/v1/traces",
                "AGY_OTEL_TIMEOUT_SECS": "not-a-float",
            },
            clear=True,
        ):
            self.assertEqual(agy_otel_hook._resolve_endpoint(), "https://agy.example/v1/traces")
            self.assertEqual(agy_otel_hook._resolve_timeout(), agy_otel_hook.DEFAULT_TIMEOUT_SECS)


if __name__ == "__main__":
    unittest.main()
```

- [ ] **Step 2: Run the tests to verify they fail**

Run from repo root:
```bash
python3 -m unittest discover -s examples/antigravity-hook -v
```
Expected: FAIL with `ModuleNotFoundError: No module named 'agy_otel_hook'`.

- [ ] **Step 3: Implement `examples/antigravity-hook/agy_otel_hook.py` and `examples/antigravity-hook/README.md`**

Create `examples/antigravity-hook/agy_otel_hook.py`:

```python
#!/usr/bin/env python3
"""Antigravity CLI (agy) Stop-hook OTLP/HTTP JSON trace exporter.

Reads unread steps from the conversation transcript.jsonl passed via stdin's
`transcriptPath`, emits bare-named GenAI-semconv spans (`invoke_agent`, `chat`,
`execute_tool`) under instrumentation scope `antigravity.otel`, and POSTs them
as OTLP/HTTP JSON to the configured collector.

Zero third-party dependencies (Python 3 stdlib only). Extracts step metadata
only; never exports prompts, thinking, tool arguments, tool outputs, or raw
error messages. Always outputs `{"decision": "allow"}` and exits 0 so telemetry
issues never block `agy`.
"""

from __future__ import annotations

import datetime
import fcntl
import hashlib
import json
import math
import os
import re
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

SCOPE_NAME = "antigravity.otel"
SCOPE_VERSION = "0.1.0"
DEFAULT_ENDPOINT = "https://agents-otel.k8s.somemissing.info:4318/v1/traces"
DEFAULT_TIMEOUT_SECS = 5.0
PROBE_TIMEOUT_SECS = 0.5
ERROR_TERMINATION_REASONS = frozenset(
    {
        "ERROR",
        "MAX_INVOCATIONS",
        "MAX_FORCED_INVOCATIONS",
        "MAX_TOKEN_BUDGET_EXCEEDED",
    }
)


def _str_attr(key: str, value: str) -> dict[str, Any]:
    return {"key": key, "value": {"stringValue": value}}


def _int_attr(key: str, value: int) -> dict[str, Any]:
    return {"key": key, "value": {"intValue": str(value)}}


def _str_array_attr(key: str, values: list[str]) -> dict[str, Any]:
    return {
        "key": key,
        "value": {"arrayValue": {"values": [{"stringValue": v} for v in values]}},
    }


def _det_hex(seed: str, length: int) -> str:
    return hashlib.sha256(seed.encode("utf-8")).hexdigest()[:length]


def _parse_iso_ns(ts: Any, fallback_ns: int) -> int:
    if not isinstance(ts, str) or not ts:
        return fallback_ns
    try:
        dt = datetime.datetime.fromisoformat(ts.replace("Z", "+00:00"))
        if dt.tzinfo is None:
            dt = dt.replace(tzinfo=datetime.timezone.utc)
        secs = int(dt.replace(microsecond=0).timestamp())
        return secs * 1_000_000_000 + dt.microsecond * 1_000
    except ValueError:
        return fallback_ns


def _coerce_int(value: Any) -> int | None:
    if isinstance(value, bool) or value is None:
        return None
    if isinstance(value, int):
        return value
    if isinstance(value, float):
        if math.isnan(value) or math.isinf(value):
            return None
        return int(value)
    if isinstance(value, str):
        try:
            return int(value.strip(), 10)
        except ValueError:
            return None
    return None


def _detect_agy_version() -> str:
    override = os.environ.get("AGY_OTEL_CLIENT_VERSION", "").strip()
    if override:
        return override
    try:
        out = subprocess.run(
            ["agy", "--version"],
            capture_output=True,
            text=True,
            timeout=PROBE_TIMEOUT_SECS,
            check=False,
        )
        if out.returncode == 0:
            lines = out.stdout.strip().splitlines()
            if lines:
                line = lines[-1].strip()
                if line:
                    return line
    except (OSError, subprocess.SubprocessError):
        pass
    return ""


def _detect_vcs_attrs(cwd: str) -> dict[str, str]:
    if not cwd or not os.path.isdir(cwd):
        return {}
    attrs: dict[str, str] = {"process.working_directory": cwd}

    def git(*args: str) -> str:
        try:
            proc = subprocess.run(
                ["git", "-C", cwd, *args],
                capture_output=True,
                text=True,
                timeout=PROBE_TIMEOUT_SECS,
                check=False,
            )
            if proc.returncode == 0:
                return proc.stdout.strip()
        except (OSError, subprocess.SubprocessError):
            pass
        return ""

    root = git("rev-parse", "--show-toplevel")
    if root:
        attrs["vcs.repository.name"] = os.path.basename(root)
        branch = git("branch", "--show-current")
        if branch:
            attrs["vcs.ref.head.name"] = branch
        commit = git("rev-parse", "--short", "HEAD")
        if commit:
            attrs["vcs.ref.head.revision"] = commit
        url = git("config", "--get", "remote.origin.url")
        if url:
            attrs["vcs.repository.url.full"] = url
    return attrs


def _split_turns(entries: list[dict[str, Any]]) -> list[list[dict[str, Any]]]:
    turns: list[list[dict[str, Any]]] = []
    current: list[dict[str, Any]] = []
    for entry in entries:
        if entry.get("type") == "USER_INPUT" and current:
            turns.append(current)
            current = [entry]
        else:
            current.append(entry)
    if current:
        turns.append(current)
    return turns


def build_otlp_payload(
    hook_input: dict[str, Any],
    entries: list[dict[str, Any]],
    *,
    now_ns: int,
    service_version: str = "",
    host_name: str = "",
    vcs_attrs: dict[str, str] | None = None,
) -> dict[str, Any] | None:
    conversation_id = str(hook_input.get("conversationId") or "").strip()
    if not conversation_id or not entries:
        return None

    termination_reason = str(hook_input.get("terminationReason") or "")
    turns = [
        turn
        for turn in _split_turns(entries)
        if any(e.get("type") == "PLANNER_RESPONSE" for e in turn)
    ]
    if not turns:
        return None

    spans: list[dict[str, Any]] = []
    for turn_idx, turn in enumerate(turns):
        is_last_turn = turn_idx == len(turns) - 1
        start_step = _coerce_int(turn[0].get("step_index"))
        if start_step is None:
            start_step = turn_idx
        trace_id = _det_hex(f"{conversation_id}:turn:{start_step}", 32)
        root_span_id = _det_hex(f"{conversation_id}:root:{start_step}", 16)

        turn_start_ns = _parse_iso_ns(turn[0].get("created_at"), now_ns)
        turn_end_ns = (
            now_ns
            if is_last_turn
            else _parse_iso_ns(turns[turn_idx + 1][0].get("created_at"), now_ns)
        )
        if turn_end_ns < turn_start_ns:
            turn_end_ns = turn_start_ns

        root_status: dict[str, Any] = {}
        if is_last_turn and termination_reason in ERROR_TERMINATION_REASONS:
            root_status = {"code": 2}

        root_span: dict[str, Any] = {
            "traceId": trace_id,
            "spanId": root_span_id,
            "name": "invoke_agent",
            "kind": 1,
            "startTimeUnixNano": str(turn_start_ns),
            "endTimeUnixNano": str(turn_end_ns),
            "attributes": [
                _str_attr("gen_ai.operation.name", "invoke_agent"),
                _str_attr("gen_ai.agent.name", "antigravity"),
                _str_attr("gen_ai.provider.name", "google"),
                _str_attr("gen_ai.conversation.id", conversation_id),
            ],
            "status": root_status,
        }
        spans.append(root_span)

        planner_indices = [
            idx for idx, item in enumerate(turn) if item.get("type") == "PLANNER_RESPONSE"
        ]
        for pos, p_idx in enumerate(planner_indices):
            step = turn[p_idx]
            step_index = _coerce_int(step.get("step_index"))
            if step_index is None:
                step_index = p_idx
            next_p_idx = planner_indices[pos + 1] if pos + 1 < len(planner_indices) else len(turn)
            between = turn[p_idx + 1 : next_p_idx]
            generic_steps = [item for item in between if item.get("type") == "GENERIC"]

            chat_start_ns = _parse_iso_ns(step.get("created_at"), turn_start_ns)
            if between:
                chat_end_ns = _parse_iso_ns(between[0].get("created_at"), chat_start_ns)
            elif next_p_idx < len(turn):
                chat_end_ns = _parse_iso_ns(turn[next_p_idx].get("created_at"), chat_start_ns)
            else:
                chat_end_ns = turn_end_ns
            if chat_end_ns < chat_start_ns:
                chat_end_ns = chat_start_ns

            chat_attrs: list[dict[str, Any]] = [
                _str_attr("gen_ai.operation.name", "chat"),
                _str_attr("gen_ai.provider.name", "google"),
                _str_attr("gen_ai.conversation.id", conversation_id),
            ]
            model = step.get("model")
            if isinstance(model, str) and model:
                chat_attrs.append(_str_attr("gen_ai.request.model", model))
                chat_attrs.append(_str_attr("gen_ai.response.model", model))
            in_tok = _coerce_int(step.get("input_tokens"))
            if in_tok is not None:
                chat_attrs.append(_int_attr("gen_ai.usage.input_tokens", in_tok))
            out_tok = _coerce_int(step.get("output_tokens"))
            if out_tok is not None:
                chat_attrs.append(_int_attr("gen_ai.usage.output_tokens", out_tok))
            cache_tok = _coerce_int(step.get("cache_read_tokens"))
            if cache_tok is not None:
                chat_attrs.append(_int_attr("gen_ai.usage.cache_read.input_tokens", cache_tok))

            raw_tool_calls = step.get("tool_calls")
            tool_calls = raw_tool_calls if isinstance(raw_tool_calls, list) else []
            if step.get("status") == "DONE":
                reason = "tool_calls" if tool_calls else "stop"
                chat_attrs.append(_str_array_attr("gen_ai.response.finish_reasons", [reason]))

            chat_status = {"code": 2} if step.get("status") == "ERROR" else {}
            spans.append(
                {
                    "traceId": trace_id,
                    "spanId": _det_hex(f"{conversation_id}:chat:{step_index}", 16),
                    "parentSpanId": root_span_id,
                    "name": "chat",
                    "kind": 3,
                    "startTimeUnixNano": str(chat_start_ns),
                    "endTimeUnixNano": str(chat_end_ns),
                    "attributes": chat_attrs,
                    "status": chat_status,
                }
            )

            next_phase_ns = (
                _parse_iso_ns(turn[next_p_idx].get("created_at"), turn_end_ns)
                if next_p_idx < len(turn)
                else turn_end_ns
            )
            pair_count = min(len(tool_calls), len(generic_steps))
            for t_idx in range(pair_count):
                tc = tool_calls[t_idx]
                g_step = generic_steps[t_idx]
                tool_name = tc.get("name") if isinstance(tc, dict) else None
                if not isinstance(tool_name, str) or not tool_name:
                    continue
                g_step_index = _coerce_int(g_step.get("step_index"))
                g_key = g_step_index if g_step_index is not None else f"{step_index}:{t_idx}"
                tool_start_ns = _parse_iso_ns(g_step.get("created_at"), chat_end_ns)
                tool_end_ns = max(next_phase_ns, tool_start_ns)
                tool_status = {"code": 2} if g_step.get("status") == "ERROR" else {}
                spans.append(
                    {
                        "traceId": trace_id,
                        "spanId": _det_hex(f"{conversation_id}:tool:{g_key}:{t_idx}", 16),
                        "parentSpanId": root_span_id,
                        "name": "execute_tool",
                        "kind": 1,
                        "startTimeUnixNano": str(tool_start_ns),
                        "endTimeUnixNano": str(tool_end_ns),
                        "attributes": [
                            _str_attr("gen_ai.operation.name", "execute_tool"),
                            _str_attr("gen_ai.provider.name", "google"),
                            _str_attr("gen_ai.conversation.id", conversation_id),
                            _str_attr("gen_ai.tool.name", tool_name),
                            _str_attr("gen_ai.tool.type", "function"),
                        ],
                        "status": tool_status,
                    }
                )

    res_attrs: list[dict[str, Any]] = [_str_attr("service.name", "antigravity")]
    if service_version:
        res_attrs.append(_str_attr("service.version", service_version))
    if host_name:
        res_attrs.append(_str_attr("host.name", host_name))
    if vcs_attrs:
        for k, v in sorted(vcs_attrs.items()):
            if v:
                res_attrs.append(_str_attr(k, v))

    return {
        "resourceSpans": [
            {
                "resource": {"attributes": res_attrs},
                "scopeSpans": [
                    {
                        "scope": {"name": SCOPE_NAME, "version": SCOPE_VERSION},
                        "spans": spans,
                    }
                ],
            }
        ]
    }


def _safe_filename(conversation_id: str) -> str:
    return re.sub(r"[^A-Za-z0-9._-]", "_", conversation_id)


def _read_transcript(path: Path, after_step: int) -> tuple[list[dict[str, Any]], int]:
    entries: list[dict[str, Any]] = []
    max_step = after_step
    if not path.is_file():
        return entries, max_step
    with path.open("r", encoding="utf-8", errors="replace") as fh:
        for line in fh:
            line = line.strip()
            if not line:
                continue
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if not isinstance(obj, dict):
                continue
            step_idx = _coerce_int(obj.get("step_index"))
            if step_idx is None or step_idx <= after_step:
                continue
            entries.append(obj)
            if step_idx > max_step:
                max_step = step_idx
    return entries, max_step


def _post_otlp(endpoint: str, payload: dict[str, Any], timeout_secs: float) -> bool:
    body = json.dumps(payload, separators=(",", ":")).encode("utf-8")
    req = urllib.request.Request(
        endpoint,
        data=body,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout_secs) as resp:
            return 200 <= resp.status < 300
    except (urllib.error.URLError, OSError, ValueError):
        return False


def _resolve_endpoint() -> str:
    for var in ("AGY_OTEL_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"):
        val = os.environ.get(var, "").strip()
        if val:
            return val
    base = os.environ.get("OTEL_EXPORTER_OTLP_ENDPOINT", "").strip().rstrip("/")
    if base:
        return f"{base}/v1/traces"
    return DEFAULT_ENDPOINT


def _resolve_timeout() -> float:
    raw = os.environ.get("AGY_OTEL_TIMEOUT_SECS", "").strip()
    if not raw:
        return DEFAULT_TIMEOUT_SECS
    try:
        val = float(raw)
        return val if val > 0 else DEFAULT_TIMEOUT_SECS
    except ValueError:
        return DEFAULT_TIMEOUT_SECS


def process_stop_event(
    hook_input: dict[str, Any],
    *,
    endpoint: str,
    state_dir: Path,
    timeout_secs: float = DEFAULT_TIMEOUT_SECS,
    now_ns: int | None = None,
) -> bool:
    conversation_id = str(hook_input.get("conversationId") or "").strip()
    transcript_str = str(hook_input.get("transcriptPath") or "").strip()
    if not conversation_id or not transcript_str:
        return True

    transcript_path = Path(transcript_str)
    if not transcript_path.is_file():
        return True

    state_dir.mkdir(parents=True, exist_ok=True)
    safe_id = _safe_filename(conversation_id)
    lock_path = state_dir / f"{safe_id}.lock"
    cursor_path = state_dir / f"{safe_id}.json"

    with lock_path.open("a+", encoding="utf-8") as lock_fh:
        fcntl.flock(lock_fh.fileno(), fcntl.LOCK_EX)
        last_step = -1
        if cursor_path.is_file():
            try:
                data = json.loads(cursor_path.read_text(encoding="utf-8"))
                parsed = _coerce_int(data.get("last_exported_step_index")) if isinstance(data, dict) else None
                if parsed is not None:
                    last_step = parsed
            except (OSError, json.JSONDecodeError):
                last_step = -1

        entries, max_step = _read_transcript(transcript_path, last_step)
        if not entries:
            return True

        cwd = str(hook_input.get("cwd") or "")
        if not cwd:
            workspaces = hook_input.get("workspacePaths")
            if isinstance(workspaces, list) and workspaces and isinstance(workspaces[0], str):
                cwd = workspaces[0]

        payload = build_otlp_payload(
            hook_input,
            entries,
            now_ns=now_ns if now_ns is not None else time.time_ns(),
            service_version=_detect_agy_version(),
            host_name=socket.gethostname(),
            vcs_attrs=_detect_vcs_attrs(cwd),
        )
        if payload is not None:
            if not _post_otlp(endpoint, payload, timeout_secs):
                return False

        tmp_path = state_dir / f"{safe_id}.json.tmp.{os.getpid()}"
        tmp_path.write_text(
            json.dumps({"last_exported_step_index": max_step}),
            encoding="utf-8",
        )
        os.replace(tmp_path, cursor_path)
        return True


def main() -> int:
    try:
        raw = sys.stdin.read()
        hook_input = json.loads(raw) if raw.strip() else {}
        if isinstance(hook_input, dict):
            state_dir = Path(
                os.environ.get(
                    "AGY_OTEL_STATE_DIR",
                    str(Path.home() / ".local" / "state" / "agy-otel" / "cursors"),
                )
            )
            process_stop_event(
                hook_input,
                endpoint=_resolve_endpoint(),
                state_dir=state_dir,
                timeout_secs=_resolve_timeout(),
            )
    except Exception:
        # Never block or fail agy on telemetry errors.
        pass
    sys.stdout.write('{"decision": "allow"}\n')
    sys.stdout.flush()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
```

Create `examples/antigravity-hook/README.md`:

```markdown
# Antigravity CLI (`agy`) OpenTelemetry `Stop` hook

Zero-dependency Python 3 stdlib `Stop` hook that reads unread steps from `agy`'s
`transcript.jsonl` (`transcriptPath`) and exports GenAI-semconv traces over
OTLP/HTTP JSON under instrumentation scope `antigravity.otel`.

## Installation

```bash
mkdir -p ~/.local/opt/agy-otel
ln -sf "$PWD/examples/antigravity-hook/agy_otel_hook.py" ~/.local/opt/agy-otel/agy_otel_hook.py
```

Add the hook to `~/.gemini/config/hooks.json`:

```json
{
  "otel-exporter": {
    "Stop": [
      {
        "type": "command",
        "command": "AGY_OTEL_ENDPOINT=https://agents-otel.k8s.somemissing.info:4318/v1/traces python3 ~/.local/opt/agy-otel/agy_otel_hook.py",
        "timeout": 15
      }
    ]
  }
}
```

## Environment variables

- `AGY_OTEL_ENDPOINT`: OTLP/HTTP `/v1/traces` URL (fallback:
  `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, `OTEL_EXPORTER_OTLP_ENDPOINT + "/v1/traces"`,
  default `https://agents-otel.k8s.somemissing.info:4318/v1/traces`).
- `AGY_OTEL_STATE_DIR`: cursor directory (default `~/.local/state/agy-otel/cursors`).
- `AGY_OTEL_TIMEOUT_SECS`: HTTP timeout in seconds (default `5.0`).
- `AGY_OTEL_CLIENT_VERSION`: overrides `agy --version` for `service.version`.

## Tests

```bash
python3 -m unittest discover -s examples/antigravity-hook -v
```
```

- [ ] **Step 4: Wire Python hook tests into `scripts/check.sh` and `.github/workflows/ci.yml`**

In `scripts/check.sh` inside the `step "test"` block (after line 48 `go test -tags=e2e ./e2e/validator/`), add:

```bash
python3 -m unittest discover -s examples/antigravity-hook -v
```

In `.github/workflows/ci.yml` inside the `test` job's `Test` step (after line 68 `go test -tags=e2e ./e2e/validator/`), add:

```yaml
          python3 -m unittest discover -s examples/antigravity-hook -v
```

- [ ] **Step 5: Run the unit tests to verify they pass**

Run from repo root:
```bash
chmod +x examples/antigravity-hook/agy_otel_hook.py
python3 -m unittest discover -s examples/antigravity-hook -v
bash -n scripts/check.sh && shellcheck scripts/check.sh
```
Expected: PASS — all 7 Python tests green (`OK`), shellcheck clean.

- [ ] **Step 6: Commit**

```bash
git add \
  examples/antigravity-hook/agy_otel_hook.py \
  examples/antigravity-hook/test_agy_otel_hook.py \
  examples/antigravity-hook/README.md \
  scripts/check.sh \
  .github/workflows/ci.yml
git commit -m "feat(examples): add zero-dependency Antigravity Stop-hook OTLP exporter"
```

---

### Task 3: Pin `antigravity.otel` wire shape with raw + canonical fixtures and conformance tests

**Files:**
- Create: `connector/codingagentconnector/internal/genai/testdata/antigravity-raw.otlp.json`
- Create: `connector/codingagentconnector/internal/genai/testdata/antigravity-canonical.otlp.json`
- Modify: `connector/codingagentconnector/internal/genai/normalizer_test.go:880-958`
- Modify: `connector/codingagentconnector/internal/genai/conformance_test.go:49-70`
- Modify: `connector/codingagentconnector/conformance_test.go:363-384`

**Interfaces:**
- Consumes: `agy_otel_hook.build_otlp_payload` (Task 2) to generate the raw fixture; `genai.New` claiming `antigravity.otel` (Task 1); `canonical.Conformance` and `TestCrossHarnessConformanceRegistry`.
- Produces: committed synthetic/hook-generated raw and canonical OTLP JSON fixtures pinning `antigravity.otel` against schema drift and verifying canonical vocabulary conformance in CI.

- [ ] **Step 1: Generate `antigravity-raw.otlp.json` directly from `agy_otel_hook.py`**

Run from repo root to emit one sanitized single-line OTLP JSON export matching a live multi-step `agy` turn (2 `PLANNER_RESPONSE` calls + 2 `execute_tool` calls including 1 tool error + VCS resource attrs):

```bash
python3 - <<'EOF' > connector/codingagentconnector/internal/genai/testdata/antigravity-raw.otlp.json
import json, sys
sys.path.insert(0, "examples/antigravity-hook")
import agy_otel_hook

entries = [
    {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:24:31Z"},
    {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-11-28T20:24:31Z", "model": "gemini-4-neon-high", "input_tokens": 13558, "cache_read_tokens": 0, "output_tokens": 657, "tool_calls": [{"name": "read_file"}, {"name": "run_command"}]},
    {"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE", "created_at": "2026-11-28T20:24:37Z"},
    {"step_index": 3, "source": "MODEL", "type": "GENERIC", "status": "ERROR", "created_at": "2026-11-28T20:24:38Z"},
    {"step_index": 4, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-11-28T20:24:39Z", "model": "gemini-4-neon-high", "input_tokens": 12026, "cache_read_tokens": 13559, "output_tokens": 693},
]
payload = agy_otel_hook.build_otlp_payload(
    {"conversationId": "56bb6b51-b6e4-4ad5-b941-124a08312caf", "terminationReason": "NO_TOOL_CALL"},
    entries,
    now_ns=1795897485_000_000_000,
    service_version="1.5.19",
    host_name="workstation",
    vcs_attrs={"process.working_directory": "/workspace/demo", "vcs.repository.name": "demo"},
)
print(json.dumps(payload, separators=(",", ":")))
EOF
```

- [ ] **Step 2: Generate `antigravity-canonical.otlp.json` by running the raw fixture through `genai.New`**

Run from `connector/codingagentconnector/` using a temporary Go helper named without a leading underscore (`go run` ignores `_`-prefixed files) and clean it up via `trap` regardless of exit status:

```bash
(
  trap 'rm -f gen_agy_fixture.go' EXIT
  cat <<'EOF' > gen_agy_fixture.go
//go:build ignore

package main

import (
	"context"
	"os"

	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/genai"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

type sink struct{ out ptrace.Traces }

func (*sink) Capabilities() consumer.Capabilities { return consumer.Capabilities{} }
func (s *sink) ConsumeTraces(_ context.Context, td ptrace.Traces) error {
	s.out = ptrace.NewTraces()
	td.CopyTo(s.out)
	return nil
}

func main() {
	raw, err := os.ReadFile("internal/genai/testdata/antigravity-raw.otlp.json")
	if err != nil {
		panic(err)
	}
	td, err := (&ptrace.JSONUnmarshaler{}).UnmarshalTraces(raw)
	if err != nil {
		panic(err)
	}
	s := &sink{}
	if err := genai.New(s, true).ConsumeTraces(context.Background(), td); err != nil {
		panic(err)
	}
	out, err := (&ptrace.JSONMarshaler{}).MarshalTraces(s.out)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile("internal/genai/testdata/antigravity-canonical.otlp.json", append(out, '\n'), 0o644); err != nil {
		panic(err)
	}
}
EOF
  go run gen_agy_fixture.go
)
```

- [ ] **Step 3: Wire `antigravity` into `normalizer_test.go`, `internal/genai/conformance_test.go`, and root `conformance_test.go`**

In `connector/codingagentconnector/internal/genai/normalizer_test.go`:
- In `TestGenAINormalizerProcessesCapturedRawFixtures`, add an inline comment noting that `antigravity` is synthetic/hook-generated (no live CI E2E stack) and append `{name: "antigravity"},` directly after `{name: "copilot-cli"},`:

```go
		{name: "copilot-cli"},
		// Synthetic fixture generated by examples/antigravity-hook/agy_otel_hook.py
		// from a live agy 1.5.19 transcript shape (no live CI E2E stack).
		{name: "antigravity"},
```

- In `TestCapturedCanonicalFixturesHoldNoContent`, append `{name: "antigravity"},` directly after `{name: "copilot-cli"},` with the same provenance comment.

In `connector/codingagentconnector/internal/genai/conformance_test.go`, add a `t.Run("antigravity", ...)` block inside `TestGenAIConformance`:

```go
	t.Run("antigravity", func(t *testing.T) {
		canonical.Conformance(t, canonical.Edge{
			Name:      "antigravity",
			LoadRaw:   loadRawFixture("antigravity-raw.otlp.json"),
			Normalize: normalizeViaNormalizer,
			Signals: []canonical.Signal{
				{RawKey: "gen_ai.usage.input_tokens", CanonicalKey: "gen_ai.usage.input_tokens", Kind: canonical.Sum},
				{RawKey: "gen_ai.usage.output_tokens", CanonicalKey: "gen_ai.usage.output_tokens", Kind: canonical.Sum},
				{RawKey: "gen_ai.usage.cache_read.input_tokens", CanonicalKey: "gen_ai.usage.cache_read.input_tokens", Kind: canonical.Sum},
			},
		})
	})
```

In `connector/codingagentconnector/conformance_test.go`, add a `conformanceFixture` entry directly after `copilot-cli` inside `TestCrossHarnessConformanceRegistry`:

```go
		{wired: "genai", edge: canonical.Edge{
			Name: "antigravity",
			LoadRaw: func() (canonical.RawInput, error) {
				return conformanceLoadOTLPLineTraces("internal/genai/testdata/antigravity-raw.otlp.json")
			},
			Normalize: conformanceConsumeTraces(genai.New),
			Signals: []canonical.Signal{
				{RawKey: "gen_ai.usage.input_tokens", CanonicalKey: "gen_ai.usage.input_tokens", Kind: canonical.Sum},
				{RawKey: "gen_ai.usage.output_tokens", CanonicalKey: "gen_ai.usage.output_tokens", Kind: canonical.Sum},
				{RawKey: "gen_ai.usage.cache_read.input_tokens", CanonicalKey: "gen_ai.usage.cache_read.input_tokens", Kind: canonical.Sum},
			},
		}},
```

- [ ] **Step 4: Run the connector test suite and conformance tests**

Run from `connector/codingagentconnector/`:
```bash
go test -race ./...
```
Expected: PASS — `TestGenAIConformance/antigravity`, `TestGenAINormalizerProcessesCapturedRawFixtures/antigravity`, `TestCapturedCanonicalFixturesHoldNoContent/antigravity`, and `TestCrossHarnessConformanceRegistry` all pass.

- [ ] **Step 5: Commit**

```bash
git add \
  connector/codingagentconnector/internal/genai/testdata/antigravity-raw.otlp.json \
  connector/codingagentconnector/internal/genai/testdata/antigravity-canonical.otlp.json \
  connector/codingagentconnector/internal/genai/normalizer_test.go \
  connector/codingagentconnector/internal/genai/conformance_test.go \
  connector/codingagentconnector/conformance_test.go
git commit -m "test(genai): pin antigravity.otel fixture and conformance coverage"
```

---

### Task 4: Install the hook locally and smoke-test against `agents-otel.k8s.somemissing.info:4318` (before opening PR)

**Files:**
- Create (outside repo): `~/.local/opt/agy-otel/agy_otel_hook.py` (symlink to repo script)
- Create (outside repo): `~/.gemini/config/hooks.json`

**Interfaces:**
- Consumes: `examples/antigravity-hook/agy_otel_hook.py` (Task 2), `https://agents-otel.k8s.somemissing.info:4318/v1/traces` (`vmubtkube-a` gateway).
- Produces: verified live `agy` `Stop` hook loading from `~/.gemini/config/hooks.json` and exporting raw `antigravity.otel` traces to the cluster gateway (proving the documented installation works before shipping docs/PR in Task 5).

- [ ] **Step 1: Symlink the hook script into `~/.local/opt/agy-otel/`**

```bash
mkdir -p ~/.local/opt/agy-otel
ln -sf /home/nick/Documents/workspace/go/src/github.com/nijave/otel-agent-trace-connector/examples/antigravity-hook/agy_otel_hook.py \
  ~/.local/opt/agy-otel/agy_otel_hook.py
```

- [ ] **Step 2: Write `~/.gemini/config/hooks.json`**

Check if `~/.gemini/config/hooks.json` already exists; if absent, create it (if present, merge the `"otel-exporter"` key without clobbering existing hooks):

```json
{
  "otel-exporter": {
    "Stop": [
      {
        "type": "command",
        "command": "AGY_OTEL_ENDPOINT=https://agents-otel.k8s.somemissing.info:4318/v1/traces python3 ~/.local/opt/agy-otel/agy_otel_hook.py",
        "timeout": 15
      }
    ]
  }
}
```

- [ ] **Step 3: Smoke-test hook discovery, shell expansion, and live HTTP 2xx export**

Run a one-shot non-interactive `agy` turn with `--log-file` and verify both hook loading and cursor advancement:

```bash
rm -f /tmp/agy-otel-smoke.log
agy --log-file /tmp/agy-otel-smoke.log -p "Reply with exactly: otel-smoke-ok"
grep -E 'loaded .* named hooks from .* hooks\.json' /tmp/agy-otel-smoke.log
ls -lt ~/.local/state/agy-otel/cursors/ | head -n 5
```

Expected:
- Log shows `loaded 1 named hooks from 1 hooks.json file(s)` (confirming `~/.gemini/config/hooks.json` is discovered and parsed, and `~` / `AGY_OTEL_ENDPOINT=...` work under `sh -c`). If `/tmp/agy-otel-smoke.log` is absent, check `~/.gemini/antigravity-cli/log/cli-*.log`; the cursor file below remains primary proof. If `agy` does not expand `~` or does not load `~/.gemini/config/hooks.json`, update `examples/antigravity-hook/README.md` and the hook command before proceeding to Task 5.
- A fresh `<conversationId>.json` cursor file appears under `~/.local/state/agy-otel/cursors/` (proving HTTP 2xx from `https://agents-otel.k8s.somemissing.info:4318/v1/traces`).

---

### Task 5: Update harness matrices, READMEs, design docs, run `./scripts/check.sh`, and open PR

**Files:**
- Modify: `docs/harnesses/genai-scopes.md`
- Modify: `docs/canonical-attributes.md:195-196`
- Modify: `docs/otel-signals.md`
- Modify: `docs/harnesses.md`
- Modify: `README.md`
- Modify: `connector/codingagentconnector/README.md`
- Modify: `docs/design.md`
- Modify: `docs/architecture.html`

**Interfaces:**
- Consumes: behavior implemented in Tasks 1–3 and verified live in Task 4.
- Produces: complete, accurate documentation and a green `./scripts/check.sh` PR ready to merge.

- [ ] **Step 1: Update `docs/harnesses/genai-scopes.md` and `docs/canonical-attributes.md`**

In `docs/harnesses/genai-scopes.md`:
1. Lines 3–5: add `` `antigravity.otel` `` to the claimed scope prefixes list.
2. Lines 15–19 (`## Signal support`): add a 5th column `antigravity.otel`:
   - Traces: `via Stop hook (examples/antigravity-hook)`
   - Logs: `none`
   - Metrics: `none`
3. Lines 21–25: update "all three emitter families" → "all four emitter families" and append `agy 1.5.19 verified 2026-11-28` to the `Last verified` line.
4. Line 31: update "All four emitters put native OTel traces on the wire" → "Four of the five scopes come from native OTel tracers; `antigravity.otel` is emitted by the reference `Stop`-hook script (`examples/antigravity-hook/agy_otel_hook.py`), because `agy` has no built-in OTLP exporter."
5. Line 49: update "the four prefixes" → "the five prefixes".
6. Directly after the `#### github.copilot` section (after line 225, keeping the blank line before the next heading), insert the full `#### antigravity.otel` section:

```markdown
#### antigravity.otel

Scope `antigravity.otel` (emitted by `examples/antigravity-hook/agy_otel_hook.py`,
wired on `agy`'s synchronous `Stop` hook in `~/.gemini/config/hooks.json`).
Headline caveats:

- **Hook-based, not native OTel:** Antigravity CLI (`agy` 1.5.19) has no
  built-in OTLP exporter. The hook reads unread entries from `transcript.jsonl`
  (`transcriptPath`) on `Stop`; a hard kill (`SIGKILL`) skips `Stop` until a
  later `Stop` fires for that conversation.
- **At-least-once delivery & split continuations:** If an HTTP POST lands at
  the collector before a lost response or cursor-write failure, the next `Stop`
  re-POSTs with deterministic IDs (ClickHouse does not dedupe token sums). If
  another `Stop` hook returns `"continue"`, the continuation exports as a
  separate `invoke_agent` trace (token sums stay accurate; root counts
  increment).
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
| `gen_ai.usage.input_tokens` | chat | same | kept (non-cached input tokens; absent when the step omits a valid integer `input_tokens`) |
| `gen_ai.usage.output_tokens` | chat | same | kept (absent when the step omits a valid integer `output_tokens`) |
| `gen_ai.usage.cache_read.input_tokens` | chat | same | kept (absent when the step omits a valid integer `cache_read_tokens`) |
| `gen_ai.tool.name` / `gen_ai.tool.type` | execute_tool | same | kept (paired in order from `PLANNER_RESPONSE.tool_calls` to following `GENERIC` steps; truncated tool batches cap at `min(len(tool_calls), len(generic_steps))`) |
| `process.working_directory`, `vcs.*` (resource) | resource | — | dropped from canonical output by `FilterResource` (preserved in raw pipeline) |
```

7. Under `#### Canonical usage keys with no GenAI-edge source`: update "Across all four emitters" → "Across all five scopes", add `antigravity.otel` to `total_tokens`, `cache_write.input_tokens`, `reasoning.output_tokens`, `time_to_first_chunk`, and `coding_agent.usage.cost`, and change `all four` → `all five` on `coding_agent.request.attempt` and `coding_agent.agent.parent_id`.
8. `## Sources`: add a bullet for Antigravity CLI 1.5.19 (`hooks.md` built-in customization doc + live `transcript.jsonl` inspection on 2026-11-28 + `examples/antigravity-hook/agy_otel_hook.py`).

In `docs/canonical-attributes.md:195-196`:
Update `(openai-v2, util-genai, Strands, GitHub Copilot)` → `(openai-v2, util-genai, Strands, GitHub Copilot, Antigravity)`.

- [ ] **Step 2: Update `docs/otel-signals.md` and `docs/harnesses.md`**

In `docs/otel-signals.md`:
- Add a row to the `## Summary` table:
  ```markdown
  | **Antigravity CLI (`agy`)** | via `Stop` hook only (no built-in exporter) | none | none | traces (GenAI edge, `antigravity.otel`) |
  ```
- Add a brief `## Antigravity CLI` subsection noting that `agy` 1.5.19 has no native OTLP exporter and exports traces via `examples/antigravity-hook/agy_otel_hook.py` reading `transcript.jsonl` on `Stop`.

In `docs/harnesses.md`:
- Add a row to the `## Summary` table:
  ```markdown
  | **Antigravity CLI (`agy`)** | traces (via `Stop` hook reading `transcript.jsonl`) | yes (input, output, cache_read; no cache_write/reasoning/cost) | yes, via hook VCS resource attrs (raw only) | no | yes (traces edge, `antigravity.otel`) |
  ```
- Under `## Relevance to the connector`, add a paragraph noting `agy` 1.5.19 has no native OTLP export and is supported via the reference `Stop` hook (`examples/antigravity-hook/`) claimed on scope `antigravity.otel` through the GenAI edge.

- [ ] **Step 3: Update `README.md`, `connector/codingagentconnector/README.md`, `docs/design.md`, and `docs/architecture.html`**

- In `README.md`:
  - Add a top bullet after **OpenHands**:
    ```markdown
    - **Antigravity CLI (`agy`):** normalizes GenAI-semconv traces emitted by the
      reference `Stop` hook ([`examples/antigravity-hook/`](examples/antigravity-hook/),
      scope `antigravity.otel`) through the shared GenAI edge. `agy` has no native
      OTLP exporter; the hook reads per-step model, token usage, and tool calls from
      `transcript.jsonl` without exporting prompt or tool content.
    ```
  - Add a row to the Supported harnesses table:
    ```markdown
    | Antigravity CLI (`agy`) | traces | instrumentation scope starting with `antigravity.otel` (GenAI-semconv edge) | `Stop` hook in `~/.gemini/config/hooks.json` running `examples/antigravity-hook/agy_otel_hook.py` |
    ```
- In `connector/codingagentconnector/README.md`:
  - Add a standalone bullet directly after **GitHub Copilot (traces → traces)** (line 50), mirroring Copilot's placement:
    ```markdown
    - **Antigravity CLI (traces → traces):** claims instrumentation scope
      `antigravity.otel` (emitted by `examples/antigravity-hook/agy_otel_hook.py`)
      through the shared GenAI-semconv edge; spans rename via the standard operation
      table (`invoke_agent antigravity`, `chat <model>`, `execute_tool <tool>`), and
      raw VCS resource attributes drop from canonical output.
    ```
- In `docs/design.md`:
  - Under `Implemented sources` (after line 996), add a standalone bullet mirroring GitHub Copilot:
    ```markdown
      - Antigravity CLI `Stop`-hook trace normalization (via the GenAI edge, scope
        prefix `antigravity.otel`, using `examples/antigravity-hook/agy_otel_hook.py`).
    ```
  - Add one bullet in `Known limitations and future work` noting that Antigravity CLI uses Python hook unit tests + committed fixtures (no live CI E2E stack due to interactive Google auth).
- In `docs/architecture.html:399`:
  - Add `antigravity.otel` to the `genai` scope-prefix list (`openai_v2, util.genai, strands.telemetry, github.copilot, antigravity.otel`).

- [ ] **Step 4: Run full unpaid CI verification and all live E2E stacks**

Run from repo root:
```bash
./scripts/check.sh
```
Expected: `ALL CHECKS PASSED` (including the newly wired Python hook `unittest` step, Go tests/race tests, `TestCrossHarnessConformanceRegistry`, `TestVocabularyDocsMirror`, `golangci-lint`, Collector build, Compose checks, container builds, and `goreleaser check`).

Run every live E2E stack locally (per `AGENTS.md` shared-surface rule and user confirmation):
- OpenCode Go key (`OPENCODE_API_KEY`): `./scripts/e2e.sh`, `./scripts/e2e-claude.sh`, `./scripts/e2e-opencode.sh`, `./scripts/e2e-pi.sh`
- OpenRouter key (`OPENROUTER_API_KEY`): `./scripts/e2e-openai.sh`, `./scripts/e2e-strands.sh`, `./scripts/e2e-copilot.sh`, `./scripts/e2e-openhands.sh`
- Zero-cost routing stack: `./scripts/e2e-routing.sh`

Expected: every stack exits `0` and validates canonical traces.

- [ ] **Step 5: Commit, push branch, and open PR**

```bash
git add \
  docs/harnesses/genai-scopes.md \
  docs/canonical-attributes.md \
  docs/otel-signals.md \
  docs/harnesses.md \
  README.md \
  connector/codingagentconnector/README.md \
  docs/design.md \
  docs/architecture.html \
  docs/superpowers/specs/2026-11-28-antigravity-otel-hooks-design.md \
  docs/superpowers/plans/2026-11-28-antigravity-otel-hooks.md
git commit -m "docs: document Antigravity CLI Stop-hook OTLP support"
git push -u origin feat/antigravity-otel-support
gh pr create --title "feat: Antigravity CLI (agy) telemetry support via Stop hook" \
  --body "Implements docs/superpowers/specs/2026-11-28-antigravity-otel-hooks-design.md"
```

---

### Task 6: Release `otel-agent-trace-connector`, roll out `vmubtkube-a`, and verify in ClickHouse

**Files:**
- Modify (in `vmubtkube-a`): `/home/nick/Documents/workspace/infra/k8s-manifests/vmubtkube-a/otel-agent-trace-connector.yaml:244`
- Modify (in `vmubtkube-a`): `/home/nick/Documents/workspace/infra/k8s-manifests/vmubtkube-a/docs/coding-agent-traces.md`

**Interfaces:**
- Consumes: merged PR from Task 5; live hook verified in Task 4; ClickHouse pod in `hyperdx` namespace.
- Produces: published `ghcr.io/nijave/otel-agent-trace-connector:<tag>` deployed on `vmubtkube-a` and verified canonical `antigravity` spans in ClickHouse/HyperDX.

- [ ] **Step 1: Merge PR and cut release tag (`TAG=v0.10.0` or `TAG=v0.10.0-beta.1` per maintainer preference)**

After PR review/merge to `main`:

```bash
TAG=v0.10.0   # or v0.10.0-beta.1
git checkout main && git pull --ff-only
git tag -a "$TAG" -m "$TAG"
git push origin "$TAG"
```

Wait for the GitHub Actions release workflow to publish `ghcr.io/nijave/otel-agent-trace-connector:${TAG}`.

- [ ] **Step 2: Bump `otel-agent-trace-connector.yaml` and update `docs/coding-agent-traces.md` in `vmubtkube-a`**

In `/home/nick/Documents/workspace/infra/k8s-manifests/vmubtkube-a/otel-agent-trace-connector.yaml`:
- Update line 244: `image: ghcr.io/nijave/otel-agent-trace-connector:${TAG}` (intentional manual fast-track ahead of the `# renovate:` annotation on line 243).

In `/home/nick/Documents/workspace/infra/k8s-manifests/vmubtkube-a/docs/coding-agent-traces.md`:
- Add an Antigravity CLI (`agy`) subsection under `## Pointing an agent at it` showing the `~/.gemini/config/hooks.json` `Stop` hook pointing at `https://agents-otel.k8s.somemissing.info:4318/v1/traces`.

Commit and push in `vmubtkube-a` (following `vmubtkube-a`'s own repo checks/PR conventions), then wait for ArgoCD / Reloader to roll the two `otel-agent-trace-connector` pods.

- [ ] **Step 3: Trigger a fresh `agy` turn and verify raw + canonical spans in ClickHouse**

Run a short `agy` turn that invokes at least one tool (e.g. `agy -p "Run 'echo agy-otel-check' and report the output."`), then query ClickHouse (`querying-hyperdx-clickhouse` skill):

```sql
SELECT
  SpanName,
  ServiceName,
  ScopeName,
  SpanAttributes['coding_agent.source'] AS source,
  SpanAttributes['coding_agent.client.name'] AS client,
  SpanAttributes['gen_ai.request.model'] AS model,
  SpanAttributes['gen_ai.usage.input_tokens'] AS tok_in,
  SpanAttributes['gen_ai.usage.cache_read.input_tokens'] AS tok_cache,
  SpanAttributes['gen_ai.usage.output_tokens'] AS tok_out,
  StatusCode,
  count() AS n
FROM otel.otel_traces
WHERE ServiceName = 'antigravity'
  AND Timestamp > now() - INTERVAL 15 MINUTE
GROUP BY SpanName, ServiceName, ScopeName, source, client, model, tok_in, tok_cache, tok_out, StatusCode
ORDER BY SpanName
```

Expected:
- Raw spans appear with bare names (`invoke_agent`, `chat`, `execute_tool`), `source = ''`, and raw VCS resource attrs (`ResourceAttributes['vcs.repository.name']`).
- Canonical spans appear with renamed names (`invoke_agent antigravity`, `chat <model>`, `execute_tool <tool>`), `source = 'native'`, `client = 'antigravity'`, non-zero `tok_in`/`tok_out`, and `ResourceAttributes['telemetry.source'] = 'coding-agent'`.
- Verify **zero double-counting** in the exact HyperDX dashboard filter:
  ```sql
  SELECT count() FROM otel.otel_traces
  WHERE ServiceName = 'antigravity'
    AND SpanName LIKE 'chat %'
    AND ResourceAttributes['telemetry.source'] = 'coding-agent'
    AND Timestamp > now() - INTERVAL 15 MINUTE
  ```
  Count must equal the exact number of `PLANNER_RESPONSE` calls in the test turn (1×, not 2×).
