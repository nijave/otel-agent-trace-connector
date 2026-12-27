// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package canonical

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

// SignalKind selects how a signal compares raw input to canonical output.
type SignalKind int

const (
	// Sum requires the canonical key's total across output to equal the raw
	// key's total across native input; catches partial or missing mapping of
	// token counters.
	Sum SignalKind = iota
	// Presence requires the canonical key to appear somewhere in output
	// whenever the raw key appears anywhere in input.
	Presence
)

// Signal declares one source-backed pairing of a native attribute with its
// canonical counterpart.
type Signal struct {
	RawKey       string     // native fixture attribute/log field
	CanonicalKey string     // required counterpart in output
	Kind         SignalKind // sum | presence
	// RawSpanName optionally restricts the sum's raw-side total to native
	// spans named exactly this; empty means every span and log record
	// contributes. Use it when the wire duplicates one measurement across
	// parent and child spans so a trace-wide total would double-count.
	RawSpanName string
	// RawField optionally names a member of a JSON-object raw string
	// attribute (RawKey). Sums then total that member instead of the whole
	// attribute, so wires that serialize their counters into one blob are
	// still source-backed. RawSpanName still restricts which spans count.
	RawField string
	// OutputSpanPrefix optionally restricts the sum's output-side total to
	// canonical spans whose name carries this prefix; empty means every span
	// contributes.
	OutputSpanPrefix string
	// Plus lists further raw keys (members of the RawKey blob when RawField is
	// set) whose totals the canonical key also includes: a wire that reports
	// cache tokens beside its input count.
	Plus []string
}

// RawInput is the un-normalized telemetry an edge consumed.
type RawInput struct {
	Traces ptrace.Traces
	Logs   plog.Logs
}

// Edge describes one harness pipeline: how to load its raw fixture and run it
// through the full normalization path, plus the signals the wire guarantees.
type Edge struct {
	Name      string
	LoadRaw   func() (RawInput, error)
	Normalize func(RawInput) (ptrace.Traces, error)
	Signals   []Signal
}

// Check runs the three-tier contract over an edge and returns one entry per
// violation: required keys present, only canonical attributes emitted, and
// declared signals accounted for.
func Check(e Edge) []string {
	var raw RawInput
	if e.LoadRaw != nil {
		loaded, err := e.LoadRaw()
		if err != nil {
			return []string{fmt.Sprintf("harness %s: load raw: %v", e.Name, err)}
		}
		raw = loaded
	}
	if raw.Traces == (ptrace.Traces{}) {
		raw.Traces = ptrace.NewTraces()
	}
	if raw.Logs == (plog.Logs{}) {
		raw.Logs = plog.NewLogs()
	}
	out, err := e.Normalize(raw)
	if err != nil {
		return []string{fmt.Sprintf("harness %s: normalize: %v", e.Name, err)}
	}
	var errs []string
	errs = append(errs, checkRequired(e.Name, out)...)
	errs = append(errs, checkAllowed(e.Name, out)...)
	errs = append(errs, checkResource(e.Name, out)...)
	errs = append(errs, checkInputIncludesCache(e.Name, out)...)
	errs = append(errs, checkSignals(e.Name, raw, out, e.Signals)...)
	return errs
}

// Conformance runs Check and fails the test per violation.
func Conformance(t *testing.T, e Edge) {
	t.Helper()
	for _, err := range Check(e) {
		t.Errorf("%s", err)
	}
}

func checkRequired(name string, out ptrace.Traces) []string {
	var errs []string
	for _, span := range spans(out) {
		attrs := span.Attributes()
		for _, key := range requiredKeys {
			if _, ok := attrs.Get(key); !ok {
				errs = append(errs, fmt.Sprintf("harness %s: span %q missing required %s", name, span.Name(), key))
			}
		}
	}
	return errs
}

