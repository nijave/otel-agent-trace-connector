// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package canonical

import "go.opentelemetry.io/collector/pdata/pcommon"

// AddCacheToInput adds the cache read and write counters to
// gen_ai.usage.input_tokens. The GenAI semantic conventions count cached tokens
// inside input_tokens, so an edge whose wire reports them separately calls this
// once, after writing that wire's counters onto the canonical keys.
func AddCacheToInput(attrs pcommon.Map) {
	input, ok := attrs.Get("gen_ai.usage.input_tokens")
	if !ok {
		return
	}
	total := input.Int()
	for _, key := range []string{"gen_ai.usage.cache_read.input_tokens", "gen_ai.usage.cache_write.input_tokens"} {
		if value, ok := attrs.Get(key); ok {
			total += value.Int()
		}
	}
	attrs.PutInt("gen_ai.usage.input_tokens", total)
}
