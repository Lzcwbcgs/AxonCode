package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"axoncode/agent"
	"axoncode/runner"
	"axoncode/session"
)

// Keep enough older tool output to exercise the manual reclaim fallback.
func compressionHistory() []agent.ChatMessage {
	h := []agent.ChatMessage{{Role: "user", Content: "original constraint"}, {Role: "assistant", Content: "当前模式: plan"}}
	for i := range 6 {
		id := fmt.Sprintf("tool-%d", i)
		call := agent.ToolCall{ID: id, Type: "function", Function: agent.ToolCallFunc{Name: "Read", Arguments: `{"path":"test"}`}}
		h = append(h, agent.ChatMessage{Role: "assistant", ToolCalls: []agent.ToolCall{call}}, agent.ChatMessage{Role: "tool", ToolCallID: id, Content: strings.Repeat("old output ", 200)})
	}
	return append(h, agent.ChatMessage{Role: "user", Content: "recent question"}, agent.ChatMessage{Role: "assistant", Content: strings.Repeat("recent answer ", 500)})
}

func TestCompressionCheckpointReload(t *testing.T) {
	const window = 4000
	history := compressionHistory()
	if n, _ := agent.ReclaimToolOutputs(cloneHistory(history), window); n == 0 {
		t.Fatal("test needs reclaimable history")
	}
	for _, warm := range []bool{false, true} {
		for _, tc := range []struct {
			name, message    string
			valid, automatic bool
		}{
			{"empty", `{"content":""}`, false, false},
			{"whitespace", `{"content":" \n\t"}`, false, false},
			{"tool", `{"tool_calls":[{"id":"x"}]}`, false, false},
			{"formatted mode", `{"content":"- **最后模式** : auto"}`, false, false},
			{"automatic", `{"content":null}`, false, true},
			{"placeholders", `{"content":"## 任务目标：无\n## 当前进度：N/A\n1.\n最后模式: plan"}`, false, false},
			{"numbered template", `{"content":"1、任务目标：无\n2、当前进度：无\n最后模式: plan"}`, false, false},
			{"fullwidth template", `{"content":"**总结**：暂无\n１．任务目标：无\n二.当前进度：无\n【三】最后模式：auto"}`, false, false},
			{"automatic numbered template", `{"content":"## 总结\n一、任务目标：暂无\n二、当前进度：**None**\n> （三）最后模式：auto"}`, false, true},
			{"valid", `{"content":"updated checkpoint"}`, true, false},
		} {
			t.Run(fmt.Sprintf("warm=%t/%s", warm, tc.name), func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					fmt.Fprintf(w, `{"choices":[{"message":%s}]}`, tc.message)
				}))
				defer srv.Close()
				s := testService(t, srv.URL)
				s.state.Pin = "pro"
				s.cfg.Models.Pro = agent.ModelEntry{Model: "pro", ContextWindow: window, BaseURL: srv.URL}
				mgr := s.cfg.Session
				s.state.History = cloneHistory(history)
				s.state.Summary = "original checkpoint"
				if err := mgr.SaveGob("history.gob", history); err != nil {
					t.Fatal(err)
				}
				if err := mgr.SaveSummary(s.state.Summary); err != nil {
					t.Fatal(err)
				}
				mgr.SaveShadow("prior shadow", 2)
				if warm {
					mgr.SavePrefixSnapshot("sig", "pro", "cached prompt", `[{"type":"function","function":{"name":"Read"}}]`)
				}
				versions := map[string]os.FileInfo{}
				for _, name := range []string{"summary", "history.gob", "shadow", "state.json"} {
					path := filepath.Join(mgr.RootDir(), name)
					f, err := os.Open(path)
					if err != nil {
						t.Fatal(err)
					}
					info, err := f.Stat()
					f.Close()
					if err != nil {
						t.Fatal(err)
					}
					versions[path] = info
				}
				sub := s.Subscribe()
				if tc.automatic {
					s.mu.Lock()
					triggered := s.autoCompact()
					s.mu.Unlock()
					if !triggered {
						t.Fatal("automatic compression did not start")
					}
				} else if err := s.Compact(); err != nil {
					t.Fatal(err)
				}
				waitIdle(t, s)
				sub.Close()
				var success, failed int
				for {
					u, ok := sub.Next()
					if !ok {
						break
					}
					switch u.Kind {
					case "compacted":
						success++
					case "compact_failed":
						failed++
						if !strings.Contains(u.Text, agent.ErrInvalidSummary.Error()) {
							t.Error(u.Text)
						}
					}
				}
				restored, err := session.New(s.cfg.Workspace)
				if err != nil {
					t.Fatal(err)
				}
				wantHistory, wantSummary := history, "original checkpoint"
				if tc.valid {
					if success != 1 || failed != 0 {
						t.Fatalf("success=%d failed=%d", success, failed)
					}
					wantHistory = history[len(history)-2:]
					wantSummary = "updated checkpoint\n最后模式: plan"
					if shadow, cut := restored.LoadShadow(); shadow != "" || cut != 0 {
						t.Fatal("stale shadow after commit")
					}
				} else {
					if success != 0 || failed != 1 {
						t.Fatalf("success=%d failed=%d", success, failed)
					}
					if shadow, cut := restored.LoadShadow(); shadow != "prior shadow" || cut != 2 {
						t.Fatal("shadow changed")
					}
					for path, before := range versions {
						after, err := os.Stat(path)
						if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
							t.Errorf("rewritten: %s", path)
						}
					}
				}
				st := s.Snapshot()
				disk, fallback := runner.LoadHistory(restored)
				if fallback || !reflect.DeepEqual(disk, wantHistory) || !reflect.DeepEqual(st.History, wantHistory) || st.Summary != wantSummary || restored.LoadSummary() != wantSummary {
					t.Fatalf("memory=(%q,%d) disk=(%q,%d) want=(%q,%d)", st.Summary, len(st.History), restored.LoadSummary(), len(disk), wantSummary, len(wantHistory))
				}
			})
		}
	}
}

func TestInvalidShadowCannotReplaceCheckpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":" "}}]}`)
	}))
	defer srv.Close()
	s := testService(t, srv.URL)
	s.state.Pin = "pro"
	s.cfg.Models.Pro = agent.ModelEntry{Model: "pro", ContextWindow: 4000, BaseURL: srv.URL}
	s.state.History = compressionHistory()
	s.state.Summary = "original"
	mgr := s.cfg.Session
	mgr.SaveShadow("existing", 2)
	s.mu.Lock()
	s.compress(false, true)
	s.mu.Unlock()
	s.workers.Wait()
	if cp, cut := mgr.LoadShadow(); cp != "existing" || cut != 2 {
		t.Fatal("invalid response replaced shadow")
	}
	mgr.SaveShadow("- **最后模式**: auto", 2)
	mgr.SavePrefixSnapshot("sig", "pro", "old system", "[]")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(mgr.RootDir(), "last_prompt"), old, old); err != nil {
		t.Fatal(err)
	}
	sub := s.Subscribe()
	s.applyShadow()
	if cp, cut := mgr.LoadShadow(); cp != "" || cut != 0 {
		t.Fatalf("invalid shadow still present: %q cut=%d", cp, cut)
	}
	s.applyShadow()
	sub.Close()
	var notices int
	for {
		u, ok := sub.Next()
		if !ok {
			break
		}
		if u.Kind == "notice" && strings.Contains(u.Text, agent.ErrInvalidSummary.Error()) {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("expected one notice, got %d", notices)
	}
	if s.state.Summary != "original" || !reflect.DeepEqual(s.state.History, compressionHistory()) {
		t.Fatal("applied mode-only legacy shadow")
	}
}
