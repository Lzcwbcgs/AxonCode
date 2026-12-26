package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStreamDataField(t *testing.T) {
	for _, tc := range []struct {
		name, first, second, end, finish string
	}{
		{"spaced", "data: ", "data: ", "data: [DONE]", ""},
		{"unspaced", "data:", "data:", "data:[DONE]", ""},
		{"stop", "data:", "data:", `data:{"error":null,"choices":[{"finish_reason":"stop"}]}`, "stop"},
		{"legacy", "data:", "data:", `data:{"choices":[{"finish_reason":"function_call"}]}`, "function_call"},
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

func TestStreamAbnormalEnd(t *testing.T) {
	const partial = `{"path":"partial`
	const complete = `{"path":"a.txt"}`
	for _, tc := range []struct {
		name, args, end, wantMsg string
		wantEOF                  bool
	}{
		{"partial EOF", partial, "", "", true},
		{"complete EOF", complete, "", "", true},
		{"text EOF", "", "", "", false},
		{"error then DONE", partial, `data:{"choices":[{"finish_reason":"error"}]}` + "\n\ndata:[DONE]", "finish_reason=error", false},
		{"filtered", complete, `data:{"choices":[{"finish_reason":"content_filter"}]}`, "finish_reason=content_filter", false},
		{"server error", complete, `data:{"error":{"message":"failed","code":503}}` + "\n\ndata:[DONE]", `"message":"failed","code":503`, false},
		{"timeout then DONE", partial, `data:{"choices":[{"finish_reason":"timeout"}]}` + "\n\ndata:[DONE]", "timeout", true},
		{"canceled", partial, `data:{"choices":[{"finish_reason":"canceled"}]}`, "canceled", true},
		{"unknown then stop", complete, `data:{"choices":[{"finish_reason":"failure"}]}` + "\n\n" + `data:{"choices":[{"finish_reason":"stop"}]}`, "failure", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := sseServer(t, func(w http.ResponseWriter, _ func(), _ <-chan struct{}) {
				fmt.Fprint(w, `data:{"choices":[{"delta":{"content":"reading"}}]}`+"\n\n")
				if tc.args != "" {
					fmt.Fprintf(w, `data:{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Read","arguments":%q}}]}}]}`+"\n\n", tc.args)
				}
				fmt.Fprint(w, tc.end, "\n\n")
			})
			content, _, calls, _, _, err := streamOnce(t.Context(), "k", url, "m", nil, 100, nil, "", "", make(chan Event, 8))
			if content != "reading" || len(calls) != 0 || (err != nil) != (tc.wantEOF || tc.wantMsg != "") {
				t.Fatalf("content = %q, calls = %+v, err = %v", content, calls, err)
			}
			if errors.Is(err, io.ErrUnexpectedEOF) != tc.wantEOF || (tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg)) {
				t.Fatalf("err = %v, want EOF=%v and message containing %q", err, tc.wantEOF, tc.wantMsg)
			}
		})
	}
}

func TestStreamExploreContinuesSummary(t *testing.T) {
	var requests atomic.Int32
	url := sseServer(t, func(w http.ResponseWriter, _ func(), _ <-chan struct{}) {
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `data:{"choices":[{"delta":{"content":"first "},"finish_reason":"length"}]}`+"\n\n")
			return
		}
		fmt.Fprint(w, `data:{"choices":[{"delta":{"content":"part"},"finish_reason":"stop"}]}`+"\n\n")
	})
	entry := ModelEntry{BaseURL: url, Model: "test", ContextWindow: 65536, MaxTokens: 1024}
	got, err := runExplore(t.Context(), exploreInput{Entry: entry, Task: "test"})
	if err != nil || got != "first part" || requests.Load() != 2 {
		t.Fatalf("summary = %q, requests = %d, err = %v", got, requests.Load(), err)
	}
}

func TestStreamExploreTruncationLimit(t *testing.T) {
	var requests atomic.Int32
	url := sseServer(t, func(w http.ResponseWriter, _ func(), _ <-chan struct{}) {
		if requests.Add(1) > maxGateNudges+1 {
			return
		}
		fmt.Fprint(w, `data:{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"Read","arguments":"{}"}}]},"finish_reason":"length"}]}`+"\n\n")
		fmt.Fprint(w, `data:{"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\ndata:[DONE]\n\n")
	})
	entry := ModelEntry{BaseURL: url, Model: "test", ContextWindow: 65536, MaxTokens: 1024}
	_, err := runExplore(t.Context(), exploreInput{Entry: entry, Task: "test"})
	if !errors.Is(err, errTruncatedToolLoop) || requests.Load() != maxGateNudges+1 {
		t.Fatalf("requests = %d, err = %v", requests.Load(), err)
	}
}

func TestStreamTruncatedToolRetry(t *testing.T) {
	for _, tc := range []struct {
		name, end string
		explore   bool
	}{
		{"main length", `{"choices":[{"delta":{},"finish_reason":"length"}]}`, false},
		{"explore length", `{"choices":[{"delta":{},"finish_reason":"length"}]}`, true},
		{"explore usage", `{"choices":[],"usage":{"completion_tokens":1024}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if requests.Add(1) == 1 {
					fmt.Fprint(w, `data:{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Read","arguments":"{}"}}]}}]}`+"\n\ndata:", tc.end, "\n\ndata:[DONE]\n\n")
					return
				}
				var req struct {
					Messages []struct {
						Role, Content string
						ToolCalls     []ToolCall `json:"tool_calls"`
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				for _, m := range req.Messages {
					if len(m.ToolCalls) > 0 || m.Role == "tool" {
						t.Error("truncated call or tool result in retry history")
					}
				}
				if n := len(req.Messages); n == 0 || !strings.Contains(req.Messages[n-1].Content, truncatedToolNudge) {
					t.Error("missing retry prompt")
				}
				fmt.Fprint(w, `data:{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata:[DONE]\n\n")
			}))
			defer srv.Close()
			entry := ModelEntry{BaseURL: srv.URL, Model: "test", ContextWindow: 65536, MaxTokens: 1024}
			if tc.explore {
				if got, err := runExplore(t.Context(), exploreInput{Entry: entry, Task: "test"}); err != nil || got != "ok" {
					t.Fatalf("explore = %q, err = %v", got, err)
				}
			} else {
				var output strings.Builder
				done := false
				for ev := range StartStream(t.Context(), ModelConfig{Flash: entry}, []ChatMessage{{Role: "user", Content: "test"}}, AgentMode_Auto, t.TempDir(), "", "", "flash", WorkingModeDefault) {
					switch m := ev.(type) {
					case TokenMsg:
						output.WriteString(string(m))
					case StreamDoneMsg:
						done = true
					case ToolCallStartMsg, StreamErrMsg:
						t.Errorf("unexpected event: %+v", m)
					}
				}
				if !done || output.String() != "ok" {
					t.Fatalf("output = %q, done = %v", output.String(), done)
				}
			}
			if requests.Load() != 2 {
				t.Fatalf("requests = %d, want 2", requests.Load())
			}
		})
	}
}
