// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package genai

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/content"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

type traceSink struct {
	mu     sync.Mutex
	traces []ptrace.Traces
}

func (*traceSink) Capabilities() consumer.Capabilities { return consumer.Capabilities{} }
func (s *traceSink) ConsumeTraces(_ context.Context, traces ptrace.Traces) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := ptrace.NewTraces()
	traces.CopyTo(copied)
	s.traces = append(s.traces, copied)
	return nil
}
func (s *traceSink) all() []ptrace.Traces {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ptrace.Traces(nil), s.traces...)
}

// newGroup appends a resource group with one scope and one named span and
// returns the span for further decoration.
func newGroup(traces ptrace.Traces, scopeName, spanName string) ptrace.Span {
	rs := traces.ResourceSpans().AppendEmpty()
	ss := rs.ScopeSpans().AppendEmpty()
	ss.Scope().SetName(scopeName)
	span := ss.Spans().AppendEmpty()
	span.SetName(spanName)
	return span
}

func TestGenAINormalizerClaimsKnownScopes(t *testing.T) {
	for _, scope := range []string{
		"opentelemetry.instrumentation.openai_v2",
		"opentelemetry.util.genai.handler",
		"strands.telemetry.tracer",
		"github.copilot",
		"antigravity.otel",
	} {
		input := ptrace.NewTraces()
		span := newGroup(input, scope, "chat glm-4.7")
		span.Attributes().PutStr("gen_ai.operation.name", "chat")
		span.Attributes().PutStr("gen_ai.request.model", "glm-4.7")
		sink := &traceSink{}
		require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
		require.Len(t, sink.all(), 1, "scope %q must be claimed", scope)
	}
}

func TestGenAINormalizerClaimsCopilotScope(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "github-copilot")
	rs.Resource().Attributes().PutStr("service.version", "1.0.64")
	ss := rs.ScopeSpans().AppendEmpty()
	ss.Scope().SetName("github.copilot")

	root := ss.Spans().AppendEmpty()
	root.SetName("invoke_agent")
	root.SetKind(ptrace.SpanKindInternal)
	root.Attributes().PutStr("gen_ai.operation.name", "invoke_agent")
	root.Attributes().PutStr("gen_ai.agent.name", "copilot-cli")
	root.Attributes().PutStr("gen_ai.conversation.id", "11111111-2222-3333-4444-555555555555")
	root.Attributes().PutInt("gen_ai.usage.input_tokens", 120)
	root.Attributes().PutInt("gen_ai.usage.output_tokens", 80)
	root.Attributes().PutDouble("github.copilot.cost", 0.15)
	root.Attributes().PutInt("github.copilot.aiu", 1)
	// Capture-gated content must never survive on claimed spans.
	root.Attributes().PutStr("gen_ai.system_instructions", "secret system prompt")

	chat := ss.Spans().AppendEmpty()
	chat.SetName("chat")
	chat.SetKind(ptrace.SpanKindClient)
	chat.Attributes().PutStr("gen_ai.operation.name", "chat")
	chat.Attributes().PutStr("gen_ai.request.model", "gpt-5.2")

	hook := ss.Spans().AppendEmpty()
	hook.SetName("execute_hook PreToolUse")
	hook.Attributes().PutStr("gen_ai.operation.name", "execute_hook")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1)
	spans := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans()

	require.Equal(t, "invoke_agent copilot-cli", spans.At(0).Name())
	require.Equal(t, "chat gpt-5.2", spans.At(1).Name())
	// Operations outside the rename table keep their wire names.
	require.Equal(t, "execute_hook PreToolUse", spans.At(2).Name())

	attrs := spans.At(0).Attributes()
	require.Equal(t, "native", fixtureAttrString(t, attrs, "coding_agent.source"))
	require.Equal(t, "github.copilot", fixtureAttrString(t, attrs, "coding_agent.source.scope"))
	require.Equal(t, "github-copilot", fixtureAttrString(t, attrs, "coding_agent.client.name"))
	require.Equal(t, "1.0.64", fixtureAttrString(t, attrs, "coding_agent.client.version"))
	_, ok := attrs.Get("github.copilot.cost")
	require.False(t, ok, "vendor extras must not reach canonical output")
	_, ok = attrs.Get("github.copilot.aiu")
	require.False(t, ok, "vendor extras must not reach canonical output")
	_, ok = attrs.Get("gen_ai.system_instructions")
	require.False(t, ok, "capture-gated content must be stripped")

	// The input handed to the connector is never mutated.
	_, ok = input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Attributes().Get("gen_ai.system_instructions")
	require.True(t, ok)
}

func fixtureAttrString(t *testing.T, attrs pcommon.Map, key string) string {
	t.Helper()
	value, ok := attrs.Get(key)
	require.True(t, ok, "attribute %q missing", key)
	return value.Str()
}

func TestGenAINormalizerSkipsUnknownScopesAndClaudeGroups(t *testing.T) {
	input := ptrace.NewTraces()
	// Unknown scope: some application tracer.
	newGroup(input, "my-app", "startup")
	// Claude group: the Claude normalizer owns it even when a GenAI scope is present.
	claudeGroup := input.ResourceSpans().AppendEmpty()
	claudeScope := claudeGroup.ScopeSpans().AppendEmpty()
	claudeScope.Scope().SetName("opentelemetry.util.genai.handler")
	claudeScope.Spans().AppendEmpty().SetName("claude_code.interaction")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Empty(t, sink.all(), "no group may be claimed")
}

func TestGenAINormalizerSkipsOpenCodeGroups(t *testing.T) {
	input := ptrace.NewTraces()
	// OpenCode group: the OpenCode normalizer owns it even when a GenAI scope
	// is present; claiming here would emit the group twice and leak raw ai.*
	// attributes into canonical output.
	opencodeGroup := input.ResourceSpans().AppendEmpty()
	opencodeScope := opencodeGroup.ScopeSpans().AppendEmpty()
	opencodeScope.Scope().SetName("opencode")
	opencodeScope.Spans().AppendEmpty().SetName("ai.streamText")
	genaiScope := opencodeGroup.ScopeSpans().AppendEmpty()
	genaiScope.Scope().SetName("opentelemetry.util.genai.handler")
	genaiScope.Spans().AppendEmpty().SetName("chat glm-4.7")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Empty(t, sink.all(), "the OpenCode normalizer owns this group")
}

