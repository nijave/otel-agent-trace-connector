package claude

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"

	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/canonical"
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

func TestClaudeTraceNormalizerPreservesTreeAndAddsCanonicalSemantics(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "claude-code")
	rs.Resource().Attributes().PutStr("service.version", "2.3.4")
	rs.Resource().Attributes().PutStr("session.id", "session-1")
	spans := rs.ScopeSpans().AppendEmpty().Spans()
	traceID := pcommon.TraceID{1}
	rootID := pcommon.SpanID{2}
	root := spans.AppendEmpty()
	root.SetName("claude_code.interaction")
	root.SetTraceID(traceID)
	root.SetSpanID(rootID)
	llm := spans.AppendEmpty()
	llm.SetName("claude_code.llm_request")
	llm.SetTraceID(traceID)
	llm.SetSpanID(pcommon.SpanID{3})
	llm.SetParentSpanID(rootID)
	llm.Attributes().PutStr("model", "claude-test")
	tool := spans.AppendEmpty()
	tool.SetName("claude_code.tool")
	tool.SetTraceID(traceID)
	tool.SetSpanID(pcommon.SpanID{4})
	tool.SetParentSpanID(rootID)
	tool.Attributes().PutStr("tool_name", "Bash")

	sink := &traceSink{}
	normalizer := New(sink, true)
	require.NoError(t, normalizer.ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1)
	output := sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans()
	normalizedRoot := findSpan(t, output, "invoke_agent claude_code")
	normalizedLLM := findSpan(t, output, "chat claude-test")
	normalizedTool := findSpan(t, output, "execute_tool Bash")
	require.Equal(t, traceID, normalizedRoot.TraceID())
	require.Equal(t, rootID, normalizedLLM.ParentSpanID())
	require.Equal(t, rootID, normalizedTool.ParentSpanID())
	require.Equal(t, "session-1", attrString(t, normalizedRoot, "gen_ai.conversation.id"))
	require.Equal(t, "anthropic", attrString(t, normalizedLLM, "gen_ai.provider.name"))
	require.Equal(t, "claude_code", attrString(t, normalizedTool, "coding_agent.client.name"))
	require.Equal(t, "2.3.4", attrString(t, normalizedRoot, "coding_agent.client.version"))
	// The input is not mutated because Collector fan-out may send it elsewhere.
	require.Equal(t, "claude_code.interaction", input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Name())
}

// TestClaudeTraceNormalizerAgainstRealCapture pins the normalizer to a real
// Claude Code 2.1.304 run (claude-haiku-5-5 via OpenCode Go, API-key auth)
// captured by the e2e harness. Unlike the hand-built input above, this guards
// against upstream schema drift: if a future Claude Code release renames its
// native spans or attributes, this test fails and tells us to update the
// normalizer. The capture is split across several OTLP batches (one per span
// flush, interaction root last), so feeding each batch separately also exercises
// the stateless, order-independent path.
func TestClaudeTraceNormalizerAgainstRealCapture(t *testing.T) {
	all := normalizeFixture(t)
	root := findSpan(t, all, "invoke_agent claude_code")
	require.Equal(t, pcommon.SpanID{}, root.ParentSpanID(), "interaction root must stay a root")
	require.Equal(t, "invoke_agent", attrString(t, root, "gen_ai.operation.name"))
	require.NotEmpty(t, attrString(t, root, "gen_ai.conversation.id"))
	require.Equal(t, "anthropic", attrString(t, root, "gen_ai.provider.name"))
	require.Equal(t, "native", attrString(t, root, "coding_agent.source"))
	require.Equal(t, "2.1.304", attrString(t, root, "coding_agent.client.version"))
	// The prompt is redacted at the source and dropped from canonical output
	// entirely: raw leftovers never survive the strip.
	_, exists := root.Attributes().Get("user_prompt")
	require.False(t, exists, "raw user_prompt must not reach canonical output")
	for _, raw := range []string{"session.id", "user.id", "terminal.type", "span.type", "interaction.sequence", "interaction.duration_ms"} {
		_, exists := root.Attributes().Get(raw)
		require.False(t, exists, "raw %s must not reach canonical output", raw)
	}

	chat := findSpan(t, all, "chat claude-haiku-5-5")
	require.Equal(t, root.SpanID(), chat.ParentSpanID())
	require.Equal(t, "chat", attrString(t, chat, "gen_ai.operation.name"))
	require.Equal(t, "claude-haiku-5-5", attrString(t, chat, "gen_ai.request.model"))
	// Totals span both llm_request spans in the capture.
	usage := map[string]int64{
		"gen_ai.usage.input_tokens":             2000, // 6 uncached + 947 read + 1047 written
		"gen_ai.usage.output_tokens":            87,
		"gen_ai.usage.cache_read.input_tokens":  947,
		"gen_ai.usage.cache_write.input_tokens": 1047,
	}
	for key, want := range usage {
		total := int64(0)
		for i := 0; i < all.Len(); i++ {
			if value, ok := all.At(i).Attributes().Get(key); ok {
				total += value.Int()
			}
		}
		require.Equal(t, want, total, "%s must be remapped onto every chat span", key)
	}
	// Batches can arrive in any order, so latency/reason assertions collect
	// across every chat span instead of pinning one.
	var ttfts []float64
	finishReasons := map[string]bool{}
	for i := 0; i < all.Len(); i++ {
		span := all.At(i)
		if value, ok := span.Attributes().Get("gen_ai.response.time_to_first_chunk"); ok {
			ttfts = append(ttfts, value.Double())
		}
		if value, ok := span.Attributes().Get("gen_ai.response.finish_reasons"); ok {
			for j := 0; j < value.Slice().Len(); j++ {
				finishReasons[value.Slice().At(j).Str()] = true
			}
		}
	}
	require.ElementsMatch(t, []float64{0.784, 1.137}, ttfts)
	require.True(t, finishReasons["end_turn"] && finishReasons["tool_use"], "stop reasons must be remapped: %v", finishReasons)
	// Every llm_request span in the capture reports attempt 1; the 1-based
	// attempt number maps onto coding_agent.request.attempt.
	for i := 0; i < all.Len(); i++ {
		if strings.HasPrefix(all.At(i).Name(), "chat ") {
			attempt, ok := all.At(i).Attributes().Get("coding_agent.request.attempt")
			require.True(t, ok, "chat span must carry coding_agent.request.attempt")
			require.Equal(t, int64(1), attempt.Int())
		}
	}
	for _, raw := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "cache_creation_tokens",
		"ttft_ms", "stop_reason", "model", "duration_ms", "speed", "llm_request.context", "attempt",
		"success", "gen_ai.system"} {
		_, exists := chat.Attributes().Get(raw)
		require.False(t, exists, "raw %s must not reach canonical output", raw)
	}

	tool := findSpan(t, all, "execute_tool Bash")
	require.Equal(t, root.SpanID(), tool.ParentSpanID())
	require.Equal(t, "execute_tool", attrString(t, tool, "gen_ai.operation.name"))
	require.Equal(t, "Bash", attrString(t, tool, "gen_ai.tool.name"))
	assertRequiredKeys(t, tool)

	execution := findSpan(t, all, "claude_code.tool.execution")
	require.Equal(t, "execute_tool", attrString(t, execution, "gen_ai.operation.name"))
	assertRequiredKeys(t, execution)
	blocked := findSpan(t, all, "claude_code.tool.blocked_on_user")
	assertRequiredKeys(t, blocked)
}

