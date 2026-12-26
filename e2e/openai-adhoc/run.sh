#!/bin/sh
set -eu

if [ -z "${OPENAI_API_KEY:-}" ]; then
  echo "OPENAI_API_KEY (your OpenRouter API key) is required; this test runs a real paid model." >&2
  exit 2
fi

# One run. genai-openai has a single semconv mode, so there is no
# OTEL_SEMCONV_STABILITY_OPT_IN variant to cover.
OTEL_SERVICE_NAME=openai-adhoc \
  timeout --signal=TERM "${E2E_AGENT_TIMEOUT:-10m}" python /work/agent.py