func TestGenAINormalizerSkipsOpenHandsGroups(t *testing.T) {
	input := ptrace.NewTraces()
	// OpenHands group: the OpenHands normalizer owns it even when a GenAI
	// scope is present; claiming here would emit the group twice.
	openHandsGroup := input.ResourceSpans().AppendEmpty()
	lmnrScope := openHandsGroup.ScopeSpans().AppendEmpty()
	lmnrScope.Scope().SetName("lmnr.tracer")
	lmnrScope.Spans().AppendEmpty().SetName("conversation")
	genaiScope := openHandsGroup.ScopeSpans().AppendEmpty()
	genaiScope.Scope().SetName("opentelemetry.instrumentation.openai_v2")
	genaiScope.Spans().AppendEmpty().SetName("chat gpt-5.2")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Empty(t, sink.all(), "the OpenHands normalizer owns this group")
}

func TestGenAINormalizerDropsUnmatchedScopesInClaimedGroups(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	appScope := rs.ScopeSpans().AppendEmpty()
	appScope.Scope().SetName("my-agent")
	appSpan := appScope.Spans().AppendEmpty()
	appSpan.SetName("run")
	genaiScope := rs.ScopeSpans().AppendEmpty()
	genaiScope.Scope().SetName("opentelemetry.instrumentation.openai_v2")
	genaiSpan := genaiScope.Spans().AppendEmpty()
	genaiSpan.SetName("chat glm-4.7")
	genaiSpan.Attributes().PutStr("gen_ai.operation.name", "chat")
	genaiSpan.Attributes().PutStr("gen_ai.request.model", "glm-4.7")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1)
	output := sink.all()[0].ResourceSpans().At(0)
	native := output.ScopeSpans().At(0).Spans()
	require.Equal(t, 1, native.Len(), "only the matched scope's spans survive")
	require.Equal(t, "chat glm-4.7", native.At(0).Name())
	for i := 0; i < output.ScopeSpans().Len(); i++ {
		spans := output.ScopeSpans().At(i).Spans()
		for j := 0; j < spans.Len(); j++ {
			require.NotEqual(t, "run", spans.At(j).Name(),
				"unmatched scopes in a claimed group must not reach canonical output")
		}
	}
	// The input is not mutated because Collector fan-out may send it elsewhere.
	require.Equal(t, "run", input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Name())
}

func TestGenAINormalizerNormalizesOpenAIV2LegacyChat(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "adhoc-agent")
	rs.Resource().Attributes().PutStr("service.version", "0.1.0")
	ss := rs.ScopeSpans().AppendEmpty()
	ss.Scope().SetName("opentelemetry.instrumentation.openai_v2")
	span := ss.Spans().AppendEmpty()
	span.SetName("chat glm-4.7")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutStr("gen_ai.system", "openai")
	span.Attributes().PutStr("gen_ai.request.model", "glm-4.7")
	span.Attributes().PutInt("gen_ai.usage.input_tokens", 12)
	span.Attributes().PutInt("gen_ai.usage.output_tokens", 34)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, "chat glm-4.7", out.Name())
	require.Equal(t, "openai", attrString(t, out, "gen_ai.provider.name"))
	_, hasSystem := out.Attributes().Get("gen_ai.system")
	require.False(t, hasSystem, "legacy gen_ai.system must not survive")
	require.Equal(t, "native", attrString(t, out, "coding_agent.source"))
	require.Equal(t, "opentelemetry.instrumentation.openai_v2",
		attrString(t, out, "coding_agent.source.scope"))
	require.Equal(t, "adhoc-agent", attrString(t, out, "coding_agent.client.name"))
	require.Equal(t, "0.1.0", attrString(t, out, "coding_agent.client.version"))
	// The input batch was not mutated by the provider mapping.
	inSpan := input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, "openai", attrString(t, inSpan, "gen_ai.system"))
}

func TestGenAINormalizerKeepsExperimentalProviderName(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "opentelemetry.util.genai.handler", "chat glm-4.7")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutStr("gen_ai.provider.name", "openai")
	span.Attributes().PutStr("gen_ai.request.model", "glm-4.7")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, "openai", attrString(t, out, "gen_ai.provider.name"))
}

func TestGenAINormalizerNormalizesStrandsTree(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	ss := rs.ScopeSpans().AppendEmpty()
	ss.Scope().SetName("strands.telemetry.tracer")

	agent := ss.Spans().AppendEmpty()
	agent.SetName("invoke_agent strands-e2e")
	agent.Attributes().PutStr("gen_ai.operation.name", "invoke_agent")
	agent.Attributes().PutStr("gen_ai.system", "strands-agents")
	agent.Attributes().PutStr("gen_ai.agent.name", "strands-e2e")

	cycle := ss.Spans().AppendEmpty()
	cycle.SetName("execute_event_loop_cycle")
	cycle.Attributes().PutStr("gen_ai.operation.name", "execute_event_loop_cycle")
	cycle.Attributes().PutStr("gen_ai.system", "strands-agents")

	chat := ss.Spans().AppendEmpty()
	chat.SetName("chat")
	chat.Attributes().PutStr("gen_ai.operation.name", "chat")
	chat.Attributes().PutStr("gen_ai.system", "strands-agents")
	chat.Attributes().PutStr("gen_ai.request.model", "glm-4.7")
	chat.Attributes().PutInt("gen_ai.usage.prompt_tokens", 10)
	chat.Attributes().PutInt("gen_ai.usage.completion_tokens", 20)
	chat.Attributes().PutInt("gen_ai.usage.input_tokens", 10)
	chat.Attributes().PutInt("gen_ai.usage.output_tokens", 20)
	chat.Attributes().PutInt("gen_ai.usage.total_tokens", 30)

	tool := ss.Spans().AppendEmpty()
	tool.SetName("execute_tool get_marker")
	tool.Attributes().PutStr("gen_ai.operation.name", "execute_tool")
	tool.Attributes().PutStr("gen_ai.system", "strands-agents")
	tool.Attributes().PutStr("gen_ai.tool.name", "get_marker")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans()

	require.Equal(t, "invoke_agent strands-e2e", out.At(0).Name())
	require.Equal(t, "strands-agents", attrString(t, out.At(0), "gen_ai.provider.name"))
	// Non-canonical operations keep their emitted names.
	require.Equal(t, "execute_event_loop_cycle", out.At(1).Name())
	// Bare Strands chat gains the model suffix.
	require.Equal(t, "chat glm-4.7", out.At(2).Name())
	// Legacy token keys are mapped/removed; current keys and totals survive.
	_, hasPrompt := out.At(2).Attributes().Get("gen_ai.usage.prompt_tokens")
	require.False(t, hasPrompt)
	_, hasCompletion := out.At(2).Attributes().Get("gen_ai.usage.completion_tokens")
	require.False(t, hasCompletion)
	require.Equal(t, int64(10), attrInt(t, out.At(2), "gen_ai.usage.input_tokens"))
	require.Equal(t, int64(20), attrInt(t, out.At(2), "gen_ai.usage.output_tokens"))
	require.Equal(t, int64(30), attrInt(t, out.At(2), "gen_ai.usage.total_tokens"))
	require.Equal(t, "execute_tool get_marker", out.At(3).Name())
}

