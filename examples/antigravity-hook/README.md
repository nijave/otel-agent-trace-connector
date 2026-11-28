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
