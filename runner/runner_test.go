package runner

import (
	"context"
	"errors"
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
	"axoncode/session"
	"axoncode/workflow"
)

func TestFailedSummaryPreservesRecoverableHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	sess, err := session.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	before := []agent.ChatMessage{{Role: "user", Content: "original"}}
	if err := sess.SaveGob(historyFile, before); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(sess.RootDir(), "summary"), 0700); err != nil {
		t.Fatal(err)
	}
	after := []agent.ChatMessage{{Role: "user", Content: "tail"}}
	source := make(chan agent.Event, 3)
	source <- agent.CompactedMsg{Summary: "checkpoint", History: after}
	source <- agent.HistoryUpdateMsg{History: after}
	source <- agent.StreamDoneMsg{}
	close(source)
	r := New(Options{})
	turn, err := r.start(t.Context(), Request{Session: sess, History: before},
		func(context.Context) <-chan agent.Event { return source })
	if err != nil {
		t.Fatal(err)
	}
	first := <-turn.Events()
	failure, ok := first.Message.(agent.StreamErrMsg)
	if !ok || failure.Err == nil || errors.Is(failure.Err, context.Canceled) {
		t.Fatalf("expected storage error before any history update, got %#v", first)
	}
	if _, open := <-turn.Events(); open {
		t.Fatal("unexpected event after storage error")
	}
	if history, fallback := LoadHistory(sess); fallback || !reflect.DeepEqual(history, before) {
		t.Fatalf("lost original history: %#v", history)
	}
}

