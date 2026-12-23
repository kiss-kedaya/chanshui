package gateway

import (
	"strings"
	"testing"
)

func TestFriendlyErrorKeepsSafeDetail(t *testing.T) {
	got := FriendlyError(200, "SSE stream ended without message_stop sk-abcdefghijklmnopqrstuvwxyz", 4)
	summary, detail, ok := strings.Cut(got, "\n")
	if !ok {
		t.Fatalf("missing detail: %q", got)
	}
	if summary != "上游响应流被提前中断（连接在传输中途结束），可重试（HTTP 200）；已尝试 4 次" {
		t.Fatalf("summary = %q", summary)
	}
	if !strings.Contains(detail, "SSE stream ended") || strings.Contains(detail, "sk-abc") {
		t.Fatalf("detail = %q", detail)
	}
	if strings.Contains(got, "abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("secret leaked: %q", got)
	}
}

func TestFriendlyErrorOmitsEmptyDetail(t *testing.T) {
	got := FriendlyError(400, "   ", 4)
	if strings.Contains(got, "\n") || strings.Contains(got, "已尝试") {
		t.Fatalf("got %q", got)
	}
}

// 5xx 必须说清是上游侧故障，避免用户误判成检测站坏了；次数只出现一次。
func TestFriendlyErrorBlamesUpstreamOn5xx(t *testing.T) {
	got := FriendlyError(500, "new_api_error request failed", 4)
	if !strings.Contains(got, "上游侧故障") || !strings.Contains(got, "非本站问题") {
		t.Fatalf("5xx 未标明上游侧故障: %q", got)
	}
	if strings.Contains(got, "本站或请求参数") {
		t.Fatalf("不该把责任推给本站: %q", got)
	}
	if n := strings.Count(got, "已尝试"); n != 1 {
		t.Fatalf("重试次数应只出现一次，出现 %d 次: %q", n, got)
	}
}

// 503 和 502 这类上游故障同样要归到上游侧。
func TestFriendlyErrorUpstreamAcrossStatuses(t *testing.T) {
	for _, status := range []int{500, 502, 503, 504} {
		got := FriendlyError(status, "upstream exploded", 3)
		if !strings.Contains(got, "上游侧故障") {
			t.Fatalf("HTTP %d 未标明上游侧: %q", status, got)
		}
	}
}

// 流在中途被掐断（HTTP 仍是 200）不能报成上游 5xx，要说成可重试的中断。
func TestFriendlyErrorStreamTruncationIsNotUpstream5xx(t *testing.T) {
	got := FriendlyError(200, "HTTP 200 read: SSE stream ended without message_stop or [DONE]", 4)
	if !strings.Contains(got, "中断") {
		t.Fatalf("断流未单独分类: %q", got)
	}
	if strings.Contains(got, "上游侧故障") {
		t.Fatalf("断流不该报成上游侧故障: %q", got)
	}
}

func TestFriendlyErrorPreservesTrailingRequestIDOnVerbose400(t *testing.T) {
	reqID := "(request id: 202612230116392589301238268d9d6AbCdEf)"
	verbose := "HTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. " + reqID
	got := FriendlyError(400, verbose, 1)
	_, detail, ok := strings.Cut(got, "\n")
	if !ok {
		t.Fatalf("missing detail: %q", got)
	}
	if !strings.Contains(detail, reqID) {
		t.Fatalf("verbose 400 lost trailing request id: %q", detail)
	}
	if strings.HasSuffix(detail, "…") {
		t.Fatalf("335-rune verbose 400 should not be truncated: %q", detail)
	}

	veryLong := "HTTP 400 invalid_request_error " + strings.Repeat("signature context validation guidance ", 14) + "bearer secret-token-value " + reqID
	gotLong := FriendlyError(400, veryLong, 1)
	_, detailLong, ok := strings.Cut(gotLong, "\n")
	if !ok {
		t.Fatalf("missing detail on veryLong: %q", gotLong)
	}
	if len([]rune(detailLong)) > safeDetailMaxRunes {
		t.Fatalf("veryLong detail exceeded cap %d: len=%d %q", safeDetailMaxRunes, len([]rune(detailLong)), detailLong)
	}
	if !strings.HasSuffix(detailLong, "… "+reqID) {
		t.Fatalf("veryLong detail must preserve trailing request id: %q", detailLong)
	}
	if strings.Contains(detailLong, "secret-token-value") {
		t.Fatalf("secret leaked in veryLong detail: %q", detailLong)
	}

	noIDLong := "HTTP 400 invalid_request_error " + strings.Repeat("verbose validation hint ", 22)
	_, detailNoID, ok := strings.Cut(FriendlyError(400, noIDLong, 1), "\n")
	if !ok || !strings.HasSuffix(detailNoID, "…") || len([]rune(detailNoID)) != safeDetailMaxRunes+1 {
		t.Fatalf("expected plain truncation at %d+1 runes, got len=%d %q", safeDetailMaxRunes, len([]rune(detailNoID)), detailNoID)
	}

	sseWrappedLong := `HTTP 400 data: {"error":{"type":"invalid_request_error","message":"` + strings.Repeat("verbose thinking signature check ", 15) + reqID + `"},"type":"error"}`
	_, detailSSE, ok := strings.Cut(FriendlyError(400, sseWrappedLong, 1), "\n")
	if !ok || !strings.HasSuffix(detailSSE, "… "+reqID) || len([]rune(detailSSE)) > safeDetailMaxRunes {
		t.Fatalf("SSE-wrapped verbose 400 must preserve trailing request id within cap: len=%d %q", len([]rune(detailSSE)), detailSSE)
	}
}
