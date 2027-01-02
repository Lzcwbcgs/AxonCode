package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"axoncode/agent"
	"axoncode/runner"
)

func TestMailboxLimitRestoresPending(t *testing.T) {
	s := &Service{listeners: map[*Subscription]struct{}{}, waiting: &Update{Kind: "event", Event: runner.Event{RequestID: 42}}}
	sub := s.Subscribe()
	defer sub.Close()
	for range mailboxLimit * 3 {
		sub.push(Update{Kind: "event", Event: runner.Event{Message: agent.TokenMsg("token")}})
	}
	if len(sub.queue) > mailboxLimit || sub.queue[0].Kind != "resync" {
		t.Fatal("unbounded queue")
	}
	sub.push(Update{Text: strings.Repeat("x", mailboxBytes)})
	if sub.queue[2].Event.RequestID != 42 || len(sub.queue) != 4 {
		t.Fatal("lost pending approval")
	}
}

func TestOutputSubscriptionFiltersHistory(t *testing.T) {
	s := &Service{listeners: map[*Subscription]struct{}{}}
	sub := s.subscribe(true)
	defer sub.Close()
	for range mailboxLimit + 1 {
		sub.push(Update{Kind: "event", Event: runner.Event{Message: agent.HistoryUpdateMsg{}}})
	}
	sub.push(Update{Kind: "event", Event: runner.Event{Message: agent.TokenMsg("ok")}})
	if len(sub.queue) != 1 || sub.queue[0].Event.Message != agent.TokenMsg("ok") {
		t.Fatal("lost CLI output")
	}
}

func TestSlowOutputBackpressure(t *testing.T) {
	s := New(runner.Request{}, false, false)
	defer s.Close()
	sub := s.subscribe(true)
	defer sub.Close()
	token := Update{Kind: "event", Event: runner.Event{Message: agent.TokenMsg("x")}}
	for range mailboxLimit {
		sub.push(token)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if sub.waitOutput(ctx, 1) {
		t.Fatal("ignored cancellation while full")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if sub.waitOutput(t.Context(), 1) {
			sub.push(Update{Kind: "event", Event: runner.Event{Message: agent.TokenMsg("y")}})
			sub.push(Update{Kind: "event", Event: runner.Event{Message: agent.StreamDoneMsg{}}})
		}
	}()
	if u, _ := sub.Next(); u.Event.Message != agent.TokenMsg("x") {
		t.Fatal("first token lost")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("producer stalled")
	}
	for range mailboxLimit - 1 {
		if u, _ := sub.Next(); u.Event.Message != agent.TokenMsg("x") {
			t.Fatal("dropped token")
		}
	}
	if u, _ := sub.Next(); u.Event.Message != agent.TokenMsg("y") {
		t.Fatal("last token lost")
	}
	if u, _ := sub.Next(); u.Event.Message != (agent.StreamDoneMsg{}) {
		t.Fatal("terminal event lost")
	}
}

func TestExecSlowPipe(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(t.TempDir())
	const count = mailboxLimit * 3
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for range count {
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
		}
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var out strings.Builder
	err := Execute(ctx, agent.ModelConfig{Flash: agent.ModelEntry{BaseURL: server.URL, Model: "mock"}}, "test", func(s string) {
		if out.Len() == 0 {
			time.Sleep(100 * time.Millisecond)
		}
		out.WriteString(s)
	})
	if err != nil || out.String() != strings.Repeat("x", count) {
		t.Fatal(err, out.Len())
	}
}

func TestMailboxHistoryCostAcrossReplacements(t *testing.T) {
	s := New(runner.Request{}, false, false)
	defer s.Close()
	sub := s.Subscribe()
	defer sub.Close()
	sub.Next()
	turn := &runner.Turn{}
	s.state.Turn = turn
	defer func() { s.state.Turn = nil }()
	history := []agent.ChatMessage{{Role: "system", Content: "prompt"}}
	for i := range 12 {
		history = append(history, agent.ChatMessage{Role: "tool", Content: strings.Repeat("a", i+1)})
		count := 1
		if i == 5 {
			history = history[:2]
			history[1].Content = "reclaimed"
			count = 0
		}
		ev := runner.Event{Message: agent.HistoryUpdateMsg{History: history, Appended: count}}
		s.accept(turn, ev)
		if want := updateBytes(Update{Event: ev}); sub.bytes != want {
			t.Fatalf("event %d cost %d want %d", i, sub.bytes, want)
		}
		sub.Next()
		if sub.bytes != 0 {
			t.Fatal("dequeue leaked budget")
		}
	}
}