func TestGenAINormalizerMapsLegacyTokensWhenCurrentAbsent(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "strands.telemetry.tracer", "chat")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutInt("gen_ai.usage.prompt_tokens", 7)
	span.Attributes().PutInt("gen_ai.usage.completion_tokens", 9)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, int64(7), attrInt(t, out, "gen_ai.usage.input_tokens"))
	require.Equal(t, int64(9), attrInt(t, out, "gen_ai.usage.output_tokens"))
	// Model attribute is absent, so the emitted name stays.
	require.Equal(t, "chat", out.Name())
}

// TestGenAINormalizerMapsStrandsTTFTOntoCanonicalKey pins the one-key-one-unit
// TTFT contract: Strands' legacy server key carries whole milliseconds and is
// remapped onto the canonical client key as fractional seconds.
func TestGenAINormalizerMapsStrandsTTFTOntoCanonicalKey(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "strands.telemetry.tracer", "chat glm-4.7")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutInt("gen_ai.server.time_to_first_token", 250)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	value, ok := out.Attributes().Get("gen_ai.response.time_to_first_chunk")
	require.True(t, ok, "the strands TTFT must land on the canonical key")
	require.Equal(t, pcommon.ValueTypeDouble, value.Type())
	require.InDelta(t, 0.25, value.Double(), 1e-9)
	_, exists := out.Attributes().Get("gen_ai.server.time_to_first_token")
	require.False(t, exists, "the legacy server key must not survive normalization")
}

// TestGenAINormalizerMapsCopilotChatTTFTOntoCanonicalKey pins the VS Code
// Copilot Chat spelling onto the same canonical key as Strands' legacy server
// key: the wire carries milliseconds, canonical stores fractional seconds.
func TestGenAINormalizerMapsCopilotChatTTFTOntoCanonicalKey(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "github.copilot", "chat gpt-5.2")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutInt("copilot_chat.time_to_first_token", 420)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	value, ok := out.Attributes().Get("gen_ai.response.time_to_first_chunk")
	require.True(t, ok, "the VS Code Copilot Chat TTFT must land on the canonical key")
	require.Equal(t, pcommon.ValueTypeDouble, value.Type())
	require.InDelta(t, 0.42, value.Double(), 1e-9)
	_, exists := out.Attributes().Get("copilot_chat.time_to_first_token")
	require.False(t, exists, "the legacy chat-namespace key must not survive normalization")
}

// TestGenAINormalizerCoercesLegacyTTFTValues pins the connector-wide coercion
// semantics on both legacy TTFT spellings: doubles truncate to milliseconds
// and numeric strings parse, so a producer that widens or stringifies the
// duration still maps instead of losing the measurement. The canonical key
// wins when present; a genuinely malformed value maps nothing.
func TestGenAINormalizerCoercesLegacyTTFTValues(t *testing.T) {
	for _, tc := range []struct {
		name      string
		scope     string
		legacyKey string
		put       func(attrs pcommon.Map)
		want      float64
		wantOK    bool
	}{
		{
			name:      "double milliseconds",
			scope:     "strands.telemetry.tracer",
			legacyKey: "gen_ai.server.time_to_first_token",
			put:       func(attrs pcommon.Map) { attrs.PutDouble("gen_ai.server.time_to_first_token", 250.7) },
			want:      0.25,
			wantOK:    true,
		},
		{
			name:      "numeric string milliseconds",
			scope:     "github.copilot",
			legacyKey: "copilot_chat.time_to_first_token",
			put:       func(attrs pcommon.Map) { attrs.PutStr("copilot_chat.time_to_first_token", "420") },
			want:      0.42,
			wantOK:    true,
		},
		{
			name:      "malformed string",
			scope:     "github.copilot",
			legacyKey: "copilot_chat.time_to_first_token",
			put:       func(attrs pcommon.Map) { attrs.PutStr("copilot_chat.time_to_first_token", "250ms") },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := ptrace.NewTraces()
			span := newGroup(input, tc.scope, "chat gpt-5.2")
			span.Attributes().PutStr("gen_ai.operation.name", "chat")
			tc.put(span.Attributes())

			sink := &traceSink{}
			require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
			out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
			_, exists := out.Attributes().Get(tc.legacyKey)
			require.False(t, exists, "the legacy key must not survive normalization")
			value, ok := out.Attributes().Get("gen_ai.response.time_to_first_chunk")
			if !tc.wantOK {
				require.False(t, ok, "a malformed duration maps nothing")
				return
			}
			require.True(t, ok)
			require.InDelta(t, tc.want, value.Double(), 1e-9)
		})
	}
}

// TestGenAINormalizerKeepsCanonicalTTFTOverLegacySpelling pins the dedupe: an
// emitter that already stamped the canonical key keeps its value, and the
// legacy spelling still drops.
func TestGenAINormalizerKeepsCanonicalTTFTOverLegacySpelling(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "github.copilot", "chat gpt-5.2")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutDouble("gen_ai.response.time_to_first_chunk", 1.5)
	span.Attributes().PutInt("copilot_chat.time_to_first_token", 420)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	value, ok := out.Attributes().Get("gen_ai.response.time_to_first_chunk")
	require.True(t, ok)
	require.InDelta(t, 1.5, value.Double(), 1e-9, "the canonical key wins over the legacy spelling")
	_, exists := out.Attributes().Get("copilot_chat.time_to_first_token")
	require.False(t, exists)
}

// TestGenAINormalizerMapsLegacyReasoningTokens pins VS Code Copilot Chat's
// legacy reasoning counter onto the current registry key when only the legacy
// spelling arrives, and the dedupe when both arrive.
func TestGenAINormalizerMapsLegacyReasoningTokens(t *testing.T) {
	for _, tc := range []struct {
		name          string
		withDotted    bool
		wantCanonical int64
	}{
		{name: "legacy only", wantCanonical: 25},
		{name: "dotted wins", withDotted: true, wantCanonical: 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := ptrace.NewTraces()
			span := newGroup(input, "github.copilot", "chat gpt-5.2")
			span.Attributes().PutStr("gen_ai.operation.name", "chat")
			span.Attributes().PutInt("gen_ai.usage.reasoning_tokens", 25)
			if tc.withDotted {
				span.Attributes().PutInt("gen_ai.usage.reasoning.output_tokens", 40)
			}

			sink := &traceSink{}
			require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
			out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
			require.Equal(t, tc.wantCanonical, attrInt(t, out, "gen_ai.usage.reasoning.output_tokens"))
			_, exists := out.Attributes().Get("gen_ai.usage.reasoning_tokens")
			require.False(t, exists, "the legacy reasoning counter must not survive normalization")
		})
	}
}