func TestWorkflowUsesTheSameTurnAndStorage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	workspace := t.TempDir()
	sess, err := session.New(workspace)
	if err != nil {
		t.Fatal(err)
	}
	r := New(Options{})
	// This checks the completed turn and stored history, not the time taken
	// to compile QuickJS on the first workflow in a race-instrumented process.
	turn, err := r.StartWorkflow(t.Context(), Request{
		Workspace: workspace, Session: sess, UserText: "run report",
		History: []agent.ChatMessage{{Role: "user", Content: "run report"}},
	}, &workflow.Script{
		Name: "report", Source: `export default async function main(args) { return "report complete" }`,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for ev := range turn.Events() {
		switch msg := ev.Message.(type) {
		case agent.TokenMsg:
			output.WriteString(string(msg))
		case agent.StreamErrMsg:
			t.Fatal(msg.Err)
		}
	}
	history, fallback := LoadHistory(sess)
	if !strings.Contains(output.String(), "report complete") || fallback || len(history) != 2 ||
		history[1].Content != output.String() {
		t.Fatalf("workflow output = %q, history = %#v, fallback = %v", output.String(), history, fallback)
	}
}

func TestChatPersistsAndRestoresWithoutFrontend(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	workspace := t.TempDir()
	sess, err := session.New(workspace)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.URL.Path != "/chat/completions" {
			t.Errorf("unexpected endpoint %s %s", req.Method, req.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var observed []Event
	r := New(Options{Observe: func(ev Event) { observed = append(observed, ev) }})
	turn, err := r.StartChat(ctx, Request{
		Models: agent.ModelConfig{Flash: agent.ModelEntry{Model: "mock", BaseURL: srv.URL}},
		Mode:   agent.AgentMode_Auto, ForceRole: "flash", Workspace: workspace,
		History: []agent.ChatMessage{{Role: "user", Content: "question"}},
		Session: sess, UserText: "question", PrefixSignature: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	for ev := range turn.Events() {
		if failure, ok := ev.Message.(agent.StreamErrMsg); ok {
			t.Fatal(failure.Err)
		}
		events = append(events, ev)
	}
	if !reflect.DeepEqual(observed, events) {
		t.Fatal("frontend observer did not receive the same ordered stream")
	}
	if len(events) == 0 {
		t.Fatal("empty turn")
	}
	if _, ok := events[len(events)-1].Message.(agent.StreamDoneMsg); !ok {
		t.Fatalf("last event = %#v", events[len(events)-1])
	}
	reopened, err := session.New(workspace)
	if err != nil {
		t.Fatal(err)
	}
	history, fallback := LoadHistory(reopened)
	if fallback || len(history) != 2 || history[0].Content != "question" || history[1].Content != "hello" {
		t.Fatalf("restored history = %#v, fallback = %v", history, fallback)
	}
	entries := reopened.LoadConversationTurns(2)
	if len(entries) != 2 || entries[0].Content != "question" || entries[1].Content != "hello" {
		t.Fatalf("restored transcript = %#v", entries)
	}
	if sig, model, _, _ := reopened.LoadPrefixSnapshot(); sig != "test" || model != "mock" {
		t.Fatalf("restored prefix = %q, %q", sig, model)
	}
}

func TestDecisionsAreSingleUseAndScopedToRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r := New(Options{Interactive: true})
	review := make(chan bool, 1)
	answer := make(chan string, 1)
	source := make(chan agent.Event, 3)
	source <- agent.ToolCallStartMsg{Name: "Write", ReviewCh: review}
	source <- agent.AskUserMsg{ResponseCh: answer}
	source <- agent.StreamDoneMsg{}
	close(source)
	turn, err := r.start(ctx, Request{}, func(context.Context) <-chan agent.Event { return source })
	if err != nil {
		t.Fatal(err)
	}
	approval := <-turn.Events()
	if approval.RequestID == 0 || approval.Message.(agent.ToolCallStartMsg).ReviewCh != nil {
		t.Fatalf("invalid review event: %#v", approval)
	}
	if turn.Review(approval.RequestID+1, true) || turn.Answer(approval.RequestID, "wrong kind") {
		t.Fatal("unrelated response was applied")
	}
	if !turn.Review(approval.RequestID, true) || turn.Review(approval.RequestID, false) {
		t.Fatal("exactly one review should be accepted")
	}
	if resolved := <-turn.Events(); !resolved.Resolved || resolved.RequestID != approval.RequestID {
		t.Fatalf("review resolution = %#v", resolved)
	}
	ask := <-turn.Events()
	if ask.RequestID == approval.RequestID || ask.Message.(agent.AskUserMsg).ResponseCh != nil {
		t.Fatalf("invalid question event: %#v", ask)
	}
	if !turn.Answer(ask.RequestID, "yes") || turn.Answer(ask.RequestID, "no") {
		t.Fatal("exactly one answer should be accepted")
	}
	for range turn.Events() {
	}
	if !<-review || <-answer != "yes" || r.Active() != nil {
		t.Fatal("decisions were not delivered or active turn did not clear")
	}
}

func TestCancelPendingApprovalRejectsLateResponses(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r := New(Options{Interactive: true})
	reply := make(chan bool, 1)
	turn, err := r.start(ctx, Request{}, func(ctx context.Context) <-chan agent.Event {
		source := make(chan agent.Event, 1)
		source <- agent.ToolCallStartMsg{Name: "Write", ReviewCh: reply}
		go func() {
			<-ctx.Done()
			close(source)
		}()
		return source
	})
	if err != nil {
		t.Fatal(err)
	}
	ask := <-turn.Events()
	if _, err := r.StartChat(ctx, Request{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("overlapping start error = %v", err)
	}
	turn.Cancel()
	if turn.Review(ask.RequestID, true) {
		t.Fatal("approval after cancellation was accepted")
	}
	final := <-turn.Events()
	failure, ok := final.Message.(agent.StreamErrMsg)
	if !ok || !errors.Is(failure.Err, context.Canceled) {
		t.Fatalf("terminal event = %#v", final)
	}
	if _, open := <-turn.Events(); open || r.Active() != nil || len(reply) != 0 {
		t.Fatal("canceled turn retained pending state")
	}
}

func TestNonInteractiveTurnDeclinesRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r := New(Options{})
	review := make(chan bool, 1)
	answer := make(chan string, 1)
	source := make(chan agent.Event, 3)
	source <- agent.ToolCallStartMsg{ReviewCh: review}
	source <- agent.AskUserMsg{ResponseCh: answer}
	source <- agent.StreamDoneMsg{}
	close(source)
	turn, err := r.start(ctx, Request{}, func(context.Context) <-chan agent.Event { return source })
	if err != nil {
		t.Fatal(err)
	}
	for ev := range turn.Events() {
		if ev.RequestID != 0 {
			t.Fatalf("non-interactive request: %#v", ev)
		}
	}
	select {
	case approved := <-review:
		if approved {
			t.Fatal("non-interactive turn approved a protected operation")
		}
	default:
		t.Fatal("review did not receive a response")
	}
	select {
	case response := <-answer:
		if response != "" {
			t.Fatalf("non-interactive answer = %q", response)
		}
	default:
		t.Fatal("question did not receive a response")
	}
}

func TestCancelChildReviewKeepsTurnResponsive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	child, stop := context.WithCancel(ctx)
	defer stop()
	reply, next := make(chan bool, 1), make(chan bool, 1)
	source := make(chan agent.Event, 4)
	source <- agent.ToolCallStartMsg{Name: "KillBash", ReviewCh: reply, ReviewDone: child.Done()}
	source <- agent.ToolCallStartMsg{Name: "Write", ReviewCh: next}
	source <- agent.StreamDoneMsg{}
	close(source)
	r := New(Options{Interactive: true})
	turn, err := r.start(ctx, Request{}, func(context.Context) <-chan agent.Event { return source })
	if err != nil {
		t.Fatal(err)
	}
	first := <-turn.Events()
	stop()
	if turn.Review(first.RequestID, true) {
		t.Fatal("accepted late child approval")
	}
	if ev := <-turn.Events(); !ev.Resolved || ev.RequestID != first.RequestID {
		t.Fatalf("stale prompt: %+v", ev)
	}
	second := <-turn.Events()
	if !turn.Review(second.RequestID, true) {
		t.Fatal("next review blocked")
	}
	for range turn.Events() {
	}
	if len(reply) != 0 || len(next) != 1 || !<-next {
		t.Fatal("wrong approval recipient")
	}
}

func TestCancelledChildDiscardsQueuedApproval(t *testing.T) {
	// Hold publication until both the answer and cancellation are ready.
	// Receiving an answer first must not forward it to the cancelled child.
	for range 32 {
		turn := &Turn{ctx: t.Context(), events: make(chan Event, 2)}
		done := make(chan struct{})
		r := New(Options{Interactive: true, Observe: func(ev Event) {
			if !ev.Resolved {
				if !turn.Review(ev.RequestID, true) {
					t.Fatal("live request rejected")
				}
				close(done)
			}
		}})
		if _, ok := r.await(turn, agent.ToolCallStartMsg{}, true, done); ok {
			t.Fatal("forwarded stale approval")
		}
		first, last := <-turn.events, <-turn.events
		if !last.Resolved || last.RequestID != first.RequestID {
			t.Fatalf("missing resolution: %+v", last)
		}
	}
}

func TestUsageFlushOnError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	m, err := session.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newTurnStore(Request{Session: m})
	for i := 1; i <= 20; i++ {
		s.apply(agent.UsageMsg{Usage: agent.UsageInfo{PromptTokens: i}})
	}
	if u := m.LoadUsage(); u == nil || u.PromptTokens != 1 {
		t.Fatal(u)
	}
	src := make(chan agent.Event, 1)
	src <- agent.StreamErrMsg{Err: errors.New("ended")}
	close(src)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := New(Options{})
	turn := &Turn{ctx: ctx, cancel: cancel, events: make(chan Event, 1)}
	r.run(turn, s, src)
	if u := m.LoadUsage(); u == nil || u.PromptTokens != 20 {
		t.Fatal(u)
	}
}
