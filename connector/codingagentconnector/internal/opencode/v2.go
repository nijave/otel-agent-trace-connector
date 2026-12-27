// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package opencode

import "go.opentelemetry.io/collector/pdata/ptrace"

// OpenCode 2.x emits no AI SDK spans. Its spans come from Effect's OTLP
// tracer, whose scope is `effect` for every Effect application, so only the
// service.name OpenCode hardcodes makes the scope OpenCode's.
const (
	v2ScopeName = "effect"

	wireStepAttempt = "SessionStep.attempt"
	wireLLMStream   = "LLM.stream"
	wireToolExecute = "Tool.execute"
)

func isV2Scope(resourceSpans ptrace.ResourceSpans, scope ptrace.ScopeSpans) bool {
	return scope.Scope().Name() == v2ScopeName && resourceString(resourceSpans.Resource(), "service.name") == clientName
}

func isClaimedV2Span(name string) bool {
	switch name {
	case wireStepAttempt, wireLLMStream, wireToolExecute:
		return true
	}
	return false
}

// normalizeV2Span maps a 2.x span onto the same tree as 1.x: the step attempt
// is the invoke_agent root, with the provider stream and tool runs below it.
// Token usage is only on the step attempt, so chat spans carry none: the
// stream ends before its step does and can export in an earlier batch.
func normalizeV2Span(wire, span ptrace.Span, version string) {
	from, attrs := wire.Attributes(), span.Attributes()
	putCommon(attrs, version)
	attrs.PutStr("coding_agent.source.event", wire.Name())
	provider := firstString(from, "gen_ai.provider.name")
	model := firstString(from, "gen_ai.request.model")
	switch wire.Name() {
	case wireStepAttempt:
		// The parent (SessionRunner.runStep) never reaches canonical output.
		span.SetParentSpanID([8]byte{})
		attrs.PutStr("gen_ai.operation.name", "invoke_agent")
		attrs.PutStr("gen_ai.agent.name", agentName)
		if sessionID := firstString(from, "session.id"); sessionID != "" {
			attrs.PutStr("gen_ai.conversation.id", sessionID)
		}
		if provider != "" {
			attrs.PutStr("gen_ai.provider.name", provider)
		}
		if model != "" {
			attrs.PutStr("gen_ai.request.model", model)
		}
		for key, canonicalKey := range map[string]string{
			"gen_ai.usage.input_tokens":                "gen_ai.usage.input_tokens",
			"gen_ai.usage.output_tokens":               "gen_ai.usage.output_tokens",
			"gen_ai.usage.cache_read.input_tokens":     "gen_ai.usage.cache_read.input_tokens",
			"gen_ai.usage.cache_creation.input_tokens": "gen_ai.usage.cache_write.input_tokens",
		} {
			if value, ok := intValue(from, key); ok {
				attrs.PutInt(canonicalKey, value)
			}
		}
		if cost, ok := floatValue(from, "opencode.usage.cost_usd"); ok {
			attrs.PutDouble("coding_agent.usage.cost", cost)
		}
		copyFinishReasons(from, attrs)
		span.SetName("invoke_agent " + agentName)
	case wireLLMStream:
		name := "chat"
		if provider != "" {
			attrs.PutStr("gen_ai.provider.name", provider)
		}
		if model != "" {
			attrs.PutStr("gen_ai.request.model", model)
			name += " " + model
		}
		attrs.PutStr("gen_ai.operation.name", "chat")
		span.SetName(name)
	case wireToolExecute:
		name := "execute_tool"
		if tool := firstString(from, "gen_ai.tool.name"); tool != "" {
			attrs.PutStr("gen_ai.tool.name", tool)
			name += " " + tool
		}
		if callID := firstString(from, "gen_ai.tool.call.id"); callID != "" {
			attrs.PutStr("gen_ai.tool.call.id", callID)
		}
		attrs.PutStr("gen_ai.operation.name", "execute_tool")
		span.SetName(name)
	}
}