// TestClaudeTraceNormalizerMapsEffortToReasoningLevel pins the effort rename:
// Claude Code carries the selected reasoning effort as a raw `effort` string and
// canonical output stores it verbatim as gen_ai.request.reasoning.level. The wire
// omits `effort` for models without a reasoning-effort selection, and canonical
// output then carries no reasoning level at all rather than a guessed one.
func TestClaudeTraceNormalizerMapsEffortToReasoningLevel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		effort string
		want   string
	}{
		{name: "medium effort", effort: "medium", want: "medium"},
		{name: "low effort", effort: "low", want: "low"},
		{name: "empty effort", effort: "", want: ""},
		{name: "absent effort", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := ptrace.NewTraces()
			spans := input.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans()
			spans.AppendEmpty().SetName("claude_code.interaction")
			llm := spans.AppendEmpty()
			llm.SetName("claude_code.llm_request")
			llm.Attributes().PutStr("model", "claude-test")
			if tc.effort != "" {
				llm.Attributes().PutStr("effort", tc.effort)
			}

			sink := &traceSink{}
			require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
			chat := findSpan(t, reassemble(sink), "chat claude-test")
			if tc.want == "" {
				_, exists := chat.Attributes().Get("gen_ai.request.reasoning.level")
				require.False(t, exists, "no effort on the wire means no reasoning level on canonical output")
				return
			}
			require.Equal(t, tc.want, attrString(t, chat, "gen_ai.request.reasoning.level"))
		})
	}
}

// TestClaudeTraceNormalizerMapsAttempt pins the retry-attempt mapping on the
// traces edge: Claude Code reports each request's 1-based attempt number as
// `attempt`, and canonical output carries it as coding_agent.request.attempt.
// Int, double (truncate), and numeric-string values map; anything else —
// including an unparsable string — stays absent, as does an llm_request
// without the key.
func TestClaudeTraceNormalizerMapsAttempt(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(pcommon.Map)
		want int64
	}{
		{name: "int", set: func(a pcommon.Map) { a.PutInt("attempt", 2) }, want: 2},
		{name: "double truncates", set: func(a pcommon.Map) { a.PutDouble("attempt", 3.9) }, want: 3},
		{name: "numeric string", set: func(a pcommon.Map) { a.PutStr("attempt", "4") }, want: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chat := normalizeAttemptInput(t, tc.set)
			value, ok := chat.Attributes().Get("coding_agent.request.attempt")
			require.True(t, ok)
			require.Equal(t, tc.want, value.Int())
		})
	}
	for _, tc := range []struct {
		name string
		set  func(pcommon.Map)
	}{
		{name: "unparsable string", set: func(a pcommon.Map) { a.PutStr("attempt", "second") }},
		{name: "absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chat := normalizeAttemptInput(t, tc.set)
			_, exists := chat.Attributes().Get("coding_agent.request.attempt")
			require.False(t, exists, "unparsable or absent attempt must stay out of canonical output")
		})
	}
}

