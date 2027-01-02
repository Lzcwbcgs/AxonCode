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
