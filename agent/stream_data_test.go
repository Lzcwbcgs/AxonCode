package agent

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
)

func TestStreamDataField(t *testing.T) {
	for _, tc := range []struct {
		name, first, second, end, finish string
	}{
		{"spaced", "data: ", "data: ", "data: [DONE]", ""},
		{"unspaced", "data:", "data:", "data:[DONE]", ""},
		{"mixed", "data:", "data: ", `data:{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "tool_calls"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := sseServer(t, func(w http.ResponseWriter, flush func(), _ <-chan struct{}) {
				fmt.Fprintf(w, `%s{"choices":[{"delta":{"content":"读","tool_calls":[{"index":1,"id":"c1","function":{"name":"Read","arguments":%q}}]}}]}`+"\n\n", tc.first, `{"path":"a `)
				flush()
				fmt.Fprint(w, ": heartbeat\n\n\n")
				fmt.Fprintf(w, `%s{"choices":[{"delta":{"content":" 文件","tool_calls":[{"index":1,"function":{"arguments":%q}}]}}]}`+"\n\n", tc.second, `b.txt"}`)
				fmt.Fprint(w, tc.first, `{"choices":[],"usage":{"prompt_tokens":7}}`, "\n\n", tc.end, "\n\n")
			})
			ch := make(chan Event, 8)
			content, _, calls, finish, usage, err := streamOnce(t.Context(), "k", url, "m", nil, 100, nil, "", "", ch)
			if err != nil {
				t.Fatal(err)
			}
			if content != "读 文件" || len(ch) != 2 || <-ch != TokenMsg("读") || <-ch != TokenMsg(" 文件") {
				t.Errorf("unexpected content or token events: %q", content)
			}
			want := ToolCall{Index: 1, ID: "c1", Type: "function", Function: ToolCallFunc{Name: "Read", Arguments: `{"path":"a b.txt"}`}}
			if len(calls) != 1 || calls[0] != want {
				t.Errorf("tool calls = %+v, want [%+v]", calls, want)
			}
			if finish != tc.finish || usage == nil || usage.PromptTokens != 7 {
				t.Errorf("finish = %q, usage = %+v", finish, usage)
			}
		})
	}
}

func TestStreamUnexpectedEOFDiscardsToolCalls(t *testing.T) {
	url := sseServer(t, func(w http.ResponseWriter, _ func(), _ <-chan struct{}) {
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":"reading","tool_calls":[{"index":0,"id":"c1","function":{"name":"Read","arguments":%q}}]}}]}`+"\n\n", `{"path":"partial`)
	})
	ch := make(chan Event, 8)
	content, _, calls, _, _, err := streamOnce(t.Context(), "k", url, "m", nil, 100, nil, "", "", ch)
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(calls) != 0 || content != "reading" {
		t.Fatalf("content = %q, tool calls = %+v, err = %v", content, calls, err)
	}
}
