package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChatToolReplyWithoutExtraContentKeepsRequestBytes(t *testing.T) {
	var sent []byte
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		sent = raw
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer s.Close()

	c := Client{BaseURL: s.URL, Mode: "chat", NoRetry: true}
	call := ToolCall{ID: "call_test", Name: "lookup", Arguments: json.RawMessage(`{"n":1}`)}
	if _, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6-sol", Prompt: "go", ToolReply: &ToolReply{Call: call, Output: "tok-1"}}); err != nil {
		t.Fatal(err)
	}
	want := `{"messages":[{"content":"go","role":"user"},{"content":"","role":"assistant","tool_calls":[{"function":{"arguments":"{\"n\":1}","name":"lookup"},"id":"call_test","type":"function"}]},{"content":"tok-1","role":"tool","tool_call_id":"call_test"}],"model":"gpt-6-sol","stream":false}`
	if string(sent) != want {
		t.Fatalf("request bytes changed:\n got %s\nwant %s", sent, want)
	}
}

func TestResponsesToolReplyWithoutReasoningKeepsRequestBytes(t *testing.T) {
	var sent []byte
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		sent = raw
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`))
	}))
	defer s.Close()

	c := Client{BaseURL: s.URL, Mode: "openai", NoRetry: true}
	call := ToolCall{ID: "call_test", Name: "lookup", Arguments: json.RawMessage(`{"n":1}`), ResponseID: "fc_test", ResponseState: "completed"}
	if _, err := c.CallMessages(context.Background(), CallRequest{Model: "gpt-6-sol", Prompt: "go", ToolReply: &ToolReply{Call: call, Output: "tok-1"}}); err != nil {
		t.Fatal(err)
	}
	want := `{"input":[{"content":"go","role":"user"},{"arguments":"{\"n\":1}","call_id":"call_test","id":"fc_test","name":"lookup","status":"completed","type":"function_call"},{"call_id":"call_test","output":"tok-1","type":"function_call_output"}],"model":"gpt-6-sol","stream":false}`
	if string(sent) != want {
		t.Fatalf("request bytes changed:\n got %s\nwant %s", sent, want)
	}
}
