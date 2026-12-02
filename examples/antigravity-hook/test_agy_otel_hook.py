import http.client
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
            self.assertEqual(agy_otel_hook._resolve_endpoint(), "http://localhost:4318/v1/traces")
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

    def test_trailing_empty_turn_does_not_corrupt_previous_turn_end_or_status(self) -> None:
        t1_start = 1795897471_000_000_000  # 2026-11-28T20:24:31Z
        t2_start = 1795897500_000_000_000  # 2026-11-28T20:25:00Z
        t_now = 1795897560_000_000_000     # 2026-11-28T20:26:00Z
        entries = [
            {"step_index": 0, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:24:31Z"},
            {
                "step_index": 1,
                "type": "PLANNER_RESPONSE",
                "status": "DONE",
                "created_at": "2026-11-28T20:24:31Z",
                "model": "gemini-4-neon-high",
                "input_tokens": 50,
                "output_tokens": 10,
            },
            # Turn 2 never got a PLANNER_RESPONSE and ended in ERROR.
            {"step_index": 2, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-11-28T20:25:00Z"},
        ]
        payload = agy_otel_hook.build_otlp_payload(
            {"conversationId": "conv-trail", "terminationReason": "ERROR"},
            entries,
            now_ns=t_now,
        )
        self.assertIsNotNone(payload)
        spans = payload["resourceSpans"][0]["scopeSpans"][0]["spans"]
        self.assertEqual(len(spans), 2)
        root, chat = spans[0], spans[1]
        self.assertEqual(root["status"], {}, "earlier healthy turn must not inherit trailing empty turn ERROR")
        self.assertEqual((int(root["startTimeUnixNano"]), int(root["endTimeUnixNano"])), (t1_start, t2_start))
        self.assertEqual(int(chat["endTimeUnixNano"]), t2_start)

    def test_post_otlp_catches_http_exception(self) -> None:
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
            hook_in = {"conversationId": "conv-http-exc", "transcriptPath": str(transcript), "cwd": tmp}
            with mock.patch("urllib.request.urlopen", side_effect=http.client.BadStatusLine("bad")):
                ok = agy_otel_hook.process_stop_event(
                    hook_in,
                    endpoint="http://127.0.0.1:4318/v1/traces",
                    state_dir=state_dir,
                )
            self.assertFalse(ok)
            self.assertFalse((state_dir / "conv-http-exc.json").exists())


if __name__ == "__main__":
    unittest.main()
