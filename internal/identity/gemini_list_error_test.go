package identity

import (
	"context"
	"testing"
)

const googleOutputLimitRefusal = `{"error": {"code": 400, "message": "Unable to submit request because it has a maxOutputTokens value of 123322 but the supported range is from 1 (inclusive) to 65537 (exclusive). Update the value and try again.", "status": "INVALID_ARGUMENT"}}`

func runOutputCapRefusal(model, body string) Verdict {
	return Run(context.Background(), stubClient{chatFn: func(path string, req map[string]any) (RawResponse, error) {
		if mt, _ := req["max_tokens"].(int); mt > 65536 {
			return RawResponse{Status: 400, Body: []byte(body), Err: "HTTP 400"}, nil
		}
		return RawResponse{Status: 200, Body: []byte(`{"usage":{"prompt_tokens":40,"completion_tokens":1}}`)}, nil
	}}, model, Options{})
}

func TestGeminiOutputCapReadsAnErrorListWithOneEntry(t *testing.T) {
	g3 := runOutputCapRefusal("gemini-3.5-flash", "["+googleOutputLimitRefusal+"]")
	if g3.Status != "consistent" || g3.Checks[1].Skipped || !g3.Checks[1].Pass {
		t.Fatalf("expected the refusal to confirm the Gemini 3 output limit, got %+v", g3)
	}

	g4 := runOutputCapRefusal("gemini-4-carbon", "["+googleOutputLimitRefusal+"]")
	if g4.Status != "contradiction" || g4.Checks[1].Skipped || g4.Checks[1].Pass {
		t.Fatalf("expected the refusal to contradict Gemini 4, got %+v", g4)
	}
}

func TestGeminiOutputCapLeavesOtherListsUnread(t *testing.T) {
	for _, body := range []string{
		"[" + googleOutputLimitRefusal + "," + googleOutputLimitRefusal + "]",
		`[{"message": "max_tokens exceeds 65536"}]`,
		`["max_tokens exceeds 65536"]`,
	} {
		v := runOutputCapRefusal("gemini-3.5-flash", body)
		if !v.Checks[1].Skipped {
			t.Errorf("expected %s to stay unread, got %+v", body, v.Checks[1])
		}
	}
}
