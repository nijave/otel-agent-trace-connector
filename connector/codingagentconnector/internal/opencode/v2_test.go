// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package opencode

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/ptrace"

	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/canonical"
)

// The 2.x fixture is a wire capture of @opencode/cli 2.6.7 (one shell tool turn)
// run against z-ai/glm-5.3-flash on OpenRouter. Trimmed to the step, tool, and a
// few noise spans.
const fixture2x = "opencode-2x-native-traces.json"

func TestOpenCode2Conformance(t *testing.T) {
	canonical.Conformance(t, canonical.Edge{
		Name:      "opencode",
		LoadRaw:   func() (canonical.RawInput, error) { return loadFixtureTraces(fixture2x) },
		Normalize: normalizeViaNormalizer,
		Signals: []canonical.Signal{
			{RawKey: "gen_ai.usage.input_tokens", CanonicalKey: "gen_ai.usage.input_tokens", Kind: canonical.Sum},
			{RawKey: "gen_ai.usage.output_tokens", CanonicalKey: "gen_ai.usage.output_tokens", Kind: canonical.Sum},
			{RawKey: "gen_ai.usage.cache_read.input_tokens", CanonicalKey: "gen_ai.usage.cache_read.input_tokens", Kind: canonical.Sum},
			{RawKey: "gen_ai.response.finish_reasons", CanonicalKey: "gen_ai.response.finish_reasons", Kind: canonical.Presence},
			{RawKey: "gen_ai.tool.call.id", CanonicalKey: "gen_ai.tool.call.id", Kind: canonical.Presence},
			{RawKey: "opencode.usage.cost_usd", CanonicalKey: "coding_agent.usage.cost", Kind: canonical.Presence},
		},
	})
}

func TestOpenCode2SpanShape(t *testing.T) {
	raw, err := loadFixtureTraces(fixture2x)
	require.NoError(t, err)
	out, err := normalizeViaNormalizer(raw)
	require.NoError(t, err)

	byID := map[[8]byte]ptrace.Span{}
	for _, span := range allSpans(out) {
		byID[span.SpanID()] = span
	}
	names := map[string]int{}
	for _, span := range byID {
		names[span.Name()]++
		parent, ok := byID[span.ParentSpanID()]
		if span.Name() == "invoke_agent opencode" {
			require.True(t, span.ParentSpanID().IsEmpty())
			requireStr(t, span, "coding_agent.client.version", "2.6.7")
			requireStr(t, span, "gen_ai.provider.name", "openrouter")
			conversation, found := span.Attributes().Get("gen_ai.conversation.id")
			require.True(t, found)
			require.NotEmpty(t, conversation.Str())
			continue
		}
		require.True(t, ok, "%s must hang off a kept step span", span.Name())
		require.Equal(t, "invoke_agent opencode", parent.Name())
	}
	require.Equal(t, map[string]int{"invoke_agent opencode": 2, "chat z-ai/glm-5.3-flash": 2, "execute_tool shell": 1}, names)
}

// 2.x sets none of these on any span, so the step span does not allow them.
func TestOpenCode2StepCopiesNoResponseIdentity(t *testing.T) {
	traces := ptrace.NewTraces()
	span := newGroup(traces, "effect", "SessionStep.attempt")
	traces.ResourceSpans().At(0).Resource().Attributes().PutStr("service.name", "opencode")
	span.Attributes().PutStr("gen_ai.response.id", "resp-1")
	span.Attributes().PutStr("gen_ai.response.model", "served-model")
	span.Attributes().PutInt("gen_ai.request.max_tokens", 100)

	out, err := normalizeViaNormalizer(canonical.RawInput{Traces: traces})
	require.NoError(t, err)
	spans := allSpans(out)
	require.Len(t, spans, 1)
	for _, key := range []string{"gen_ai.response.id", "gen_ai.response.model", "gen_ai.request.max_tokens"} {
		_, ok := spans[0].Attributes().Get(key)
		require.False(t, ok, key)
	}
}

// The `effect` scope belongs to any Effect application, so only OpenCode's
// service.name claims it.
func TestClaimEffectScopeNeedsOpenCodeService(t *testing.T) {
	for _, tc := range []struct {
		service string
		want    bool
	}{{"opencode", true}, {"some-effect-app", false}, {"", false}} {
		traces := ptrace.NewTraces()
		newGroup(traces, "effect", "SessionStep.attempt")
		if tc.service != "" {
			traces.ResourceSpans().At(0).Resource().Attributes().PutStr("service.name", tc.service)
		}
		require.Equal(t, tc.want, Claimer.Claim(traces.ResourceSpans().At(0)), "service %q", tc.service)
	}
}

// 1.x puts its own Effect spans named Tool.execute in the `opencode` scope
// next to the AI SDK spans; only the 2.x scope may map that name.
func TestScopesDoNotShareSpanNames(t *testing.T) {
	input := ptrace.NewTraces()
	newGroup(input, "opencode", "Tool.execute")
	newGroup(input, "effect", "ai.streamText")
	input.ResourceSpans().At(1).Resource().Attributes().PutStr("service.name", "opencode")
	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(t.Context(), input))
	require.Empty(t, sink.all())
}

func requireStr(t *testing.T, span ptrace.Span, key, want string) {
	t.Helper()
	value, ok := span.Attributes().Get(key)
	require.True(t, ok, "%s missing %s", span.Name(), key)
	require.Equal(t, want, value.Str())
}

func TestOpenCode2DropsStatusMessage(t *testing.T) {
	input := ptrace.NewTraces()
	tool := newGroup(input, "effect", "Tool.execute")
	input.ResourceSpans().At(0).Resource().Attributes().PutStr("service.name", "opencode")
	tool.Status().SetCode(ptrace.StatusCodeError)
	tool.Status().SetMessage("tool output")
	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(t.Context(), input))
	got := allSpans(sink.all()[0])[0].Status()
	require.Equal(t, ptrace.StatusCodeError, got.Code())
	require.Empty(t, got.Message())
}