// normalizeAttemptInput runs one llm_request span carrying the given attrs
// through the traces edge and returns its canonical chat span.
func normalizeAttemptInput(t *testing.T, set func(pcommon.Map)) ptrace.Span {
	t.Helper()
	input := ptrace.NewTraces()
	spans := input.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans()
	spans.AppendEmpty().SetName("claude_code.interaction")
	llm := spans.AppendEmpty()
	llm.SetName("claude_code.llm_request")
	llm.Attributes().PutStr("model", "claude-test")
	if set != nil {
		set(llm.Attributes())
	}
	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	return findSpan(t, reassemble(sink), "chat claude-test")
}

// TestClaudeCaptureNewerKeysMapOrDrop walks every attribute Claude Code 2.1.304
// added relative to the previous capture and pins its fate: it either lands on its
// canonical key or the strip drops it. Raw leftovers cannot survive the allowlist
// at all, so this test proves the new keys are accounted for deliberately rather
// than passing silently through the vocabulary.
func TestClaudeCaptureNewerKeysMapOrDrop(t *testing.T) {
	all := normalizeFixture(t)

	// effort is the one new raw key with a canonical counterpart, and every
	// llm_request span in this capture selected the same effort.
	for i := 0; i < all.Len(); i++ {
		if strings.HasPrefix(all.At(i).Name(), "chat ") {
			require.Equal(t, "medium", attrString(t, all.At(i), "gen_ai.request.reasoning.level"))
		}
	}

	// Claude Code now emits these canonical keys itself. They reach output
	// natively, so a chat span keeps its conversation id even though the
	// interaction root lands in a later batch.
	sessionID := "c5e992ba-9688-47dd-96a9-0ec52b58c92e"
	for _, span := range []ptrace.Span{
		findSpan(t, all, "invoke_agent claude_code"),
		findSpan(t, all, "chat claude-haiku-5-5"),
		findSpan(t, all, "execute_tool Bash"),
		findSpan(t, all, "claude_code.tool.execution"),
		findSpan(t, all, "claude_code.tool.blocked_on_user"),
	} {
		require.Equal(t, sessionID, attrString(t, span, "gen_ai.conversation.id"))
		require.Equal(t, "anthropic", attrString(t, span, "gen_ai.provider.name"))
	}
	tool := findSpan(t, all, "execute_tool Bash")
	require.Equal(t, "execute_tool", attrString(t, tool, "gen_ai.operation.name"))
	require.Equal(t, "Bash", attrString(t, tool, "gen_ai.tool.name"))

	// Everything else the newer wire adds stays raw and is stripped. effort is
	// in this list too: its canonical counterpart must be the only surviving
	// spelling of the value.
	raw := []string{"effort", "first_content_ms", "query_source_safe", "parent.source",
		"queued_sends", "bash_argv0", "bash_command_class", "tool_name_safe"}
	for i := 0; i < all.Len(); i++ {
		span := all.At(i)
		for _, key := range raw {
			_, exists := span.Attributes().Get(key)
			require.False(t, exists, "raw %s must not reach canonical output (span %q)", key, span.Name())
		}
	}
}

// TestClaudeNativeCanonicalKeysCannotConflict pins precedence where Claude Code
// emits a canonical key that this edge also writes. Wire-carried data wins over
// the edge's fallback derivation (conversation id, tool name), while the
// connector-written provenance keys win outright: a claimed group is Claude Code
// by definition, so provider and operation come from the edge, not the wire.
func TestClaudeNativeCanonicalKeysCannotConflict(t *testing.T) {
	input := ptrace.NewTraces()
	spans := input.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans()
	root := spans.AppendEmpty()
	root.SetName("claude_code.interaction")
	root.Attributes().PutStr("gen_ai.conversation.id", "native-conversation")
	root.Attributes().PutStr("session.id", "session-1")
	root.Attributes().PutStr("gen_ai.provider.name", "not-anthropic")
	root.Attributes().PutStr("gen_ai.operation.name", "not-invoke-agent")
	llm := spans.AppendEmpty()
	llm.SetName("claude_code.llm_request")
	llm.Attributes().PutStr("model", "claude-test")
	llm.Attributes().PutStr("gen_ai.conversation.id", "native-conversation")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	all := reassemble(sink)
	rootOut := findSpan(t, all, "invoke_agent claude_code")
	require.Equal(t, "native-conversation", attrString(t, rootOut, "gen_ai.conversation.id"),
		"a native conversation id beats the session.id fallback")
	require.Equal(t, "invoke_agent", attrString(t, rootOut, "gen_ai.operation.name"))
	require.Equal(t, "anthropic", attrString(t, rootOut, "gen_ai.provider.name"))
	// The llm_request span keeps its own native conversation id: the edge never
	// derives one for chat spans.
	require.Equal(t, "native-conversation", attrString(t, findSpan(t, all, "chat claude-test"), "gen_ai.conversation.id"))
}

