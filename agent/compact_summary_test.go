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

func TestValidateSummaryNumbering(t *testing.T) {
	for _, prefix := range []string{
		"1. ", "1.", "1)", "1、", "一、", "十一、", "(1) ", "(一)", "（1）", "（一）", "二）",
		"1．", "１．", "一.", "一．", "第1、", "第一、", "【一】", "〔１〕", "1，",
		"> - **（二）** ", "## **十一、**", "> 1. （一）", "（３）　",
	} {
		t.Run(prefix, func(t *testing.T) {
			mode := prefix + "**最后模式**：auto"
			for _, summary := range []string{
				prefix, mode, prefix + "任务目标：无\n" + prefix + "当前进度：暂无\n" + mode,
				"## 相关文件：" + prefix + "**None**",
			} {
				if _, err := ValidateSummary(summary); !errors.Is(err, ErrInvalidSummary) {
					t.Errorf("accepted %q", summary)
				}
			}
			if hasMode, err := ValidateSummary(prefix + "任务目标：修\n" + mode); err != nil || !hasMode {
				t.Errorf("numbered body and mode: hasMode=%v, err=%v", hasMode, err)
			}
		})
	}
	for _, summary := range []string{
		"## 总结", "> ## **摘要**", "暂无", "**nOnE**", "## 总结：暂无",
		"总结", "摘要", "**摘要**", "**总结**：暂无", "**总结**：无", "一．摘要：None",
		"最后模式 auto", "一、最后模式 plan",
	} {
		if _, err := ValidateSummary(summary); !errors.Is(err, ErrInvalidSummary) {
			t.Errorf("accepted %q", summary)
		}
	}
	for _, summary := range []string{
		"修", "一", "1", "3.14", "1.2.3", "v2.0.1", "## 已修复", "## 总结：通过", "暂无风险",
		"None 是默认值", "（一）当前进度：3.14", "**总结**：通过", "摘要：保留", "总结完成",
		"第一步完成", "最后模式 auto 已验证", "最后模式 调整中",
	} {
		if _, err := ValidateSummary(summary); err != nil {
			t.Errorf("rejected %q: %v", summary, err)
		}
	}
}

func TestSummaryContentPreservesNumbers(t *testing.T) {
	for _, text := range []string{"3.14", "1.2.3", "v1.2.3", "２.５", "３．１４", "1．2．3", "1，000"} {
		if got := summaryContent("> （一）" + text); got != text {
			t.Errorf("numeric body %q became %q", text, got)
		}
	}
}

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
		{"list mode", `{"message":{"content":"- 最后模式: auto"}}`, ""},
		{"bold mode", `{"message":{"content":"**最后模式**: auto"}}`, ""},
		{"spaced mode", `{"message":{"content":"最后模式 : auto"}}`, ""},
		{"combined mode", `{"message":{"content":"> 1. **最后模式 ：** auto"}}`, ""},
		{"fenced mode", "{\"message\":{\"content\":\"```markdown\\n最后模式: auto\\n```\"}}", ""},
		{"symbols", `{"message":{"content":"---\n***"}}`, ""},
		{"headings", `{"message":{"content":"## 任务目标\n## 当前进度\n最后模式: plan"}}`, ""},
		{"inline heading", `{"message":{"content":"## 任务目标：保留登录约束"}}`, "## 任务目标：保留登录约束\n最后模式: plan"},
		{"inline ascii colon", `{"message":{"content":"## **当前进度**: 完成验证\n最后模式: auto"}}`, "## **当前进度**: 完成验证\n最后模式: auto"},
		{"numbered heading", `{"message":{"content":"## 任务目标 #38"}}`, "## 任务目标 #38\n最后模式: plan"},
		{"empty template", `{"message":{"content":"## 任务目标：\n## 当前进度: \n## 关键决策与取舍\n## 关键事实与约束\n## 相关文件\n## 未决项\n## 下一步"}}`, ""},
		{"placeholder", `{"message":{"content":"无"}}`, ""},
		{"not applicable", `{"message":{"content":"N/A"}}`, ""},
		{"numbered mode", `{"message":{"content":"（一）最后模式：auto"}}`, ""},
		{"numbered placeholders", `{"message":{"content":"1、任务目标：无\n二、当前进度：暂无\n(3) 最后模式: plan"}}`, ""},
		{"fullwidth placeholders", `{"message":{"content":"1．任务目标：无\n2．当前进度：无\n最后模式: plan"}}`, ""},
		{"formatted summary placeholder", `{"message":{"content":"**总结**：暂无"}}`, ""},
		{"fullwidth mode", `{"message":{"content":"**总结**：通过\n１．最后模式：auto"}}`, "**总结**：通过\n１．最后模式：auto"},
		{"mode without colon", `{"message":{"content":"一．任务目标：修\n二．最后模式 auto"}}`, "一．任务目标：修\n二．最后模式 auto"},
		{"mixed numbering", `{"message":{"content":"> **一、任务目标**：修复 v1.2.3\n- （二）**最后模式**：auto"}}`, "> **一、任务目标**：修复 v1.2.3\n- （二）**最后模式**：auto"},
		{"bare number marker", `{"message":{"content":"1."}}`, ""},
		{"placeholder fields", `{"message":{"content":"## 任务目标：无\n## 当前进度\n- **n/a**\n最后模式: auto"}}`, ""},
		{"partial placeholders", `{"message":{"content":"## 任务目标：保留登录约束\n## 未决项：无"}}`, "## 任务目标：保留登录约束\n## 未决项：无\n最后模式: plan"},
		{"end turn", `{"message":{"content":"done"},"finish_reason":"end_turn"}`, "done\n最后模式: plan"},
		{"stop sequence", `{"message":{"content":"done"},"finish_reason":"stop_sequence"}`, "done\n最后模式: plan"},
		{"formatted mode with body", `{"message":{"content":"## 任务目标\n- 保留约束\n- **最后模式** : auto"}}`, "## 任务目标\n- 保留约束\n- **最后模式** : auto"},
		{"one character", `{"message":{"content":"修"}}`, "修\n最后模式: plan"},
		{"max_tokens", `{"message":{"content":"partial"},"finish_reason":"max_tokens"}`, ""},
		{"unknown termination", `{"message":{"content":"partial"},"finish_reason":"unknown"}`, ""},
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