func TestGenAINormalizerRemapsStrandsUnderscoreUsageKeys(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "strands.telemetry.tracer", "chat glm-4.7")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutInt("gen_ai.usage.cache_read_input_tokens", 42)
	span.Attributes().PutInt("gen_ai.usage.cache_write_input_tokens", 7)
	// Unknown usage families are vendor keys and must not survive.
	span.Attributes().PutInt("gen_ai.usage.vendor_extras", 3)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Attributes()
	require.Equal(t, int64(42), attrInt(t, sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0),
		"gen_ai.usage.cache_read.input_tokens"))
	require.Equal(t, int64(7), attrInt(t, sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0),
		"gen_ai.usage.cache_write.input_tokens"))
	for _, key := range []string{
		"gen_ai.usage.cache_read_input_tokens",
		"gen_ai.usage.cache_write_input_tokens",
		"gen_ai.usage.vendor_extras",
	} {
		_, exists := out.Get(key)
		require.False(t, exists, "underscore/unknown usage key %q survived", key)
	}
}

// Strands releases before its _total_prompt_tokens helper send Bedrock's
// cache-exclusive inputTokens; totalTokens counting the cache on top is what
// identifies them. Later releases send the whole prompt, so input+output
// already equals the total.
func TestGenAINormalizerStrandsInputIncludesCache(t *testing.T) {
	for _, tc := range []struct {
		name               string
		input, total, want int64
		scope              string
	}{
		{"cache-exclusive input", 10, 165, 160, "strands.telemetry.tracer"},
		{"already inclusive", 160, 165, 160, "strands.telemetry.tracer"},
		{"other emitters are left alone", 10, 165, 10, "opentelemetry.instrumentation.openai_v2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := ptrace.NewTraces()
			span := newGroup(input, tc.scope, "chat glm-4.7")
			span.Attributes().PutStr("gen_ai.operation.name", "chat")
			span.Attributes().PutInt("gen_ai.usage.input_tokens", tc.input)
			span.Attributes().PutInt("gen_ai.usage.output_tokens", 5)
			span.Attributes().PutInt("gen_ai.usage.total_tokens", tc.total)
			span.Attributes().PutInt("gen_ai.usage.cache_read_input_tokens", 100)
			span.Attributes().PutInt("gen_ai.usage.cache_write_input_tokens", 50)

			sink := &traceSink{}
			require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
			out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
			require.Equal(t, tc.want, attrInt(t, out, "gen_ai.usage.input_tokens"))
		})
	}
}

// TestGenAINormalizerCoercesNonIntCacheCounters pins that underscore cache
// keys carrying doubles or numeric strings land on their dotted canonical
// counterparts instead of being deleted unmapped.
func TestGenAINormalizerCoercesNonIntCacheCounters(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "strands.telemetry.tracer", "chat glm-4.7")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutDouble("gen_ai.usage.cache_read_input_tokens", 42.0)
	span.Attributes().PutStr("gen_ai.usage.cache_write_input_tokens", "7")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, int64(42), attrInt(t, out, "gen_ai.usage.cache_read.input_tokens"))
	require.Equal(t, int64(7), attrInt(t, out, "gen_ai.usage.cache_write.input_tokens"))
	for _, key := range []string{
		"gen_ai.usage.cache_read_input_tokens",
		"gen_ai.usage.cache_write_input_tokens",
	} {
		_, exists := out.Attributes().Get(key)
		require.False(t, exists, "underscore usage key %q survived", key)
	}
}

func TestGenAINormalizerAddsNonIntCacheToInput(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "antigravity.otel", "chat gemini")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutStr("gen_ai.usage.input_tokens", "3")
	span.Attributes().PutDouble("gen_ai.usage.cache_read.input_tokens", 100)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, int64(103), attrInt(t, out, "gen_ai.usage.input_tokens"))
}

func TestGenAINormalizerKeepsDottedUsageOverUnderscoreVariant(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "strands.telemetry.tracer", "chat glm-4.7")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	span.Attributes().PutInt("gen_ai.usage.cache_read.input_tokens", 100)
	span.Attributes().PutInt("gen_ai.usage.cache_read_input_tokens", 42)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, int64(100), attrInt(t, out, "gen_ai.usage.cache_read.input_tokens"),
		"the dotted semconv key wins over the underscore variant")
	_, exists := out.Attributes().Get("gen_ai.usage.cache_read_input_tokens")
	require.False(t, exists)
}

// TestGenAINormalizerMapsCacheWriteRawForms pins both wire spellings of the
// cache-write counter onto the current registry key: the pre-rename
// cache_creation spelling (still emitted by upstream instrumentation) remaps,
// the current spelling passes through, and the current spelling wins when a
// span carries both.
func TestGenAINormalizerMapsCacheWriteRawForms(t *testing.T) {
	build := func(attrs map[string]int64) ptrace.Traces {
		input := ptrace.NewTraces()
		span := newGroup(input, "github.copilot", "invoke_agent copilot-cli")
		span.Attributes().PutStr("gen_ai.operation.name", "invoke_agent")
		for key, value := range attrs {
			span.Attributes().PutInt(key, value)
		}
		return input
	}
	normalizeOneSpan := func(t *testing.T, input ptrace.Traces) ptrace.Span {
		t.Helper()
		sink := &traceSink{}
		require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
		return sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	}

	remapped := normalizeOneSpan(t, build(map[string]int64{
		"gen_ai.usage.cache_creation.input_tokens": 10,
	}))
	require.Equal(t, int64(10), attrInt(t, remapped, "gen_ai.usage.cache_write.input_tokens"),
		"the pre-rename spelling must land on the current registry key")
	_, exists := remapped.Attributes().Get("gen_ai.usage.cache_creation.input_tokens")
	require.False(t, exists, "the pre-rename spelling must not survive normalization")

	passed := normalizeOneSpan(t, build(map[string]int64{
		"gen_ai.usage.cache_write.input_tokens": 10,
	}))
	require.Equal(t, int64(10), attrInt(t, passed, "gen_ai.usage.cache_write.input_tokens"),
		"the current spelling passes through onto the canonical key")

	both := normalizeOneSpan(t, build(map[string]int64{
		"gen_ai.usage.cache_creation.input_tokens": 10,
		"gen_ai.usage.cache_write.input_tokens":    12,
	}))
	require.Equal(t, int64(12), attrInt(t, both, "gen_ai.usage.cache_write.input_tokens"),
		"the current spelling wins over the pre-rename one")
}