// TestRemapUsageInputIncludesCacheOnce pins input_tokens as the whole prompt,
// whether or not the wire's own gen_ai count already includes the cache.
func TestRemapUsageInputIncludesCacheOnce(t *testing.T) {
	for name, native := range map[string]bool{"2.1.331 and later": true, "older": false} {
		t.Run(name, func(t *testing.T) {
			attrs := pcommon.NewMap()
			attrs.PutInt("input_tokens", 3)
			attrs.PutInt("cache_read_tokens", 100)
			attrs.PutInt("cache_creation_tokens", 50)
			if native {
				attrs.PutInt("gen_ai.usage.input_tokens", 153)
			}
			remapUsage(attrs)
			got, ok := attrs.Get("gen_ai.usage.input_tokens")
			require.True(t, ok)
			require.Equal(t, int64(153), got.Int())
		})
	}

	nativeOnly := pcommon.NewMap()
	nativeOnly.PutInt("gen_ai.usage.input_tokens", 153)
	nativeOnly.PutInt("gen_ai.usage.cache_read.input_tokens", 100)
	remapUsage(nativeOnly)
	got, _ := nativeOnly.Get("gen_ai.usage.input_tokens")
	require.Equal(t, int64(153), got.Int(), "a native value alone is already inclusive")
}

// TestRemapUsageConvertsTTFTToSeconds pins the canonical TTFT unit: the wire
// carries integer milliseconds and canonical output stores fractional seconds.
// The numbers are the attributes Claude Code 2.1.358 put on an llm_request span
// against a mock Messages API: its native gen_ai.usage.input_tokens already
// includes the cache counters, its own input_tokens does not.
func TestRemapUsageConvertsTTFTToSeconds(t *testing.T) {
	attrs := pcommon.NewMap()
	attrs.PutInt("ttft_ms", 250)
	remapUsage(attrs)
	value, ok := attrs.Get(ttftCanonicalKey)
	require.True(t, ok)
	require.Equal(t, pcommon.ValueTypeDouble, value.Type())
	require.InDelta(t, 0.25, value.Double(), 1e-9)
}

// TestClaudeTraceNormalizerKeepsSubToolOnlyBatch covers an export carrying only tool
// sub-spans. Claude Code exports a span when it ends, so a child can land in a batch
// holding none of its ancestors; recognizing just the three renamed span types
// dropped that whole batch and silently deleted those spans from the trace.
func TestClaudeTraceNormalizerKeepsSubToolOnlyBatch(t *testing.T) {
	input := ptrace.NewTraces()
	spans := input.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans()
	execution := spans.AppendEmpty()
	execution.SetName("claude_code.tool.execution")
	execution.SetParentSpanID(pcommon.SpanID{4})
	spans.AppendEmpty().SetName("claude_code.tool.blocked_on_user")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	all := reassemble(sink)
	require.Equal(t, 2, all.Len(), "sub-tool spans must survive a batch of their own")
	// Sub-spans are not renamed but still carry the required canonical keys.
	outExecution := findSpan(t, all, "claude_code.tool.execution")
	require.Equal(t, pcommon.SpanID{4}, outExecution.ParentSpanID())
	assertRequiredKeys(t, outExecution)
	blockedOut := findSpan(t, all, "claude_code.tool.blocked_on_user")
	assertRequiredKeys(t, blockedOut)
}

// TestClaudeTraceNormalizerDropsNonNativeSiblingsInClaimedGroups covers a
// claimed group that also carries a sibling instrumentation scope: only
// claude_code.* spans are native, so sibling spans are dropped from canonical
// output while the input keeps them untouched.
func TestClaudeTraceNormalizerDropsNonNativeSiblingsInClaimedGroups(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	nativeScope := rs.ScopeSpans().AppendEmpty()
	nativeScope.Spans().AppendEmpty().SetName("claude_code.interaction")

	siblingScope := rs.ScopeSpans().AppendEmpty()
	siblingScope.Scope().SetName("opentelemetry.instrumentation.openai_v2")
	sibling := siblingScope.Spans().AppendEmpty()
	sibling.SetName("plugin.chat")
	sibling.Attributes().PutStr("gen_ai.input.messages", "SENSITIVE")
	sibling.Events().AppendEmpty().SetName("gen_ai.choice")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	all := reassemble(sink)
	findSpan(t, all, "invoke_agent claude_code")
	for i := 0; i < all.Len(); i++ {
		require.NotEqual(t, "plugin.chat", all.At(i).Name(),
			"non-native sibling spans must not reach canonical output")
	}
	// The input keeps the sibling span and its content: raw fidelity is the
	// raw pipeline's job.
	inSibling := input.ResourceSpans().At(0).ScopeSpans().At(1).Spans().At(0)
	require.Equal(t, "plugin.chat", inSibling.Name())
	require.Equal(t, "SENSITIVE", attrString(t, inSibling, "gen_ai.input.messages"))
}

