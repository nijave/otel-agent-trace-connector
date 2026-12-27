// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

// Package genai normalizes GenAI-semantic-convention native traces (the
// opentelemetry-instrumentation-openai-v2 package in both semconv modes,
// direct opentelemetry-util-genai users, and Strands Agents SDK) into the
// canonical coding-agent vocabulary. It is stateless: hierarchy, IDs, kinds,
// and status pass through; only names and attributes change, and canonical
// output is restricted to an allowlist of benign attributes and events, so
// content never reaches it — not even from unknown vendor namespaces.
// Scopes outside the allowlist in a claimed group are dropped, so canonical
// output carries only coding-agent spans.
package genai

import (
	"context"
	"strconv"
	"strings"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/connector"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"

	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/canonical"
	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/claude"
	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/content"
	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/opencode"
	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/openhands"
	"github.com/nijave/otel-agent-trace-connector/connector/codingagentconnector/internal/pi"
)

// scopePrefixes lists the instrumentation-scope names this edge claims.
// Prefixes rather than exact names: util-genai emits from a module whose
// path may shift below opentelemetry.util.genai. Upstream renamed
// opentelemetry-instrumentation-openai-v2 to
// opentelemetry-instrumentation-genai-openai, which from 1.2b0 has a scope of
// its own (exactScopes).
var scopePrefixes = []string{
	"opentelemetry.instrumentation.openai_v2",
	"opentelemetry.util.genai",
	"strands.telemetry",
	// GitHub Copilot CLI / VS Code Chat; prefix form tolerates sub-scopes.
	"github.copilot",
	// Antigravity CLI (agy) Stop-hook OTLP exporter.
	"antigravity.otel",
}

// exactScopes lists claimed scope names that must not match as prefixes: the
// sibling openai_agents package's scope extends the openai one.
var exactScopes = map[string]bool{
	"opentelemetry.instrumentation.genai.openai": true,
}

type genAITraceNormalizer struct {
	next            consumer.Traces
	captureIdentity bool
	component.StartFunc
	component.ShutdownFunc
}

// New creates the stateless GenAI-semconv traces-to-traces edge.
func New(next consumer.Traces, captureIdentity bool) connector.Traces {
	return &genAITraceNormalizer{next: next, captureIdentity: captureIdentity}
}

func (*genAITraceNormalizer) Capabilities() consumer.Capabilities {
	return consumer.Capabilities{MutatesData: false}
}

// ownedElsewhere lists the edges that own a resource group before this one.
// Claude, OpenCode, Pi, and OpenHands groups can also carry GenAI scopes;
// claiming them here would emit each group twice. The Codex native edge claims
// scope==service.name groups, which no GenAI scope prefix can ever equal, so it
// is not listed.
var ownedElsewhere = []canonical.Claimer{
	claude.Claimer,
	opencode.Claimer,
	pi.Claimer,
	openhands.Claimer,
}

// claimedElsewhere reports whether another edge owns rs.
func claimedElsewhere(rs ptrace.ResourceSpans) bool {
	for _, c := range ownedElsewhere {
		if c.Claim(rs) {
			return true
		}
	}
	return false
}

func (n *genAITraceNormalizer) ConsumeTraces(ctx context.Context, input ptrace.Traces) error {
	output := ptrace.NewTraces()
	for i := 0; i < input.ResourceSpans().Len(); i++ {
		inputResourceSpans := input.ResourceSpans().At(i)
		if claimedElsewhere(inputResourceSpans) {
			continue
		}
		if !containsGenAIScopes(inputResourceSpans) {
			continue
		}
		rs := output.ResourceSpans().AppendEmpty()
		inputResourceSpans.CopyTo(rs)
		serviceName := resourceString(rs.Resource(), "service.name")
		serviceVersion := resourceString(rs.Resource(), "service.version")
		// Canonical output carries only coding-agent spans: scopes outside
		// the allowlist in a claimed group are dropped here (the raw
		// pipelines preserve the originals).
		rs.ScopeSpans().RemoveIf(func(ss ptrace.ScopeSpans) bool {
			return !matchesGenAIScope(ss.Scope().Name())
		})
		canonical.FilterResource(rs, n.captureIdentity)
		for j := 0; j < rs.ScopeSpans().Len(); j++ {
			ss := rs.ScopeSpans().At(j)
			spans := ss.Spans()
			// Canonical output requires gen_ai.operation.name: without it a
			// matched-scope span cannot be classified, so it drops here (the
			// raw pipelines preserve it). No operation is inferred from the
			// span name.
			spans.RemoveIf(func(span ptrace.Span) bool {
				_, ok := span.Attributes().Get("gen_ai.operation.name")
				return !ok
			})
			for k := 0; k < spans.Len(); k++ {
				span := spans.At(k)
				normalizeSpan(span, ss.Scope().Name(), serviceName, serviceVersion, n.captureIdentity)
				content.Strip(span)
			}
		}
		rs.ScopeSpans().RemoveIf(func(ss ptrace.ScopeSpans) bool {
			return ss.Spans().Len() == 0
		})
	}
	output.ResourceSpans().RemoveIf(func(rs ptrace.ResourceSpans) bool {
		return rs.ScopeSpans().Len() == 0
	})
	if output.SpanCount() == 0 {
		return nil
	}
	return n.next.ConsumeTraces(ctx, output)
}