func checkAllowed(name string, out ptrace.Traces) []string {
	seen := map[string]bool{}
	var errs []string
	report := func(attrs pcommon.Map) {
		attrs.Range(func(key string, _ pcommon.Value) bool {
			if seen[key] || IsCanonicalAttribute(key) {
				return true
			}
			seen[key] = true
			errs = append(errs, fmt.Sprintf("harness %s: forbidden attribute %s on canonical span", name, key))
			return true
		})
	}
	for _, span := range spans(out) {
		if message := span.Status().Message(); !IsCanonicalStatusMessage(message) {
			errs = append(errs, fmt.Sprintf("harness %s: forbidden status message %q on canonical span", name, message))
		}
		report(span.Attributes())
		events := span.Events()
		for i := 0; i < events.Len(); i++ {
			report(events.At(i).Attributes())
		}
	}
	return errs
}

// checkInputIncludesCache enforces that input_tokens is the whole prompt, so it
// is never smaller than the cache reads and writes it contains.
func checkInputIncludesCache(name string, out ptrace.Traces) []string {
	var errs []string
	for _, span := range spans(out) {
		if _, ok := span.Attributes().Get("gen_ai.usage.input_tokens"); !ok {
			continue
		}
		input := spanNumericTotal(span, "gen_ai.usage.input_tokens")
		cache := spanNumericTotal(span, "gen_ai.usage.cache_read.input_tokens") +
			spanNumericTotal(span, "gen_ai.usage.cache_write.input_tokens")
		if input < cache {
			errs = append(errs, fmt.Sprintf("harness %s: span %q input_tokens %d is below its cache counters %d", name, span.Name(), input, cache))
		}
	}
	return errs
}

// checkResource validates output resource attributes against the canonical
// resource vocabulary and requires service.name on every resource group.
func checkResource(name string, out ptrace.Traces) []string {
	var errs []string
	rss := out.ResourceSpans()
	for i := 0; i < rss.Len(); i++ {
		attrs := rss.At(i).Resource().Attributes()
		for _, key := range requiredResourceKeys {
			if _, ok := attrs.Get(key); !ok {
				errs = append(errs, fmt.Sprintf("harness %s: resource missing required %s", name, key))
			}
		}
		attrs.Range(func(key string, _ pcommon.Value) bool {
			if !IsCanonicalResourceKey(key) {
				errs = append(errs, fmt.Sprintf("harness %s: forbidden resource attribute %s", name, key))
			}
			return true
		})
	}
	return errs
}