// TestClaudeTraceNormalizerDropsLLMRequestWhenChatsComeFromLogs pins the
// claude_code.chat_source: logs suppression: claude_code.llm_request spans produce
// no canonical span while their interaction and tool siblings keep today's
// behavior.
func TestClaudeTraceNormalizerDropsLLMRequestWhenChatsComeFromLogs(t *testing.T) {
	input := ptrace.NewTraces()
	spans := input.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans()
	interaction := spans.AppendEmpty()
	interaction.SetName("claude_code.interaction")
	interaction.SetSpanID(pcommon.SpanID{1})
	llm := spans.AppendEmpty()
	llm.SetName("claude_code.llm_request")
	llm.SetSpanID(pcommon.SpanID{2})
	llm.SetParentSpanID(pcommon.SpanID{1})
	llm.Attributes().PutStr("model", "claude-sonnet-4-5")
	tool := spans.AppendEmpty()
	tool.SetName("claude_code.tool")
	tool.SetSpanID(pcommon.SpanID{3})
	tool.SetParentSpanID(pcommon.SpanID{1})

	sink := &traceSink{}
	require.NoError(t, NewWithChatSource(sink, true, true).ConsumeTraces(context.Background(), input))
	all := reassemble(sink)
	findSpan(t, all, "invoke_agent claude_code")
	findSpan(t, all, "execute_tool")
	for i := 0; i < all.Len(); i++ {
		require.NotEqual(t, "chat claude-sonnet-4-5", all.At(i).Name(),
			"llm_request must drop from canonical output when chats come from logs")
	}
	// The input keeps the suppressed span: raw fidelity is the raw pipeline's job.
	require.Equal(t, "claude_code.llm_request",
		input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(1).Name())
}

func TestClaudeTraceNormalizerFiltersOtherProviders(t *testing.T) {
	input := ptrace.NewTraces()
	input.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans().AppendEmpty().SetName("codex.internal")
	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Empty(t, sink.all())
}

func findSpan(t *testing.T, spans ptrace.SpanSlice, name string) ptrace.Span {
	t.Helper()
	for i := 0; i < spans.Len(); i++ {
		if spans.At(i).Name() == name {
			return spans.At(i)
		}
	}
	require.FailNow(t, "span not found", name)
	return ptrace.Span{}
}

// normalizeFixture replays every committed capture batch through the edge and
// flattens the output, the way a trace backend stitches a trace back together
// from separate exports.
func normalizeFixture(t *testing.T) ptrace.SpanSlice {
	t.Helper()
	data, err := os.ReadFile("testdata/claude-native-traces.json")
	require.NoError(t, err)
	unmarshaler := &ptrace.JSONUnmarshaler{}
	sink := &traceSink{}
	normalizer := New(sink, true)
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		batch, err := unmarshaler.UnmarshalTraces(line)
		require.NoError(t, err)
		require.NoError(t, normalizer.ConsumeTraces(context.Background(), batch))
	}
	return reassemble(sink)
}

// reassemble flattens every span the sink received into one slice, the way a trace
// backend stitches a trace back together from separate exports.
func reassemble(sink *traceSink) ptrace.SpanSlice {
	all := ptrace.NewSpanSlice()
	for _, traces := range sink.all() {
		for i := 0; i < traces.ResourceSpans().Len(); i++ {
			rs := traces.ResourceSpans().At(i)
			for j := 0; j < rs.ScopeSpans().Len(); j++ {
				spans := rs.ScopeSpans().At(j).Spans()
				for k := 0; k < spans.Len(); k++ {
					spans.At(k).CopyTo(all.AppendEmpty())
				}
			}
		}
	}
	return all
}

func attrString(t *testing.T, span ptrace.Span, key string) string {
	t.Helper()
	value, ok := span.Attributes().Get(key)
	require.True(t, ok)
	return value.Str()
}

func assertRequiredKeys(t *testing.T, span ptrace.Span) {
	t.Helper()
	for _, key := range canonical.RequiredKeys() {
		_, ok := span.Attributes().Get(key)
		require.True(t, ok, "%s must carry required %s", span.Name(), key)
	}
}

