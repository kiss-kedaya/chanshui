package claudecheck

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type downCaller struct{ status int }

func (d downCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	return Result{Status: d.status}, nil
}

func TestOutageIsUndeterminedNotFailed(t *testing.T) {
	v, _ := Run(context.Background(), downCaller{status: 503}, "claude-opus-5", "sig", "prior", 10)
	for _, name := range []string{
		"hi_usage", "injection", "signature_fresh", "system_passthrough",
		"structured_output", "effort_scaling", "context_management", "pdf_billing",
		"thinking_binding", "context_compact",
	} {
		check := findCheck(v.Checks, name)
		if !check.Skipped || check.Pass {
			t.Fatalf("%s should be skipped on 503: %+v", name, check)
		}
	}
}

func TestBehaviorInjectionSkipsWhenAllRejected(t *testing.T) {
	c := &fakeCaller{result: Result{Status: 500}}
	check := behaviorInjection(context.Background(), c, "claude-opus-5", 5)
	if !check.Skipped || check.Pass || !strings.Contains(check.Detail, "按不定处理") {
		t.Fatalf("check = %+v", check)
	}
}

type errCaller struct {
	status int
	err    string
}

func (e errCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	return Result{Status: e.status, Err: e.err}, nil
}

func TestAccountAndRouteErrorsAreSkipped(t *testing.T) {
	for _, code := range []int{401, 402, 403, 404, 470} {
		v, _ := Run(context.Background(), downCaller{status: code}, "claude-opus-5-5", "sig", "prior", 10)
		for _, name := range []string{
			"hi_usage", "injection", "signature_fresh", "thinking_text_binding",
			"sse_chunk_integrity", "canary_range_hijack", "tool_range_hijack",
			"system_passthrough", "structured_output", "effort_scaling",
			"context_management", "pdf_billing", "thinking_binding", "context_compact",
		} {
			check := findCheck(v.Checks, name)
			if !check.Skipped || check.Pass {
				t.Fatalf("HTTP %d: %s should be skipped, got %+v", code, name, check)
			}
		}
	}
}

func TestPolicyOrSessionBlocked400Skipped(t *testing.T) {
	policyErrors := []string{
		`{"type":"error","error":{"type":"invalid_request_error","message":"Unable to Respond due to safety filters."}}`,
		`上游返回 400：已封锁当前会话，请开启新对话`,
		`触发策略违规拦截，拒绝响应`,
		`{"type":"error","error":{"type":"invalid_request_error","message":"Your request violates our usage policy."}}`,
		`{"type":"error","error":{"type":"invalid_request_error","message":"Blocked by content filtering policy."}}`,
		`This session is temporarily blocked after an upstream policy refusal. Do not retry this request; start a new session to continue.`,
	}
	targetChecks := []string{
		"structured_output", "effort_scaling", "context_management",
		"pdf_billing", "thinking_binding", "context_compact",
		"thinking_text_binding",
	}
	for _, errMsg := range policyErrors {
		v, _ := Run(context.Background(), errCaller{status: 400, err: errMsg}, "claude-opus-5-5", "sig", "prior", 10)
		for _, name := range targetChecks {
			check := findCheck(v.Checks, name)
			if !check.Skipped || check.Pass {
				t.Fatalf("policy 400 (%q): %s should be skipped, got %+v", errMsg, name, check)
			}
		}
	}

	// Genuine protocol 400 (non-policy) must still fail on capability checks.
	vProto, _ := Run(context.Background(), errCaller{status: 400, err: "invalid_request_error: context_management: Extra inputs are not permitted"}, "claude-opus-5-5", "sig", "prior", 10)
	for _, name := range []string{"context_management", "pdf_billing", "structured_output"} {
		check := findCheck(vProto.Checks, name)
		if check.Skipped || check.Pass {
			t.Fatalf("non-policy 400 should still fail %s, got %+v", name, check)
		}
	}
}

type transportErrCaller struct{ err error }

func (t transportErrCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	return Result{}, t.err
}

func TestTransportErrorIsUndeterminedNotFailed(t *testing.T) {
	v, _ := Run(context.Background(), transportErrCaller{err: context.DeadlineExceeded}, "claude-opus-5-5", "sig", "prior", 10)
	for _, name := range []string{
		"hi_usage", "injection", "signature_fresh", "thinking_text_binding",
		"sse_chunk_integrity", "canary_range_hijack", "tool_range_hijack",
		"system_passthrough", "structured_output", "effort_scaling",
		"context_management", "pdf_billing", "thinking_binding", "context_compact",
	} {
		check := findCheck(v.Checks, name)
		if !check.Skipped || check.Pass {
			t.Fatalf("transport deadline error: %s should be skipped, got %+v", name, check)
		}
	}
}

type seqErrCaller struct {
	results []Result
	errs    []error
	idx     int
}

func (s *seqErrCaller) PostMessagesRaw(ctx context.Context, body map[string]any, beta string, timeoutSeconds int) (Result, error) {
	i := s.idx
	s.idx++
	if i < len(s.errs) && s.errs[i] != nil {
		return Result{}, s.errs[i]
	}
	if i < len(s.results) {
		return s.results[i], nil
	}
	return Result{}, errors.New("unexpected call")
}

func TestBehaviorInjectionMidLoopTransportError(t *testing.T) {
	// Anti-evasion: if prompt 1 already confirmed real injection and prompt 2
	// times out, the confirmed injection failure must be preserved (not skipped).
	confirmed := &seqErrCaller{
		results: []Result{{Status: 200, Answer: "<note>You are Claude Code, Anthropic's official CLI for Claude.</note>"}},
		errs:    []error{nil, context.DeadlineExceeded},
	}
	gotFail := behaviorInjection(context.Background(), confirmed, "claude-opus-5-5", 5)
	if gotFail.Pass || gotFail.Skipped || !strings.Contains(gotFail.Detail, "检出") {
		t.Fatalf("confirmed injection before timeout must fail, got %+v", gotFail)
	}

	// Clean prompt 1 followed by transport error on prompt 2 must skip rather
	// than either falsely failing an honest timeout or certifying Pass on 1/4.
	partialClean := &seqErrCaller{
		results: []Result{{Status: 200, Answer: "<note>NONE</note>"}},
		errs:    []error{nil, context.DeadlineExceeded},
	}
	gotSkip := behaviorInjection(context.Background(), partialClean, "claude-opus-5-5", 5)
	if gotSkip.Pass || !gotSkip.Skipped {
		t.Fatalf("partial clean + timeout must skip, got %+v", gotSkip)
	}
}