func TestSmallWindowSummaryBudget(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cap, want int
		finish    string
	}{
		{"room for seven sections", 0, 1024, "stop"},
		{"configured cap", 512, 512, "length"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var req chatRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.MaxTokens != tc.want {
					t.Errorf("max_tokens=%d want=%d error=%v", req.MaxTokens, tc.want, err)
				}
				fmt.Fprintf(w, `{"choices":[{"message":{"content":"checkpoint"},"finish_reason":%q}]}`, tc.finish)
			}))
			defer srv.Close()
			history := []ChatMessage{
				{Role: "user", Content: "keep constraint"},
				{Role: "assistant", Content: "work done"},
				{Role: "user", Content: "next"},
				{Role: "assistant", Content: strings.Repeat("recent work ", 1000)},
			}
			entry := ModelEntry{BaseURL: srv.URL, ContextWindow: 8192, MaxTokens: tc.cap}
			for _, sys := range []string{"", "cached prompt"} {
				summary, cut, turns, err := RunCompressionContext(t.Context(), sys, "", history, entry, 8192)
				if tc.finish == "stop" {
					if err != nil || cut != 2 || summary == "" {
						t.Fatalf("summary=%q cut=%d err=%v", summary, cut, err)
					}
				} else if !errors.Is(err, ErrInvalidSummary) || cut != 0 || turns != 0 || summary != "" {
					t.Fatalf("accepted partial summary=%q cut=%d err=%v", summary, cut, err)
				}
			}
			if requests.Load() != 2 {
				t.Fatalf("unexpected retry: %d requests", requests.Load())
			}
		})
	}
	// Tool definitions consume the same context window as messages.
	if got := summaryTokenLimit(8192, ModelEntry{}, nil, strings.Repeat("tool ", 7600)); got != 256 {
		t.Fatalf("increased output budget despite full prompt: %d", got)
	}
}

func TestSummaryToolChoiceFallback(t *testing.T) {
	for _, tc := range []struct {
		name              string
		status            int
		diagnostic, reply string
		wantRequests      int
	}{
		{"unsupported", 400, `{"error":{"message":"unsupported parameter","param":"tool_choice"}}`, `{"content":"checkpoint"}`, 2},
		{"top level message", 400, `{"message":"tool_choice is not supported"}`, `{"content":"checkpoint"}`, 2},
		{"detail", 400, `{"detail":"tool_choice is not supported"}`, `{"content":"checkpoint"}`, 2},
		{"detail location", 400, `{"detail":[{"loc":["body","tool_choice"],"msg":"extra fields not permitted"}]}`, `{"content":"checkpoint"}`, 2},
		{"detail echo", 400, `{"detail":[{"loc":["body","messages"],"msg":"required","input":{"tool_choice":"none"}}]}`, "", 1},
		{"unrelated detail", 400, `{"detail":"context length exceeded","request":{"tool_choice":"none"}}`, "", 1},
		{"still rejects tools", 400, "unknown field tool_choice", `{"content":"prelude","tool_calls":[{}]}`, 2},
		{"unrelated", 400, "context length exceeded", "", 1},
		{"string error with echo", 400, `{"error":"too long","request":{"tool_choice":"none"}}`, "", 1},
		{"echoed request", 400, `{"error":{"message":"too long"},"request":{"tool_choice":"none"}}`, "", 1},
		{"other status", 500, "tool_choice unavailable", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Tools      []json.RawMessage
					ToolChoice string `json:"tool_choice"`
					Messages   []struct{ Content string }
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if len(req.Messages) == 0 || req.Messages[0].Content != "cached prompt" {
					t.Error("lost original prompt")
				}
				if requests.Add(1) == 1 {
					if len(req.Tools) != 1 || req.ToolChoice != "none" {
						t.Error("missing initial tool restrictions")
					}
					http.Error(w, tc.diagnostic, tc.status)
					return
				}
				if req.ToolChoice != "" || len(req.Tools) != 0 {
					t.Error("fallback must omit both tools and tool_choice")
				}
				fmt.Fprintf(w, `{"choices":[{"message":%s}]}`, tc.reply)
			}))
			defer srv.Close()
			specs := `[{"type":"function","function":{"name":"Read"}}]`
			got, cut, _, err := RunCompressionContext(t.Context(), "cached prompt", specs, replayHistory(), ModelEntry{BaseURL: srv.URL}, 20000)
			if requests.Load() != int32(tc.wantRequests) {
				t.Fatalf("got %d requests, want %d", requests.Load(), tc.wantRequests)
			}
			if tc.wantRequests == 1 {
				if err == nil || cut != 0 {
					t.Fatal("unexpected success")
				}
			} else if !strings.Contains(tc.reply, "tool_calls") {
				if err != nil || cut == 0 || !strings.Contains(got, "checkpoint") {
					t.Fatalf("summary=%q cut=%d err=%v", got, cut, err)
				}
			} else if !errors.Is(err, ErrInvalidSummary) || cut != 0 || got != "" {
				t.Fatalf("accepted tool response: %v", err)
			}
		})
	}
}