// TestClaudeCapturesIdentity pins the identity mapping: coding_agent.user.id
// and coding_agent.user.email are gated behind captureIdentity, but
// coding_agent.terminal.type is not (terminal type is not personal data).
// user.id maps on the interaction root; user.email rides every span type.
func TestClaudeCapturesIdentity(t *testing.T) {
	buildInput := func() ptrace.Traces {
		input := ptrace.NewTraces()
		rs := input.ResourceSpans().AppendEmpty()
		rs.Resource().Attributes().PutStr("service.name", "claude-code")
		spans := rs.ScopeSpans().AppendEmpty().Spans()
		root := spans.AppendEmpty()
		root.SetName("claude_code.interaction")
		root.Attributes().PutStr("user.id", "u-1")
		root.Attributes().PutStr("user.email", "user@example.com")
		root.Attributes().PutStr("terminal.type", "iterm")
		tool := spans.AppendEmpty()
		tool.SetName("claude_code.tool")
		tool.Attributes().PutStr("user.email", "user@example.com")
		// A span carrying no identity attributes: the guards must write nothing.
		spans.AppendEmpty().SetName("claude_code.llm_request")
		return input
	}

	onSink := &traceSink{}
	require.NoError(t, New(onSink, true).ConsumeTraces(context.Background(), buildInput()))
	onAll := reassemble(onSink)
	onRoot := findSpan(t, onAll, "invoke_agent claude_code")
	require.Equal(t, "u-1", attrString(t, onRoot, "coding_agent.user.id"))
	require.Equal(t, "user@example.com", attrString(t, onRoot, "coding_agent.user.email"))
	require.Equal(t, "iterm", attrString(t, onRoot, "coding_agent.terminal.type"))
	require.Equal(t, "user@example.com", attrString(t, findSpan(t, onAll, "execute_tool"), "coding_agent.user.email"),
		"user.email is not root-only")
	barest := findSpan(t, onAll, "chat")
	_, hasBarestEmail := barest.Attributes().Get("coding_agent.user.email")
	require.False(t, hasBarestEmail, "a span without user.email must carry no coding_agent.user.email")

	offSink := &traceSink{}
	require.NoError(t, New(offSink, false).ConsumeTraces(context.Background(), buildInput()))
	offAll := reassemble(offSink)
	offRoot := findSpan(t, offAll, "invoke_agent claude_code")
	_, hasUser := offRoot.Attributes().Get("coding_agent.user.id")
	require.False(t, hasUser, "coding_agent.user.id must be gated behind captureIdentity")
	_, hasEmail := offRoot.Attributes().Get("coding_agent.user.email")
	require.False(t, hasEmail, "coding_agent.user.email must be gated behind captureIdentity")
	_, hasToolEmail := findSpan(t, offAll, "execute_tool").Attributes().Get("coding_agent.user.email")
	require.False(t, hasToolEmail, "the email gate applies to every span type, not just the root")
	require.Equal(t, "iterm", attrString(t, offRoot, "coding_agent.terminal.type"),
		"terminal type is not gated behind captureIdentity")
}

// TestClaudeMapsAgentID pins agent_id onto gen_ai.agent.id on the span types
// that carry it. The value is the subagent's own id, not personal data, so
// captureIdentity does not gate it either way.
func TestClaudeMapsAgentID(t *testing.T) {
	input := ptrace.NewTraces()
	spans := input.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans()
	llm := spans.AppendEmpty()
	llm.SetName("claude_code.llm_request")
	llm.Attributes().PutStr("model", "claude-test")
	llm.Attributes().PutStr("agent_id", "agent-7")
	tool := spans.AppendEmpty()
	tool.SetName("claude_code.tool")
	tool.Attributes().PutStr("tool_name", "Bash")
	tool.Attributes().PutStr("agent_id", "agent-7")
	// Unrenamed sub-spans pass through the same guard.
	execution := spans.AppendEmpty()
	execution.SetName("claude_code.tool.execution")
	execution.Attributes().PutStr("agent_id", "agent-7")
	// The main agent's spans carry no agent_id: the guard writes no key.
	spans.AppendEmpty().SetName("claude_code.interaction")

	for _, captureIdentity := range []bool{true, false} {
		sink := &traceSink{}
		require.NoError(t, New(sink, captureIdentity).ConsumeTraces(context.Background(), input))
		all := reassemble(sink)
		require.Equal(t, "agent-7", attrString(t, findSpan(t, all, "chat claude-test"), "gen_ai.agent.id"))
		require.Equal(t, "agent-7", attrString(t, findSpan(t, all, "execute_tool Bash"), "gen_ai.agent.id"))
		require.Equal(t, "agent-7", attrString(t, findSpan(t, all, "claude_code.tool.execution"), "gen_ai.agent.id"))
		_, hasAgent := findSpan(t, all, "invoke_agent claude_code").Attributes().Get("gen_ai.agent.id")
		require.False(t, hasAgent, "a span without agent_id must carry no gen_ai.agent.id")
	}
}

func TestConsumeTracesFiltersResourceAttributes(t *testing.T) {
	input := ptrace.NewTraces()
	rs := input.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "claude-code")
	rs.Resource().Attributes().PutStr("service.version", "2.3.4")
	rs.Resource().Attributes().PutStr("session.id", "session-1")
	rs.Resource().Attributes().PutStr("vendor.thing", "x")
	root := rs.ScopeSpans().AppendEmpty().Spans().AppendEmpty()
	root.SetName("claude_code.interaction")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	require.Len(t, sink.all(), 1)
	attrs := sink.all()[0].ResourceSpans().At(0).Resource().Attributes()
	for _, key := range []string{"service.name", "service.version"} {
		value, ok := attrs.Get(key)
		require.True(t, ok, "canonical resource key %s must survive", key)
		require.NotEmpty(t, value.Str())
	}
	for _, key := range []string{"session.id", "vendor.thing"} {
		_, ok := attrs.Get(key)
		require.False(t, ok, "raw key %s must not reach canonical output", key)
	}
	// session.id is consumed for conversation ids before the filter strips it.
	normalizedRoot := findSpan(t, sink.all()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans(), "invoke_agent claude_code")
	require.Equal(t, "session-1", attrString(t, normalizedRoot, "gen_ai.conversation.id"))
}

