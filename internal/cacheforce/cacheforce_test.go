package cacheforce

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeCaller struct{ forced bool }

func hasBlock(body map[string]any) (string, bool) {
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return "", false
	}
	first, _ := msgs[0].(map[string]any)
	blocks, ok := first["content"].([]any)
	if !ok || len(blocks) == 0 {
		return "", false
	}
	block, _ := blocks[0].(map[string]any)
	cc, ok := block["cache_control"].(map[string]any)
	if !ok {
		return "", false
	}
	ttl, _ := cc["ttl"].(string)
	return ttl, true
}

func (f fakeCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	if stream, _ := body["stream"].(bool); !stream {
		return Result{Status: 500, Err: "forced cache probe must stream"}, nil
	}
	if f.forced {
		if _, ok := hasBlock(body); !ok {
			return Result{Status: 200, InputTokens: 2, CacheRead: 7000}, nil
		}
		return Result{Status: 200, InputTokens: 2, CacheRead: 7000}, nil
	}
	ttl, ok := hasBlock(body)
	if !ok {
		return Result{Status: 200, InputTokens: 8000}, nil
	}
	if ttl == "1h" {
		return Result{Status: 200, InputTokens: 2, CacheCreation1h: 7000}, nil
	}
	return Result{Status: 200, InputTokens: 2, CacheCreation5m: 7000}, nil
}

func TestForcedWriteDetected(t *testing.T) {
	v := Run(context.Background(), fakeCaller{forced: true}, "claude-opus-5", 10)
	if v.Forced == nil || !*v.Forced {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestPassthroughKeepsTtl(t *testing.T) {
	v := Run(context.Background(), fakeCaller{}, "claude-opus-5", 10)
	if v.Forced == nil || *v.Forced {
		t.Fatalf("verdict = %+v", v)
	}
	if !strings.Contains(v.Conclusion, "5 分钟档生效") || !strings.Contains(v.Conclusion, "1 小时档生效") {
		t.Fatalf("conclusion = %q", v.Conclusion)
	}
}

func TestTierFlagsOnlyWhenNotForced(t *testing.T) {
	pass := Run(context.Background(), fakeCaller{}, "claude-opus-5", 10)
	if pass.Tier5m == nil || !*pass.Tier5m || pass.Tier1h == nil || !*pass.Tier1h {
		t.Fatalf("passthrough tiers = %v %v", pass.Tier5m, pass.Tier1h)
	}
	forced := Run(context.Background(), fakeCaller{forced: true}, "claude-opus-5", 10)
	if forced.Tier5m != nil || forced.Tier1h != nil {
		t.Fatalf("forced upstream must not report tiers: %v %v", forced.Tier5m, forced.Tier1h)
	}
}

type recordingCaller struct {
	betas      []string
	plainInput int
	plainWrite int
	plainRead  int
}

func (r *recordingCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	r.betas = append(r.betas, beta)
	if _, ok := hasBlock(body); !ok {
		return Result{Status: 200, InputTokens: r.plainInput, CacheCreation5m: r.plainWrite, CacheRead: r.plainRead}, nil
	}
	return Result{Status: 200, InputTokens: 2, CacheCreation5m: 7000}, nil
}

func TestNoDeprecatedExtendedCacheTTLBetaAndLargePlainInputForcedDetection(t *testing.T) {
	// Live report 76f9034c508f8e1a4e3387cdc2fe9dd7: plain.Input=186, w5m=18384.
	rec := &recordingCaller{plainInput: 186, plainWrite: 18384}
	v := Run(context.Background(), rec, "claude-opus-5-5", 10)
	if v.Forced == nil || !*v.Forced {
		t.Fatalf("expected forced=true for input=186 w5m=18384, got %+v", v)
	}
	for i, b := range rec.betas {
		if b != "" {
			t.Fatalf("step %d sent deprecated beta %q, want empty", i, b)
		}
	}

	// Balanced split (input=4000, w5m=4000) does not satisfy cached > input*4 -> stays ambiguous.
	amb := &recordingCaller{plainInput: 4000, plainWrite: 4000}
	vAmb := Run(context.Background(), amb, "claude-opus-5-5", 10)
	if vAmb.Forced != nil {
		t.Fatalf("expected ambiguous Forced==nil for input=4000 w5m=4000, got %+v", vAmb)
	}
}

type errCaller struct{ err error }

func (e errCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	return Result{}, e.err
}

func TestRunWrapsTransportErrorWithFriendlyError(t *testing.T) {
	v := Run(context.Background(), errCaller{err: errors.New(`Post "https://secret-relay.example.com/v1/messages": context deadline exceeded`)}, "claude-opus-5-5", 10)
	if !strings.Contains(v.Error, "上游响应超时") {
		t.Fatalf("v.Error = %q, want FriendlyError timeout summary", v.Error)
	}
	if strings.Contains(v.Error, "secret-relay.example.com") {
		t.Fatalf("v.Error leaked upstream hostname: %q", v.Error)
	}
	if v.Steps == nil {
		t.Fatal("v.Steps must be initialized to non-nil empty slice on early transport error")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if strings.Contains(string(raw), `"steps":null`) || !strings.Contains(string(raw), `"steps":[]`) {
		t.Fatalf("serialized JSON must emit empty array for steps, got: %s", raw)
	}
}
