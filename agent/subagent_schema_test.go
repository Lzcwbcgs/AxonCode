package agent

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"axoncode/tools"
)

func TestStructuredOutputRetry(t *testing.T) {
	orig := streamOnceFn
	defer func() { streamOnceFn = orig }()
	const valid = `{"n":1}`
	in := subAgentInput{Entry: ModelEntry{ContextWindow: 65536, MaxTokens: 512}, FullOutput: true,
		Schema: []byte(`{"type":"object","required":["n"],"properties":{"n":{"type":"integer"}}}`)}
	for _, tc := range []struct {
		name, args, finish string
	}{
		{"truncated tool", valid, "length"},
		{"truncated research", `{"path":`, "length"},
		{"malformed tool", `{"n":`, "tool_calls"},
		{"trailing value", valid + valid, "tool_calls"},
		{"missing field", "{}", "tool_calls"},
		{"wrong type", `{"n":"1"}`, "tool_calls"},
		{"token limit", valid, "tool_calls"},
		{"incomplete body", "", "length"},
		{"unconfirmed body", "", ""},
		{"wrong body", "", "stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			streamOnceFn = func(_ context.Context, _, _, _ string, convo []ChatMessage, maxTokens int, _ []tools.OpenAIToolSpec, _, _ string, _ chan<- Event) (string, string, []ToolCall, string, *UsageInfo, error) {
				calls++
				if calls > 1 {
					for _, msg := range convo {
						if len(msg.ToolCalls) > 0 {
							t.Fatal("invalid call replayed")
						}
					}
					return valid, "", nil, "stop", nil, nil
				}
				var usage *UsageInfo
				if tc.name == "token limit" {
					usage = &UsageInfo{CompletionTokens: maxTokens}
				}
				var callsOut []ToolCall
				if tc.args != "" {
					name := "structured_output"
					if tc.name == "truncated research" {
						name = "Read"
					}
					callsOut = []ToolCall{{Function: ToolCallFunc{Name: name, Arguments: tc.args}}}
				}
				body := valid
				if tc.name == "wrong body" {
					body = `{"x":true}`
				}
				return body, "", callsOut, tc.finish, usage, nil
			}
			res := runSubAgent(t.Context(), in)
			if res.Err != nil || res.Summary != valid || calls != 2 {
				t.Fatalf("res=%+v calls=%d", res, calls)
			}
		})
	}
	calls := 0
	streamOnceFn = fakeStream([]string{`{"n":false}`}, &calls)
	if res := runSubAgent(t.Context(), in); res.Err == nil || res.Summary != "" || calls != maxBadOutputRetries+1 {
		t.Fatalf("exhausted res=%+v calls=%d", res, calls)
	}
}

func TestStructuredBodyDoneWithoutFinish(t *testing.T) {
	url := sseServer(t, func(w http.ResponseWriter, _ func(), _ <-chan struct{}) {
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"[]"}}]}`+"\n\ndata: [DONE]\n\n")
	})
	res := runSubAgent(t.Context(), subAgentInput{Entry: ModelEntry{BaseURL: url, Model: "test"}, Schema: []byte(`{"type":"array"}`), FullOutput: true})
	if res.Err != nil || res.Summary != "[]" {
		t.Fatalf("res=%+v", res)
	}
}