func containsGenAIScopes(resourceSpans ptrace.ResourceSpans) bool {
	for i := 0; i < resourceSpans.ScopeSpans().Len(); i++ {
		if matchesGenAIScope(resourceSpans.ScopeSpans().At(i).Scope().Name()) {
			return true
		}
	}
	return false
}

func matchesGenAIScope(name string) bool {
	if exactScopes[name] {
		return true
	}
	for _, prefix := range scopePrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// nameSubjectByOperation maps canonical operations to the attribute that
// supplies the span-name subject ({operation} {subject}).
var nameSubjectByOperation = map[string]string{
	"chat":         "gen_ai.request.model",
	"invoke_agent": "gen_ai.agent.name",
	"execute_tool": "gen_ai.tool.name",
}

func normalizeSpan(span ptrace.Span, scopeName, serviceName, serviceVersion string, captureIdentity bool) {
	attrs := span.Attributes()
	operationValue, ok := attrs.Get("gen_ai.operation.name")
	if !ok {
		return
	}
	operation := operationValue.Str()
	if subjectKey, canonical := nameSubjectByOperation[operation]; canonical {
		if subjectValue, ok := attrs.Get(subjectKey); ok && subjectValue.Str() != "" {
			span.SetName(operation + " " + subjectValue.Str())
		}
	}
	if captureIdentity && operation == "invoke_agent" {
		if v, ok := attrs.Get("enduser.pseudo.id"); ok && v.Str() != "" {
			attrs.PutStr("coding_agent.user.id", v.Str())
		}
	}
	if _, ok := attrs.Get("gen_ai.provider.name"); !ok {
		if systemValue, ok := attrs.Get("gen_ai.system"); ok {
			// Extract before Put: a map write may invalidate held values.
			provider := systemValue.Str()
			if provider != "" {
				attrs.PutStr("gen_ai.provider.name", provider)
			}
		}
	}
	attrs.Remove("gen_ai.system")
	mapLegacyTokens(attrs, "gen_ai.usage.prompt_tokens", "gen_ai.usage.input_tokens")
	mapLegacyTokens(attrs, "gen_ai.usage.completion_tokens", "gen_ai.usage.output_tokens")
	remapUsageKeys(attrs)
	restrictUsageKeys(attrs)
	if hasCacheExclusiveInput(scopeName, attrs) {
		canonical.AddCacheToInput(attrs)
	}
	mapTTFT(attrs)
	mapServiceTier(attrs)
	attrs.PutStr("coding_agent.source", "native")
	attrs.PutStr("coding_agent.source.scope", scopeName)
	if serviceName != "" {
		attrs.PutStr("coding_agent.client.name", serviceName)
	}
	if serviceVersion != "" {
		attrs.PutStr("coding_agent.client.version", serviceVersion)
	}
}

// hasCacheExclusiveInput reports whether input_tokens on this span leaves out
// the cache counters. The antigravity hook copies agy's uncached count. Strands
// releases before its _total_prompt_tokens helper pass Bedrock's uncached count
// through, and a total_tokens that counts the cache on top of input and output
// identifies them. Every other emitter sends the whole prompt.
func hasCacheExclusiveInput(scopeName string, attrs pcommon.Map) bool {
	if strings.HasPrefix(scopeName, "antigravity.otel") {
		return true
	}
	if !strings.HasPrefix(scopeName, "strands.telemetry") {
		return false
	}
	input, hasInput := intAttr(attrs, "gen_ai.usage.input_tokens")
	output, hasOutput := intAttr(attrs, "gen_ai.usage.output_tokens")
	total, hasTotal := intAttr(attrs, "gen_ai.usage.total_tokens")
	read, _ := intAttr(attrs, "gen_ai.usage.cache_read.input_tokens")
	write, _ := intAttr(attrs, "gen_ai.usage.cache_write.input_tokens")
	return hasInput && hasOutput && hasTotal && read+write > 0 && total == input+output+read+write
}

// mapLegacyTokens copies a legacy usage attribute onto the current key when
// the current key is absent, then drops the legacy key from canonical output.
func mapLegacyTokens(attrs pcommon.Map, legacyKey, currentKey string) {
	count, ok := intAttr(attrs, legacyKey)
	if !ok {
		return
	}
	if _, exists := attrs.Get(currentKey); !exists {
		attrs.PutInt(currentKey, count)
	}
	attrs.Remove(legacyKey)
}

// usageRemaps maps emitter-specific usage spellings onto their canonical
// dotted keys. Strands Agents SDK emits cache counters with underscores where
// the semconv uses a nested segment, instrumentation built on the pre-rename
// semconv emits the old cache_creation spelling, and VS Code Copilot Chat
// still dual-emits the legacy reasoning counter; all land on the current
// registry key.
var usageRemaps = []struct{ raw, canonical string }{
	{"gen_ai.usage.cache_read_input_tokens", "gen_ai.usage.cache_read.input_tokens"},
	{"gen_ai.usage.cache_write_input_tokens", "gen_ai.usage.cache_write.input_tokens"},
	{"gen_ai.usage.cache_creation.input_tokens", "gen_ai.usage.cache_write.input_tokens"},
	{"gen_ai.usage.reasoning_tokens", "gen_ai.usage.reasoning.output_tokens"},
}

// allowedUsageKeys enumerates the entire canonical usage vocabulary. There is
// deliberately no gen_ai.usage. wildcard: any other member of that namespace
// is a vendor key and is removed here rather than relying on the strip.
var allowedUsageKeys = map[string]bool{
	"gen_ai.usage.input_tokens":             true,
	"gen_ai.usage.output_tokens":            true,
	"gen_ai.usage.total_tokens":             true,
	"gen_ai.usage.cache_read.input_tokens":  true,
	"gen_ai.usage.cache_write.input_tokens": true,
	"gen_ai.usage.reasoning.output_tokens":  true,
}

// remapUsageKeys copies emitter-specific usage spellings (Strands' underscore
// cache variants, the pre-rename cache_creation dotted spelling) onto their
// canonical counterparts (the canonical key wins when both are present) and
// removes the raw keys. Values coerce through intAttr so a double- or
// string-typed counter still lands on its canonical key instead of being
// deleted unmapped; only genuinely malformed values drop.
func remapUsageKeys(attrs pcommon.Map) {
	for _, remap := range usageRemaps {
		count, ok := intAttr(attrs, remap.raw)
		if !ok {
			continue
		}
		if _, exists := attrs.Get(remap.canonical); !exists {
			attrs.PutInt(remap.canonical, count)
		}
		attrs.Remove(remap.raw)
	}
}

// legacyTTFTKeys lists the non-canonical millisecond TTFT spellings this edge
// remaps: Strands' legacy server-side key and VS Code Copilot Chat's
// chat-span key. Both land on the canonical client key.
var legacyTTFTKeys = []string{
	"gen_ai.server.time_to_first_token",
	"copilot_chat.time_to_first_token",
}

// mapTTFT remaps a legacy millisecond TTFT attribute onto the canonical client
// key. The wire carries milliseconds; canonical stores fractional seconds. The
// canonical key wins when an emitter already provided it; the legacy keys are
// dropped either way. Values coerce through intAttr, so a double- or
// string-typed duration still maps instead of being deleted unmapped.
func mapTTFT(attrs pcommon.Map) {
	const canonicalKey = "gen_ai.response.time_to_first_chunk"
	for _, legacyKey := range legacyTTFTKeys {
		milliseconds, ok := intAttr(attrs, legacyKey)
		attrs.Remove(legacyKey)
		if !ok {
			continue
		}
		if _, exists := attrs.Get(canonicalKey); exists {
			continue
		}
		attrs.PutDouble(canonicalKey, float64(milliseconds)/1000)
	}
}

// mapServiceTier moves the tier the provider reports it served onto the
// canonical key. The requested tier (gen_ai.request.service_tier, e.g. "auto")
// is not the tier the request ran in, so it drops with the rest.
func mapServiceTier(attrs pcommon.Map) {
	if tier, ok := attrs.Get("gen_ai.response.service_tier"); ok && tier.Str() != "" {
		// Extract before Put: a map write may invalidate held values.
		served := tier.Str()
		attrs.PutStr("coding_agent.request.service_tier", served)
	}
}

// intAttr coerces an attribute to int64 following the connector-wide
// semantics: ints pass through, doubles truncate, strings parse as integers.
func intAttr(attrs pcommon.Map, key string) (int64, bool) {
	value, ok := attrs.Get(key)
	if !ok {
		return 0, false
	}
	switch value.Type() {
	case pcommon.ValueTypeInt:
		return value.Int(), true
	case pcommon.ValueTypeDouble:
		return int64(value.Double()), true
	case pcommon.ValueTypeStr:
		parsed, err := strconv.ParseInt(value.Str(), 10, 64)
		return parsed, err == nil
	}
	return 0, false
}

// restrictUsageKeys removes every gen_ai.usage.* attribute outside the
// canonical enumeration so unknown vendor counters never reach output.
func restrictUsageKeys(attrs pcommon.Map) {
	var unknown []string
	attrs.Range(func(key string, _ pcommon.Value) bool {
		if strings.HasPrefix(key, "gen_ai.usage.") && !allowedUsageKeys[key] {
			unknown = append(unknown, key)
		}
		return true
	})
	for _, key := range unknown {
		attrs.Remove(key)
	}
}

func resourceString(resource pcommon.Resource, key string) string {
	value, ok := resource.Attributes().Get(key)
	if !ok {
		return ""
	}
	return value.Str()
}

var _ connector.Traces = (*genAITraceNormalizer)(nil)