func TestGenAINormalizerDropsVendorKeysAndKeepsReasoningTokens(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "github.copilot", "invoke_agent copilot-cli")
	span.Attributes().PutStr("gen_ai.operation.name", "invoke_agent")
	span.Attributes().PutStr("enduser.pseudo.id", "user-42")
	span.Attributes().PutDouble("github.copilot.cost", 0.15)
	span.Attributes().PutStr("github.copilot.turn_id", "turn-1")
	span.Attributes().PutStr("event_loop.cycle_id", "cycle-1")
	span.Attributes().PutInt("gen_ai.usage.reasoning.output_tokens", 25)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	for _, key := range []string{
		"enduser.pseudo.id",
		"github.copilot.cost",
		"github.copilot.turn_id",
		"event_loop.cycle_id",
	} {
		_, exists := out.Attributes().Get(key)
		require.False(t, exists, "vendor key %q must not reach canonical output", key)
	}
	require.Equal(t, int64(25), attrInt(t, out, "gen_ai.usage.reasoning.output_tokens"),
		"the reasoning-token key survives normalization")
	// enduser.pseudo.id is a vendor key on the wire, but its value is copied
	// onto the canonical coding_agent.user.id before the raw key is stripped.
	require.Equal(t, "user-42", attrString(t, out, "coding_agent.user.id"),
		"the raw enduser.pseudo.id value must be copied onto the canonical key before it is dropped")
}

// TestGenAINormalizerCapturesIdentity pins the capture_identity gate on
// coding_agent.user.id: the wire's enduser.pseudo.id is copied onto the
// canonical key only when the flag is on. The refreshed Copilot capture
// carries no enduser.pseudo.id (a BYOK CLI run stamps none), so the input here
// is synthetic.
func TestGenAINormalizerCapturesIdentity(t *testing.T) {
	build := func() ptrace.Traces {
		input := ptrace.NewTraces()
		span := newGroup(input, "github.copilot", "invoke_agent copilot-cli")
		span.Attributes().PutStr("gen_ai.operation.name", "invoke_agent")
		span.Attributes().PutStr("gen_ai.agent.name", "copilot-cli")
		span.Attributes().PutStr("enduser.pseudo.id", "user-42")
		return input
	}

	onSink := &traceSink{}
	require.NoError(t, New(onSink, true).ConsumeTraces(context.Background(), build()))
	require.Len(t, onSink.all(), 1)
	onRoot := onSink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, "invoke_agent copilot-cli", onRoot.Name())
	require.Equal(t, "user-42", attrString(t, onRoot, "coding_agent.user.id"))

	offSink := &traceSink{}
	require.NoError(t, New(offSink, false).ConsumeTraces(context.Background(), build()))
	require.Len(t, offSink.all(), 1)
	offRoot := offSink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	_, hasUser := offRoot.Attributes().Get("coding_agent.user.id")
	require.False(t, hasUser, "coding_agent.user.id must be gated behind captureIdentity")
}

func TestGenAINormalizerDropsSpansWithoutOperationName(t *testing.T) {
	input := ptrace.NewTraces()
	newGroup(input, "opentelemetry.instrumentation.openai_v2", "run")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Empty(t, sink.all(), "an unclassified group emits no canonical batch")
}

func TestGenAINormalizerDropsOnlySpansWithoutOperationName(t *testing.T) {
	input := ptrace.NewTraces()
	newGroup(input, "opentelemetry.util.genai.handler", "unclassified-only")
	rs := input.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "adhoc-agent")
	ss := rs.ScopeSpans().AppendEmpty()
	ss.Scope().SetName("opentelemetry.util.genai.handler")
	valid := ss.Spans().AppendEmpty()
	valid.SetName("chat")
	valid.Attributes().PutStr("gen_ai.operation.name", "chat")
	valid.Attributes().PutStr("gen_ai.request.model", "m")
	invalid := ss.Spans().AppendEmpty()
	invalid.SetName("application-work")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1)
	require.Equal(t, 1, sink.all()[0].ResourceSpans().Len())
	require.Equal(t, 1, sink.all()[0].ResourceSpans().At(0).ScopeSpans().Len())
	spans := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans()
	require.Equal(t, 1, spans.Len())
	require.Equal(t, "chat m", spans.At(0).Name())
	require.Equal(t, "native", attrString(t, spans.At(0), "coding_agent.source"))
}

func TestGenAINormalizerPassesThroughInvokeWorkflow(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "opentelemetry.util.genai.handler", "invoke_workflow my-flow")
	span.Attributes().PutStr("gen_ai.operation.name", "invoke_workflow")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, "invoke_workflow my-flow", out.Name(), "non-canonical operations keep their emitted names")
	require.Equal(t, "native", attrString(t, out, "coding_agent.source"))
	require.Equal(t, "opentelemetry.util.genai.handler",
		attrString(t, out, "coding_agent.source.scope"))
}

func attrString(t *testing.T, span ptrace.Span, key string) string {
	t.Helper()
	value, ok := span.Attributes().Get(key)
	require.True(t, ok, "attribute %q missing on span %q", key, span.Name())
	return value.Str()
}

func attrInt(t *testing.T, span ptrace.Span, key string) int64 {
	t.Helper()
	value, ok := span.Attributes().Get(key)
	require.True(t, ok, "attribute %q missing on span %q", key, span.Name())
	return value.Int()
}

// legacyContentAttributeKeys is the denylist the allowlist replaced, kept as
// a regression checklist: every key that once required manual denial — plus
// the older indexed prompt/completion layouts — must still fail to reach
// canonical output.
var legacyContentAttributeKeys = []string{
	"gen_ai.input.messages",
	"gen_ai.output.messages",
	"gen_ai.input.messages.ref",
	"gen_ai.output.messages.ref",
	"gen_ai.system_instructions",
	"system_prompt",
	"gen_ai.tool.call.arguments",
	"gen_ai.tool.call.result",
	"gen_ai.tool.definitions",
	"gen_ai.agent.tools",
	"gen_ai.user.message",
	"gen_ai.assistant.message",
	"gen_ai.system.message",
	"gen_ai.tool.message",
	"gen_ai.choice",
	"gen_ai.choice.message",
	"gen_ai.choice.tool.result",
	"gen_ai.prompt.0",
	"gen_ai.prompt.1",
	"gen_ai.completion.0",
	"gen_ai.completion.1.content",
}