func checkSignals(name string, raw RawInput, out ptrace.Traces, signals []Signal) []string {
	rawTotals := map[string]int64{}
	rawPresent := map[string]bool{}
	collectRaw := func(attrs pcommon.Map) {
		attrs.Range(func(key string, value pcommon.Value) bool {
			rawPresent[key] = true
			if n, ok := numericValue(value); ok {
				rawTotals[key] += n
			}
			return true
		})
	}
	rss := raw.Traces.ResourceSpans()
	for i := 0; i < rss.Len(); i++ {
		sss := rss.At(i).ScopeSpans()
		for j := 0; j < sss.Len(); j++ {
			ss := sss.At(j).Spans()
			for k := 0; k < ss.Len(); k++ {
				collectRaw(ss.At(k).Attributes())
			}
		}
	}
	rls := raw.Logs.ResourceLogs()
	for i := 0; i < rls.Len(); i++ {
		sls := rls.At(i).ScopeLogs()
		for j := 0; j < sls.Len(); j++ {
			records := sls.At(j).LogRecords()
			for k := 0; k < records.Len(); k++ {
				collectRaw(records.At(k).Attributes())
			}
		}
	}

	outTotals := map[string]int64{}
	outCount := map[string]bool{}
	for _, span := range spans(out) {
		span.Attributes().Range(func(key string, value pcommon.Value) bool {
			if n, ok := numericValue(value); ok {
				outTotals[key] += n
			}
			outCount[key] = true
			return true
		})
	}

	var errs []string
	for _, sig := range signals {
		if !rawPresent[sig.RawKey] {
			continue
		}
		switch sig.Kind {
		case Sum:
			var rawTotal int64
			if sig.RawField != "" {
				for _, field := range append([]string{sig.RawField}, sig.Plus...) {
					rawTotal += spanBlobTotal(raw.Traces, sig.RawKey, field, sig.RawSpanName)
				}
			} else {
				for _, key := range append([]string{sig.RawKey}, sig.Plus...) {
					if sig.RawSpanName == "" {
						rawTotal += rawTotals[key]
						continue
					}
					for _, span := range spans(raw.Traces) {
						if span.Name() == sig.RawSpanName {
							rawTotal += spanNumericTotal(span, key)
						}
					}
				}
			}
			outTotal := outTotals[sig.CanonicalKey]
			if sig.OutputSpanPrefix != "" {
				outTotal = 0
				for _, span := range spans(out) {
					if !strings.HasPrefix(span.Name(), sig.OutputSpanPrefix) {
						continue
					}
					outTotal += spanNumericTotal(span, sig.CanonicalKey)
				}
			}
			if outTotal != rawTotal {
				errs = append(errs, fmt.Sprintf("harness %s: signal %s sum mismatch for %s: raw total %d, output total %d",
					name, sig.RawKey, sig.CanonicalKey, rawTotal, outTotal))
			}
		case Presence:
			if !outCount[sig.CanonicalKey] {
				errs = append(errs, fmt.Sprintf("harness %s: signal %s present in raw but %s absent from output",
					name, sig.RawKey, sig.CanonicalKey))
			}
		}
	}
	return errs
}

// spanNumericTotal returns the numericValue sum of one attribute across a
// single span's attributes.
func spanNumericTotal(span ptrace.Span, key string) int64 {
	var total int64
	span.Attributes().Range(func(k string, value pcommon.Value) bool {
		if k == key {
			if n, ok := numericValue(value); ok {
				total += n
			}
		}
		return true
	})
	return total
}

// spanBlobTotal sums one member of a JSON-object string attribute across the
// raw spans carrying it, optionally limited to spans with spanName. Members
// coerce like numericValue: numbers truncate, numeric strings parse.
func spanBlobTotal(traces ptrace.Traces, blobKey, field, spanName string) int64 {
	var total int64
	for _, span := range spans(traces) {
		if spanName != "" && span.Name() != spanName {
			continue
		}
		value, ok := span.Attributes().Get(blobKey)
		if !ok || value.Type() != pcommon.ValueTypeStr {
			continue
		}
		var members map[string]any
		if err := json.Unmarshal([]byte(value.Str()), &members); err != nil {
			continue
		}
		switch member := members[field].(type) {
		case float64:
			total += int64(member)
		case string:
			if n, err := strconv.ParseInt(member, 10, 64); err == nil {
				total += n
			}
		}
	}
	return total
}

func spans(traces ptrace.Traces) []ptrace.Span {
	var result []ptrace.Span
	rss := traces.ResourceSpans()
	for i := 0; i < rss.Len(); i++ {
		sss := rss.At(i).ScopeSpans()
		for j := 0; j < sss.Len(); j++ {
			ss := sss.At(j).Spans()
			for k := 0; k < ss.Len(); k++ {
				result = append(result, ss.At(k))
			}
		}
	}
	return result
}

// numericValue coerces numeric-looking attribute values to int64 following
// cursor.Int64Value semantics: ints pass through, doubles truncate, strings
// parse as integers.
func numericValue(v pcommon.Value) (int64, bool) {
	switch v.Type() {
	case pcommon.ValueTypeInt:
		return v.Int(), true
	case pcommon.ValueTypeDouble:
		return int64(v.Double()), true
	case pcommon.ValueTypeStr:
		parsed, err := strconv.ParseInt(v.Str(), 10, 64)
		return parsed, err == nil
	}
	return 0, false
}
