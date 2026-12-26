package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCompressionRequiresSummaryBody(t *testing.T) {
	history := []ChatMessage{
		{Role: "user", Content: "保留原始约束"},
		{Role: "assistant", Content: "当前模式: plan"},
		{Role: "user", Content: "近期任务"},
		{Role: "assistant", Content: strings.Repeat("recent text ", 200)},
	}
	for _, tc := range []struct{ name, choice, want string }{
		{"empty", `{"message":{"content":""}}`, ""},
		{"whitespace", `{"message":{"content":" \n\t　"}}`, ""},
		{"reasoning", `{"message":{"content":null,"reasoning_content":"thinking"}}`, ""},
		{"only mode", `{"message":{"content":"\n最后模式: auto"}}`, ""},
		{"tool only", `{"message":{"tool_calls":[{}]}}`, ""},
		{"tool with preamble", `{"message":{"content":"准备读取文件","tool_calls":[{}]}}`, ""},
		{"truncated", `{"message":{"content":"partial"},"finish_reason":"length"}`, ""},
		{"no choices", "", ""},
		{"valid", `{"message":{"content":" task summary "},"finish_reason":"stop"}`, "task summary\n最后模式: plan"},
		{"existing mode", `{"message":{"content":"summary\n最后模式: auto"}}`, "summary\n最后模式: auto"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"choices":[%s]}`, tc.choice)
			}))
			defer srv.Close()
			for _, sys := range []string{"", "cached prompt"} {
				got, cut, turns, err := RunCompressionContext(t.Context(), sys, "", history, ModelEntry{BaseURL: srv.URL, Model: "test"}, 1000)
				if tc.want == "" {
					if !errors.Is(err, ErrInvalidSummary) || got != "" || cut != 0 || turns != 0 {
						t.Errorf("system=%q summary=%q cut=%d turns=%d err=%v", sys, got, cut, turns, err)
					}
				} else if err != nil || got != tc.want || cut != 2 || turns != 1 {
					t.Errorf("system=%q summary=%q cut=%d turns=%d err=%v", sys, got, cut, turns, err)
				}
			}
		})
	}
}

func TestInLoopInvalidSummaryKeepsPrefix(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream     bool
			Tools      []json.RawMessage
			ToolChoice string `json:"tool_choice"`
			Messages   []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		switch requests.Add(1) {
		case 1:
			if !req.Stream || req.ToolChoice != "" {
				t.Error("chat tool choice changed")
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"continue"},"finish_reason":"length"}],"usage":{"prompt_tokens":18000}}`+"\n\ndata: [DONE]\n\n")
		case 2:
			if req.Stream || len(req.Tools) == 0 || req.ToolChoice != "none" {
				t.Error("summary request must retain specs and disable tools")
			}
			fmt.Fprint(w, `{"choices":[{"message":{"content":"  "}}]}`)
		case 3:
			if !req.Stream || len(req.Messages) < 2 || !strings.Contains(req.Messages[0].Content, "original-checkpoint") || !strings.Contains(req.Messages[1].Content, "old-prefix") {
				t.Error("lost checkpoint or original history")
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"finished"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	cfg := ModelConfig{Flash: ModelEntry{BaseURL: srv.URL, Model: "test", ContextWindow: 20000, MaxTokens: 256}}
	history := append(replayHistory(), ChatMessage{Role: "user", Content: "continue task"})
	var failures, done int
	for event := range StartStream(t.Context(), cfg, history, AgentMode_Auto, t.TempDir(), "", "original-checkpoint", "flash", WorkingModeDefault) {
		switch m := event.(type) {
		case CompactedMsg:
			t.Error("invalid summary emitted success")
		case CompactFailedMsg:
			failures++
			if !strings.Contains(m.Reason, ErrInvalidSummary.Error()) || !m.Retrying {
				t.Errorf("unexpected failure: %+v", m)
			}
		case StreamErrMsg:
			t.Error(m.Err)
		case StreamDoneMsg:
			done++
		}
	}
	if failures != 1 || done != 1 || requests.Load() != 3 {
		t.Fatalf("failures=%d done=%d requests=%d", failures, done, requests.Load())
	}
}