// TestClaudeMapsParentAgentID pins coding_agent.agent.parent_id: verbatim on
// any span type that carries parent_agent_id, absent otherwise, and never
// gated by captureIdentity.
func TestClaudeMapsParentAgentID(t *testing.T) {
	buildInput := func() ptrace.Traces {
		input := ptrace.NewTraces()
		rs := input.ResourceSpans().AppendEmpty()
		rs.Resource().Attributes().PutStr("service.name", "claude-code")
		spans := rs.ScopeSpans().AppendEmpty().Spans()
		llm := spans.AppendEmpty()
		llm.SetName("claude_code.llm_request")
		llm.Attributes().PutStr("agent_id", "agent-child")
		llm.Attributes().PutStr("parent_agent_id", "agent-main")
		tool := spans.AppendEmpty()
		tool.SetName("claude_code.tool")
		tool.Attributes().PutStr("parent_agent_id", "agent-main")
		spans.AppendEmpty().SetName("claude_code.interaction")
		return input
	}
	for _, captureIdentity := range []bool{true, false} {
		sink := &traceSink{}
		require.NoError(t, New(sink, captureIdentity).ConsumeTraces(context.Background(), buildInput()))
		all := reassemble(sink)
		chat := findSpan(t, all, "chat")
		require.Equal(t, "agent-child", attrString(t, chat, "gen_ai.agent.id"))
		require.Equal(t, "agent-main", attrString(t, chat, "coding_agent.agent.parent_id"))
		require.Equal(t, "agent-main", attrString(t, findSpan(t, all, "execute_tool"), "coding_agent.agent.parent_id"))
		root := findSpan(t, all, "invoke_agent claude_code")
		_, ok := root.Attributes().Get("coding_agent.agent.parent_id")
		require.False(t, ok, "no parent_agent_id on the wire, no key")
		_, ok = chat.Attributes().Get("parent_agent_id")
		require.False(t, ok, "the raw key must not survive")
	}
}

// TestClaudeMapsOrganizationToTeam pins coding_agent.team.id from
// organization.id on the interaction root, behind captureIdentity.
func TestClaudeMapsOrganizationToTeam(t *testing.T) {
	buildInput := func() ptrace.Traces {
		input := ptrace.NewTraces()
		rs := input.ResourceSpans().AppendEmpty()
		rs.Resource().Attributes().PutStr("service.name", "claude-code")
		spans := rs.ScopeSpans().AppendEmpty().Spans()
		root := spans.AppendEmpty()
		root.SetName("claude_code.interaction")
		root.Attributes().PutStr("organization.id", "org-00000000-0000-0000-0000-000000000000")
		spans.AppendEmpty().SetName("claude_code.llm_request")
		return input
	}
	onSink := &traceSink{}
	require.NoError(t, New(onSink, true).ConsumeTraces(context.Background(), buildInput()))
	onRoot := findSpan(t, reassemble(onSink), "invoke_agent claude_code")
	require.Equal(t, "org-00000000-0000-0000-0000-000000000000", attrString(t, onRoot, "coding_agent.team.id"))
	_, ok := onRoot.Attributes().Get("organization.id")
	require.False(t, ok, "the raw key must not survive")

	offSink := &traceSink{}
	require.NoError(t, New(offSink, false).ConsumeTraces(context.Background(), buildInput()))
	offRoot := findSpan(t, reassemble(offSink), "invoke_agent claude_code")
	_, ok = offRoot.Attributes().Get("coding_agent.team.id")
	require.False(t, ok, "coding_agent.team.id must be gated behind captureIdentity")

	bareSink := &traceSink{}
	bare := ptrace.NewTraces()
	bare.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans().AppendEmpty().SetName("claude_code.interaction")
	require.NoError(t, New(bareSink, true).ConsumeTraces(context.Background(), bare))
	_, ok = findSpan(t, reassemble(bareSink), "invoke_agent claude_code").Attributes().Get("coding_agent.team.id")
	require.False(t, ok, "no organization.id on the wire, no key")
}

// buildToolBatch builds a batch with a claude_code.tool span (span ID {4}) and
// a claude_code.tool.execution child, configured through the knobs below.
func buildToolBatch(childStatus ptrace.StatusCode, childMessage string, parentStatus *ptrace.StatusCode) ptrace.Traces {
	input := ptrace.NewTraces()
	spans := input.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans()
	tool := spans.AppendEmpty()
	tool.SetName("claude_code.tool")
	tool.SetTraceID(pcommon.TraceID{1})
	tool.SetSpanID(pcommon.SpanID{4})
	tool.Attributes().PutStr("tool_name", "Bash")
	if parentStatus != nil {
		tool.Status().SetCode(*parentStatus)
	}
	child := spans.AppendEmpty()
	child.SetName("claude_code.tool.execution")
	child.SetTraceID(pcommon.TraceID{1})
	child.SetParentSpanID(pcommon.SpanID{4})
	child.Status().SetCode(childStatus)
	if childMessage != "" {
		child.Status().SetMessage(childMessage)
	}
	return input
}

