package gateway

import "sync/atomic"

// UsageSnapshot summarizes upstream token usage accumulated across one audit run.
type UsageSnapshot struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens"`
	Requests         int `json:"requests"`
}

// UsageTracker records upstream token consumption safely across concurrent probes.
type UsageTracker struct {
	inputTokens      atomic.Int64
	outputTokens     atomic.Int64
	cacheReadTokens  atomic.Int64
	cacheWriteTokens atomic.Int64
	requests         atomic.Int64
}

// Record adds one upstream HTTP call's token counts. InputTokens is expected to
// exclude cache read/write tokens (already normalized for both Messages and
// OpenAI-compatible protocols).
func (u *UsageTracker) Record(in, out, cacheRead, cacheWrite int) {
	if u == nil {
		return
	}
	u.requests.Add(1)
	if in > 0 {
		u.inputTokens.Add(int64(in))
	}
	if out > 0 {
		u.outputTokens.Add(int64(out))
	}
	if cacheRead > 0 {
		u.cacheReadTokens.Add(int64(cacheRead))
	}
	if cacheWrite > 0 {
		u.cacheWriteTokens.Add(int64(cacheWrite))
	}
}

// Snapshot returns the accumulated token counts and request count.
func (u *UsageTracker) Snapshot() UsageSnapshot {
	if u == nil {
		return UsageSnapshot{}
	}
	in := int(u.inputTokens.Load())
	out := int(u.outputTokens.Load())
	cr := int(u.cacheReadTokens.Load())
	cw := int(u.cacheWriteTokens.Load())
	return UsageSnapshot{
		InputTokens:      in,
		OutputTokens:     out,
		CacheReadTokens:  cr,
		CacheWriteTokens: cw,
		TotalTokens:      in + out + cr + cw,
		Requests:         int(u.requests.Load()),
	}
}

func (c *Client) recordUsage(in, out, cacheRead, cacheWrite int) {
	if c == nil || c.Usage == nil {
		return
	}
	c.Usage.Record(in, out, cacheRead, cacheWrite)
}