func TestGenAINormalizerStripsContentAttributesAndEvents(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "strands.telemetry.tracer", "execute_tool get_marker")
	span.Attributes().PutStr("gen_ai.operation.name", "execute_tool")
	span.Attributes().PutStr("gen_ai.tool.name", "get_marker")
	for _, key := range legacyContentAttributeKeys {
		span.Attributes().PutStr(key, "SENSITIVE")
	}
	for _, name := range []string{
		"gen_ai.client.inference.operation.details",
		"gen_ai.user.message", "gen_ai.assistant.message",
		"gen_ai.system.message", "gen_ai.tool.message", "gen_ai.choice",
		"memory.query", "memory.content",
	} {
		event := span.Events().AppendEmpty()
		event.SetName(name)
		event.Attributes().PutStr("content", "SENSITIVE")
	}
	safeEvent := span.Events().AppendEmpty()
	safeEvent.SetName("gen_ai.tool.decision")
	// Unknown attributes on surviving events are stripped too.
	safeEvent.Attributes().PutStr("decision.rationale", "SENSITIVE")
	exceptionEvent := span.Events().AppendEmpty()
	exceptionEvent.SetName("exception")
	exceptionEvent.Attributes().PutStr("exception.type", "TimeoutError")
	exceptionEvent.Attributes().PutStr("exception.message", "SENSITIVE tool output")
	exceptionEvent.Attributes().PutStr("exception.stacktrace", "SENSITIVE tool output")
	span.Status().SetCode(ptrace.StatusCodeError)
	span.Status().SetMessage("SENSITIVE tool output")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	for _, key := range legacyContentAttributeKeys {
		_, exists := out.Attributes().Get(key)
		require.False(t, exists, "content attribute %q survived", key)
	}
	require.Equal(t, 2, out.Events().Len(), "only non-content events survive")
	require.Equal(t, "gen_ai.tool.decision", out.Events().At(0).Name())
	require.Equal(t, 0, out.Events().At(0).Attributes().Len(), "unknown event attributes are stripped")
	require.Equal(t, "exception", out.Events().At(1).Name())
	require.Equal(t, "TimeoutError",
		fixtureAttrString(t, out.Events().At(1).Attributes(), "exception.type"),
		"allowlisted event attributes survive")
	require.Equal(t, 1, out.Events().At(1).Attributes().Len(), "exception message and stacktrace are stripped")
	require.Equal(t, ptrace.StatusCodeError, out.Status().Code())
	require.Empty(t, out.Status().Message())
	// The input keeps its content: raw fidelity is the raw pipeline's job.
	require.Equal(t, 10, input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Events().Len())
}

func TestGenAINormalizerDropsUnmatchedScopesWithContent(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	appScope := rs.ScopeSpans().AppendEmpty()
	appScope.Scope().SetName("my-agent")
	appSpan := appScope.Spans().AppendEmpty()
	appSpan.SetName("run")
	appSpan.Attributes().PutStr("gen_ai.input.messages", "SENSITIVE")
	genaiScope := rs.ScopeSpans().AppendEmpty()
	genaiScope.Scope().SetName("opentelemetry.instrumentation.openai_v2")
	genaiSpan := genaiScope.Spans().AppendEmpty()
	genaiSpan.SetName("chat glm-4.7")
	genaiSpan.Attributes().PutStr("gen_ai.operation.name", "chat")
	genaiSpan.Attributes().PutStr("gen_ai.request.model", "glm-4.7")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	output := sink.all()[0].ResourceSpans().At(0)
	for i := 0; i < output.ScopeSpans().Len(); i++ {
		spans := output.ScopeSpans().At(i).Spans()
		for j := 0; j < spans.Len(); j++ {
			require.NotEqual(t, "run", spans.At(j).Name(),
				"unmatched scopes in a claimed group must not reach canonical output")
		}
	}
	// The input keeps its content: raw fidelity is the raw pipeline's job.
	inApp := input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, "run", inApp.Name())
	_, exists := inApp.Attributes().Get("gen_ai.input.messages")
	require.True(t, exists)
}

// loadFixtureLines reads a testdata file captured from a live e2e run. The
// collector's file exporter writes one OTLP JSON export per line; merge the
// batches the way a trace backend would.
func loadFixtureLines(t *testing.T, path string) ptrace.Traces {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	unmarshaler := &ptrace.JSONUnmarshaler{}
	merged := ptrace.NewTraces()
	for scanner.Scan() {
		batch, err := unmarshaler.UnmarshalTraces(scanner.Bytes())
		require.NoError(t, err)
		batch.ResourceSpans().MoveAndAppendTo(merged.ResourceSpans())
	}
	require.NoError(t, scanner.Err())
	return merged
}

func eachFixtureSpan(t *testing.T, traces ptrace.Traces, visit func(ptrace.Span)) {
	t.Helper()
	for i := 0; i < traces.ResourceSpans().Len(); i++ {
		rs := traces.ResourceSpans().At(i)
		for j := 0; j < rs.ScopeSpans().Len(); j++ {
			spans := rs.ScopeSpans().At(j).Spans()
			for k := 0; k < spans.Len(); k++ {
				visit(spans.At(k))
			}
		}
	}
}

// fixtureSpansWithContentEvidence reports whether any span holds a content
// event, proving a raw capture is a real stripping input rather than an
// already-clean batch.
func fixtureSpansWithContentEvidence(traces ptrace.Traces) bool {
	found := false
	for i := 0; i < traces.ResourceSpans().Len() && !found; i++ {
		spansList := traces.ResourceSpans().At(i).ScopeSpans()
		for j := 0; j < spansList.Len() && !found; j++ {
			spans := spansList.At(j).Spans()
			for k := 0; k < spans.Len(); k++ {
				events := spans.At(k).Events()
				for e := 0; e < events.Len(); e++ {
					if content.IsContentEvent(events.At(e).Name()) {
						found = true
						break
					}
				}
			}
		}
	}
	return found
}

