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
import http.client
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
DEFAULT_ENDPOINT = "http://localhost:4318/v1/traces"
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
    all_turns = _split_turns(entries)

    spans: list[dict[str, Any]] = []
    for turn_idx, turn in enumerate(all_turns):
        if not any(e.get("type") == "PLANNER_RESPONSE" for e in turn):
            continue
        is_last_turn = turn_idx == len(all_turns) - 1
        start_step = _coerce_int(turn[0].get("step_index"))
        if start_step is None:
            start_step = turn_idx
        trace_id = _det_hex(f"{conversation_id}:turn:{start_step}", 32)
        root_span_id = _det_hex(f"{conversation_id}:root:{start_step}", 16)

        turn_start_ns = _parse_iso_ns(turn[0].get("created_at"), now_ns)
        turn_end_ns = (
            now_ns
            if is_last_turn
            else _parse_iso_ns(all_turns[turn_idx + 1][0].get("created_at"), now_ns)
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
            # agy's input_tokens leaves out cache reads. Send it as is: the
            # connector adds them for this scope, so adding here counts twice.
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

    if not spans:
        return None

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
    except (urllib.error.URLError, http.client.HTTPException, OSError, ValueError):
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
