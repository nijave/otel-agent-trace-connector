// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package canonical

import (
	"strconv"

	"go.opentelemetry.io/collector/pdata/pcommon"
)

// AddCacheToInput adds the cache read and write counters to
// gen_ai.usage.input_tokens. The GenAI semantic conventions count cached tokens
// inside input_tokens, so an edge whose wire reports them separately calls this
// once, after writing that wire's counters onto the canonical keys. Double and
// numeric-string values coerce; an unreadable input count is left as it is.
func AddCacheToInput(attrs pcommon.Map) {
	total, ok := count(attrs, "gen_ai.usage.input_tokens")
	if !ok {
		return
	}
	for _, key := range []string{"gen_ai.usage.cache_read.input_tokens", "gen_ai.usage.cache_write.input_tokens"} {
		value, _ := count(attrs, key)
		total += value
	}
	attrs.PutInt("gen_ai.usage.input_tokens", total)
}

// count reads a token counter: ints pass through, doubles truncate, strings
// parse as integers.
func count(attrs pcommon.Map, key string) (int64, bool) {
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