// TestGenAINormalizerProcessesCapturedRawFixtures runs the normalizer over
// sanitized OTLP captures from the live openai-adhoc and strands e2e stacks,
// guarding the handcrafted fixtures against schema drift in the real emitters.
func TestGenAINormalizerProcessesCapturedRawFixtures(t *testing.T) {
	for _, fixture := range []struct {
		name string
		// Strands exports prompt/completion content as span events by
		// default; openai-v2 default mode sends content to log events, which
		// never enter this edge.
		expectContentEvidence bool
	}{
		{name: "openai-adhoc"},
		{name: "strands", expectContentEvidence: true},
		{name: "copilot-cli"},
		// Synthetic fixture generated by examples/antigravity-hook/agy_otel_hook.py
		// from a live agy 1.5.19 transcript shape (no live CI E2E stack).
		{name: "antigravity"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			input := loadFixtureLines(t, filepath.Join("testdata", fixture.name+"-raw.otlp.json"))
			require.NotZero(t, input.SpanCount())
			require.Equal(t, fixture.expectContentEvidence, fixtureSpansWithContentEvidence(input),
				"raw capture content evidence must match the emitter's default behavior")

			sink := &traceSink{}
			require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
			outputs := sink.all()
			require.NotEmpty(t, outputs, "the fixture's scopes must be claimed")

			normalizedChat := 0
			for _, output := range outputs {
				eachFixtureSpan(t, output, func(span ptrace.Span) {
					for _, key := range legacyContentAttributeKeys {
						_, exists := span.Attributes().Get(key)
						require.False(t, exists, "content attribute %q survived", key)
					}
					for e := 0; e < span.Events().Len(); e++ {
						require.False(t, content.IsContentEvent(span.Events().At(e).Name()),
							"content event %q survived", span.Events().At(e).Name())
					}
					if value, ok := span.Attributes().Get("coding_agent.source"); ok && value.Str() == "native" {
						_, hasScope := span.Attributes().Get("coding_agent.source.scope")
						require.True(t, hasScope, "provenance scope missing on %q", span.Name())
					}
				})
				eachFixtureSpan(t, output, func(span ptrace.Span) {
					if value, ok := span.Attributes().Get("gen_ai.operation.name"); ok && value.Str() == "chat" {
						if usage, ok := span.Attributes().Get("gen_ai.usage.input_tokens"); ok && usage.Int() > 0 {
							normalizedChat++
						}
					}
				})
			}
			require.Positive(t, normalizedChat, "no normalized chat span with token usage")

			// The input keeps its content events: the copy handed downstream
			// never mutates the captured batch.
			require.Equal(t, fixture.expectContentEvidence, fixtureSpansWithContentEvidence(input))
		})
	}
}

// TestCapturedCanonicalFixturesHoldNoContent checks the canonical captures
// from the same live runs: the stripping contract held end to end in production
// wiring, not only under the unit fixtures.
func TestCapturedCanonicalFixturesHoldNoContent(t *testing.T) {
	for _, fixture := range []struct{ name string }{
		{name: "openai-adhoc"},
		{name: "strands"},
		{name: "copilot-cli"},
		// Synthetic canonical fixture normalized from antigravity-raw.otlp.json
		// (no live CI E2E stack).
		{name: "antigravity"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			traces := loadFixtureLines(t, filepath.Join("testdata", fixture.name+"-canonical.otlp.json"))
			require.NotZero(t, traces.SpanCount())
			eachFixtureSpan(t, traces, func(span ptrace.Span) {
				for _, key := range legacyContentAttributeKeys {
					_, exists := span.Attributes().Get(key)
					require.False(t, exists, "content attribute %q in canonical capture", key)
				}
				for e := 0; e < span.Events().Len(); e++ {
					require.False(t, content.IsContentEvent(span.Events().At(e).Name()),
						"content event %q in canonical capture", span.Events().At(e).Name())
				}
			})
		})
	}
}

// TestAntigravityFixtureReplayMatchesCanonicalFixture replays the antigravity
// raw capture through the edge and compares the output byte-for-byte (modulo
// JSON formatting) against the committed canonical fixture. The comparison
// covers resource attributes, so it fails if the canonical fixture drifts —
// including if resource vcs.repository.name goes missing or
// process.working_directory sneaks back in.
func TestAntigravityFixtureReplayMatchesCanonicalFixture(t *testing.T) {
	input := loadFixtureLines(t, filepath.Join("testdata", "antigravity-raw.otlp.json"))
	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1, "the antigravity fixture is a single resource group")
	actual, err := (&ptrace.JSONMarshaler{}).MarshalTraces(sink.all()[0])
	require.NoError(t, err)
	expected, err := os.ReadFile(filepath.Join("testdata", "antigravity-canonical.otlp.json"))
	require.NoError(t, err)
	require.JSONEq(t, string(expected), string(actual))
	resource := sink.all()[0].ResourceSpans().At(0).Resource().Attributes()
	require.Equal(t, "demo", fixtureAttrString(t, resource, "vcs.repository.name"),
		"the canonical fixture must carry resource vcs.repository.name")
	_, hasCwd := resource.Get("process.working_directory")
	require.False(t, hasCwd, "process.working_directory must stay raw-only")
}

// TestGenAINormalizerClaimsCopilotChatFlavor pins the second Copilot surface:
// VS Code Copilot Chat exports the same github.copilot scope under
// service.name=copilot-chat, so the resource name becomes the client name. A
// BYOK CLI capture cannot carry this flavor, so the group is synthetic; the CLI
// capture in testdata covers everything else.
func TestGenAINormalizerClaimsCopilotChatFlavor(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "copilot-chat")
	rs.Resource().Attributes().PutStr("session.id", "vscode-window-7")
	ss := rs.ScopeSpans().AppendEmpty()
	ss.Scope().SetName("github.copilot")

	root := ss.Spans().AppendEmpty()
	root.SetName("invoke_agent")
	root.Attributes().PutStr("gen_ai.operation.name", "invoke_agent")
	root.Attributes().PutStr("gen_ai.agent.name", "copilotcli")
	root.Attributes().PutInt("gen_ai.usage.reasoning.output_tokens", 25)
	root.Attributes().PutStr("github.copilot.git.repository", "https://github.com/acme/widgets")
	root.Attributes().PutStr("copilot_chat.repo.remote_url", "https://github.com/acme/widgets")
	root.Events().AppendEmpty().SetName("github.copilot.user.message")
	root.Events().AppendEmpty().SetName("github.copilot.session.shutdown")

	hook := ss.Spans().AppendEmpty()
	hook.SetName("execute_hook PreToolUse")
	hook.Attributes().PutStr("gen_ai.operation.name", "execute_hook")
	hook.Attributes().PutStr("github.copilot.hook.decision", "pass")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1)
	spans := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans()

	require.Equal(t, "invoke_agent copilotcli", spans.At(0).Name(),
		"VS Code flavor renames by its own agent name")
	require.Equal(t, "copilot-chat", attrString(t, spans.At(0), "coding_agent.client.name"))
	require.Equal(t, int64(25), attrInt(t, spans.At(0), "gen_ai.usage.reasoning.output_tokens"),
		"the reasoning-token key passes through unmapped")
	// Canonical output is an allowlist: repository URLs identify infrastructure
	// rather than carry operational signal, so both the current and the legacy
	// namespace keys fail closed.
	_, hasRepoURL := spans.At(0).Attributes().Get("github.copilot.git.repository")
	require.False(t, hasRepoURL, "repository URL must not reach canonical output")
	_, hasLegacyRepoURL := spans.At(0).Attributes().Get("copilot_chat.repo.remote_url")
	require.False(t, hasLegacyRepoURL, "legacy namespace must not ride along into canonical output")
	// Lifecycle span events keep their names; only their attributes are stripped.
	events := spans.At(0).Events()
	require.Equal(t, 2, events.Len())
	require.Equal(t, "github.copilot.user.message", events.At(0).Name())
	require.Equal(t, "github.copilot.session.shutdown", events.At(1).Name())

	// Operations outside the rename table keep their wire names.
	require.Equal(t, "execute_hook PreToolUse", spans.At(1).Name())
	_, hasHookDecision := spans.At(1).Attributes().Get("github.copilot.hook.decision")
	require.False(t, hasHookDecision, "vendor hook decision must not reach canonical output")
}