// TestClaudePropagatesToolFailureToExecuteTool covers the same-batch status
// propagation: an Error tool.execution child lifts its execute_tool parent to
// Error, without the child's message. Live evidence (7 days to 2026-11-08): 115
// failed execution sub-spans whose execute_tool parents all stayed Unset.
func TestClaudePropagatesToolFailureToExecuteTool(t *testing.T) {
	input := buildToolBatch(ptrace.StatusCodeError, "command exited with code 1", nil)

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	tool := findSpan(t, reassemble(sink), "execute_tool Bash")
	require.Equal(t, ptrace.StatusCodeError, tool.Status().Code())
	require.Empty(t, tool.Status().Message(), "wire status messages can carry tool output")
	require.Empty(t, findSpan(t, reassemble(sink), "claude_code.tool.execution").Status().Message())
	// The child keeps its own Error: the parent copy is additive.
	child := findSpan(t, reassemble(sink), "claude_code.tool.execution")
	require.Equal(t, ptrace.StatusCodeError, child.Status().Code())
	// The input is not mutated: the fan-out may send it elsewhere.
	inTool := input.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, ptrace.StatusCodeUnset, inTool.Status().Code())
}

// TestClaudeToolFailurePropagatesAcrossScopeGroups pins the batch-wide lookup:
// the parent→child search spans every resource and scope group in the batch,
// so a tool parent and its failed execution child in different groups still
// propagate when trace ID and parent span ID match.
func TestClaudeToolFailurePropagatesAcrossScopeGroups(t *testing.T) {
	input := ptrace.NewTraces()
	toolRS := input.ResourceSpans().AppendEmpty()
	tool := toolRS.ScopeSpans().AppendEmpty().Spans().AppendEmpty()
	tool.SetName("claude_code.tool")
	tool.SetTraceID(pcommon.TraceID{7})
	tool.SetSpanID(pcommon.SpanID{4})
	tool.Attributes().PutStr("tool_name", "Bash")

	childRS := input.ResourceSpans().AppendEmpty()
	childRS.Resource().Attributes().PutStr("service.name", "claude-code")
	child := childRS.ScopeSpans().AppendEmpty().Spans().AppendEmpty()
	child.SetName("claude_code.tool.execution")
	child.SetTraceID(pcommon.TraceID{7})
	child.SetParentSpanID(pcommon.SpanID{4})
	child.Status().SetCode(ptrace.StatusCodeError)
	child.Status().SetMessage("timeout waiting for tool")

	sink := &traceSink{}
	require.NoError(t, New(sink, true).ConsumeTraces(context.Background(), input))
	toolOut := findSpan(t, reassemble(sink), "execute_tool Bash")
	require.Equal(t, ptrace.StatusCodeError, toolOut.Status().Code())
	require.Empty(t, toolOut.Status().Message())
}

// TestClaudeToolFailurePropagationGuards covers the no-op cases: a child in
// another batch (the edge holds no cross-batch state — the child still carries
// its own Error), a successful child, and a parent that is already Error.
func TestClaudeToolFailurePropagationGuards(t *testing.T) {
	errCode := ptrace.StatusCodeError

	t.Run("child in another batch", func(t *testing.T) {
		sink := &traceSink{}
		normalizer := New(sink, true)
		// First batch: only the parent tool span.
		parentBatch := buildToolBatch(ptrace.StatusCodeUnset, "", nil)
		parentBatch.ResourceSpans().At(0).ScopeSpans().At(0).Spans().RemoveIf(func(s ptrace.Span) bool {
			return s.Name() == toolExecutionSpanName
		})
		require.NoError(t, normalizer.ConsumeTraces(context.Background(), parentBatch))
		// Second batch: only the failed child.
		childBatch := ptrace.NewTraces()
		child := childBatch.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans().AppendEmpty()
		child.SetName("claude_code.tool.execution")
		child.SetTraceID(pcommon.TraceID{1})
		child.SetParentSpanID(pcommon.SpanID{4})
		child.Status().SetCode(ptrace.StatusCodeError)
		child.Status().SetMessage("command exited with code 1")
		require.NoError(t, normalizer.ConsumeTraces(context.Background(), childBatch))
		require.Len(t, sink.all(), 2)
		tool := findSpan(t, reassemble(sink), "execute_tool Bash")
		require.Equal(t, ptrace.StatusCodeUnset, tool.Status().Code(),
			"no cross-batch state: the parent keeps Unset (the child still carries its own Error)")
	})

	t.Run("successful child", func(t *testing.T) {
		sink := &traceSink{}
		require.NoError(t, New(sink, true).ConsumeTraces(context.Background(),
			buildToolBatch(ptrace.StatusCodeOk, "", nil)))
		tool := findSpan(t, reassemble(sink), "execute_tool Bash")
		require.Equal(t, ptrace.StatusCodeUnset, tool.Status().Code(), "a successful child changes nothing")
	})

	t.Run("parent already Error", func(t *testing.T) {
		sink := &traceSink{}
		require.NoError(t, New(sink, true).ConsumeTraces(context.Background(),
			buildToolBatch(ptrace.StatusCodeError, "child message", &errCode)))
		tool := findSpan(t, reassemble(sink), "execute_tool Bash")
		require.Equal(t, ptrace.StatusCodeError, tool.Status().Code())
		require.Empty(t, tool.Status().Message())
	})
}
