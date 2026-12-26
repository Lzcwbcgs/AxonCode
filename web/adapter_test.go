package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"axoncode/agent"
	"axoncode/app"
	"axoncode/runner"
	"axoncode/session"
)

func TestDashboardWithoutTerminal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	wd := t.TempDir()
	mgr, err := session.New(wd)
	if err != nil {
		t.Fatal(err)
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer model.Close()
	cfg := agent.ModelConfig{Flash: agent.ModelEntry{Model: "mock", BaseURL: model.URL}}
	svc := app.New(runner.Request{Session: mgr, Models: cfg, Workspace: wd, ForceRole: "flash"}, true, false)
	defer svc.Close()
	h := NewHub("mock", "", wd, "zh")
	server := NewServer(h)
	detach := server.Bind(&app.Workspace{Service: svc, Root: wd, Session: mgr, Models: cfg})
	defer detach()
	await := func(check func(Snapshot) bool) {
		t.Helper()
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
			if check(h.SnapshotCopy()) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out: %+v", h.SnapshotCopy())
	}
	server.OnSetMode("review")
	await(func(s Snapshot) bool { return s.Mode == "review" })
	h.Broadcast(Event{Kind: "show_thinking", Text: "on"})
	r := httptest.NewRequest(http.MethodPost, "/api/input?t="+server.token, strings.NewReader(`{"text":"question"}`))
	r.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	server.handleInput(res, r)
	if res.Code != 204 {
		t.Fatal(res.Code)
	}
	await(func(s Snapshot) bool { return s.Streaming && len(s.Messages) == 3 && s.Messages[2].Content == "hello" })
	server.OnInput("second")
	await(func(s Snapshot) bool { return len(s.Queued) == 1 })
	server.OnInterrupt()
	await(func(s Snapshot) bool { return !s.Streaming && len(s.Queued) == 0 })
	if st := svc.Snapshot(); st.Status != "interrupted" || st.Turn != nil {
		t.Fatal("turn not canceled")
	}
	h0, _ := runner.LoadHistory(mgr)
	if len(h0) != 1 || h0[0].Content != "question" {
		t.Fatalf("lost interrupted question: %+v", h0)
	}
	previous := mgr.CurrentConversation()
	server.OnNewSession()
	await(func(s Snapshot) bool { return len(s.Messages) == 0 && len(s.Sessions) > 0 })
	server.OnSwitchSession(previous)
	await(func(s Snapshot) bool {
		return !s.Streaming && len(s.Messages) == 1 && s.Messages[0].Content == "question"
	})
	server.OnInput("follow up")
	await(func(s Snapshot) bool { return s.Streaming && len(s.Messages) == 4 && s.Messages[3].Content == "hello" })
	got := h.SnapshotCopy().Messages
	if got[0].Content != "question" || got[1].Content != "follow up" || got[2] != (Message{Role: "thinking", Content: "thinking"}) {
		t.Fatalf("unexpected messages after switching back: %+v", got)
	}
	server.OnInterrupt()
	await(func(s Snapshot) bool { return !s.Streaming })
}

func TestSkillDeleteTrimsWebInput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".axoncode", "skills", "demo")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("demo"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(NewHub("mock", "", home, "zh"))
	srv.skills = &app.Skills{}
	req := httptest.NewRequest(http.MethodPost, "/api/skill-delete?t="+srv.token, strings.NewReader("{\"name\":\" demo \"}"))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.handleSkillDelete(res, req)
	if _, err := os.Stat(dir); res.Code != http.StatusNoContent || !os.IsNotExist(err) {
		t.Fatalf("delete: HTTP %d, stat: %v", res.Code, err)
	}
}