func TestGenAINormalizerSkipsPiGroups(t *testing.T) {
	input := ptrace.NewTraces()
	// Pi group: the Pi normalizer owns it even when a GenAI scope is
	// present; claiming here would emit the group twice.
	piGroup := input.ResourceSpans().AppendEmpty()
	piScope := piGroup.ScopeSpans().AppendEmpty()
	piScope.Scope().SetName("@amaster.ai/pi-telemetry")
	piScope.Spans().AppendEmpty().SetName("chat-turn")
	genaiScope := piGroup.ScopeSpans().AppendEmpty()
	genaiScope.Scope().SetName("strands.telemetry.tracer")
	genaiScope.Spans().AppendEmpty().SetName("chat glm-4.7")
	// Pi also claims groups by resource attribute; the marker alone defers
	// the whole group.
	sdkGroup := input.ResourceSpans().AppendEmpty()
	sdkGroup.Resource().Attributes().PutStr("telemetry.sdk.name", "@amaster.ai/pi-telemetry")
	openaiScope := sdkGroup.ScopeSpans().AppendEmpty()
	openaiScope.Scope().SetName("opentelemetry.instrumentation.openai_v2")
	openaiScope.Spans().AppendEmpty().SetName("chat gpt-5.2")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Empty(t, sink.all(), "the Pi normalizer owns these groups")
}

func TestConsumeTracesFiltersResourceAttributes(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "strands-agent")
	rs.Resource().Attributes().PutStr("service.version", "1.0.0")
	rs.Resource().Attributes().PutStr("vendor.thing", "x")
	ss := rs.ScopeSpans().AppendEmpty()
	ss.Scope().SetName("strands.telemetry.tracer")
	span := ss.Spans().AppendEmpty()
	span.SetName("chat")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	attrs := sink.all()[0].ResourceSpans().At(0).Resource().Attributes()
	for _, key := range []string{"service.name", "service.version"} {
		value, ok := attrs.Get(key)
		require.True(t, ok, "canonical resource key %s must survive", key)
		require.NotEmpty(t, value.Str())
	}
	_, hasVendor := attrs.Get("vendor.thing")
	require.False(t, hasVendor, "vendor resource keys must not reach canonical output")
}

// TestGenAINormalizerDropsCopilotCost pins that github.copilot.cost, a
// per-request billing multiplier and not money, never fills the USD key
// coding_agent.usage.cost. The input is synthetic.
func TestGenAINormalizerDropsCopilotCost(t *testing.T) {
	input := ptrace.NewTraces()
	chat := newGroup(input, "github.copilot", "chat")
	chat.Attributes().PutStr("gen_ai.operation.name", "chat")
	chat.Attributes().PutDouble("github.copilot.cost", 1)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	out := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	for _, key := range []string{"coding_agent.usage.cost", "github.copilot.cost"} {
		_, ok := out.Attributes().Get(key)
		require.False(t, ok, "%q must not reach canonical output", key)
	}
}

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
	// vcs.repository.name survives the canonical resource filter regardless of
	// captureIdentity. Other raw VCS resource attrs and process.working_directory
	// stay raw-only (covered by the fixture replay and canonical filter tests).
	require.Equal(t, "otel-agent-trace-connector",
		fixtureAttrString(t, outRS.Resource().Attributes(), "vcs.repository.name"))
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
	require.Equal(t, int64(25585), attrInt(t, chatOut, "gen_ai.usage.input_tokens"))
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

// Keys mirror an offline probe of genai-openai 1.4b0 against a mock server
// (2026-12-25); the span itself is hand-built, not a capture.
func TestGenAINormalizerClaimsRenamedOpenAIScope(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "opentelemetry.instrumentation.genai.openai", "chat m")
	attrs := span.Attributes()
	attrs.PutStr("gen_ai.operation.name", "chat")
	attrs.PutStr("gen_ai.request.model", "m")
	attrs.PutStr("gen_ai.request.service_tier", "auto")
	attrs.PutStr("gen_ai.response.service_tier", "default")
	attrs.PutStr("openai.response.system_fingerprint", "fp")
	attrs.PutInt("gen_ai.usage.cache_write.input_tokens", 3)
	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1)
	got := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Attributes().AsRaw()
	require.Equal(t, "default", got["coding_agent.request.service_tier"])
	require.Equal(t, int64(3), got["gen_ai.usage.cache_write.input_tokens"])
	require.NotContains(t, got, "gen_ai.request.service_tier")
	require.NotContains(t, got, "gen_ai.response.service_tier")
	require.NotContains(t, got, "openai.response.system_fingerprint")
}

// The sibling packages' scope names extend the openai one, so it is claimed
// exactly rather than as a prefix.
func TestGenAINormalizerIgnoresSiblingOpenAIScopes(t *testing.T) {
	input := ptrace.NewTraces()
	span := newGroup(input, "opentelemetry.instrumentation.genai.openai_agents", "chat m")
	span.Attributes().PutStr("gen_ai.operation.name", "chat")
	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Empty(t, sink.all())
}
