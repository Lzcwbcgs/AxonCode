package web

import (
	"axoncode/agent"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestViewLimit(t *testing.T) {
	h := NewHub("", "", "", "")
	h.Broadcast(Event{Kind: "session_loaded", Messages: make([]Message, viewCount+10)})
	h.Broadcast(Event{Kind: "token", Text: "first"})
	h.Broadcast(Event{Kind: "token", Text: "second"})
	if len(h.snap.Messages) != viewCount || h.snap.Messages[viewCount-1].Content != "firstsecond" {
		t.Fatal("stream cursor")
	}
	large := strings.Repeat("文", fieldBytes)
	for range 32 {
		h.Broadcast(Event{Kind: "tool_call", Name: "a", Args: large})
		h.Broadcast(Event{Kind: "tool_result", Name: "a", Output: large})
	}
	if h.messageBytes > viewBytes || len(h.snap.ToolCalls) > 8 || !utf8.ValidString(h.snap.Messages[0].Output) {
		t.Fatal("oversized view")
	}
	h.replaceHistory([]agent.ChatMessage{{Role: "user", Content: "new"}})
	if len(h.snap.Messages) != 1 || len(h.snap.ToolCalls) != 0 {
		t.Fatal("stale history")
	}
}

func TestIncrementalViewBytes(t *testing.T) {
	h := NewHub("", "", "", "")
	send := func(ev Event) {
		h.Broadcast(ev)
		msgs, calls := 0, 0
		for i := range h.snap.Messages {
			msgs += messageSize(&h.snap.Messages[i])
		}
		for _, c := range h.snap.ToolCalls {
			calls += len(c.ID) + len(c.Name) + len(c.Args) + len(c.Output)
		}
		if h.messageBytes != msgs || h.toolBytes != calls {
			t.Fatalf("%s: %d/%d, want %d/%d", ev.Kind, h.messageBytes, h.toolBytes, msgs, calls)
		}
	}
	send(Event{Kind: "user_message", Text: "input"})
	data := strings.Repeat("x", fieldBytes)
	for range 22 {
		send(Event{Kind: "tool_call", Name: "Read", Args: data})
		send(Event{Kind: "tool_result", Name: "Read", Output: data})
		send(Event{Kind: "token", Text: "reply"})
	}
	send(Event{Kind: "history_replaced", Messages: []Message{{Content: "history"}}})
	send(Event{Kind: "user_message", Text: "next"})
	send(Event{Kind: "session_loaded"})
}
