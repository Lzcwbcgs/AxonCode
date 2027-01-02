package web

import (
	"strings"
	"unicode/utf8"
)

const viewCount = 2048
const viewBytes = 4 << 20
const fieldBytes = 256 << 10

func viewText(s string) string {
	if len(s) <= fieldBytes {
		return s
	}
	return strings.Clone(prefixUTF8(s, fieldBytes)) + "…"
}
func prefixUTF8(s string, n int) string {
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
func (h *Hub) appendStream(index int, ev *Event) {
	left := fieldBytes - h.stream.Len()
	if left <= 0 {
		ev.Text = ""
		return
	}
	if len(ev.Text) > left {
		ev.Text = prefixUTF8(ev.Text, left) + "…"
	}
	h.stream.WriteString(ev.Text)
	h.snap.Messages[index].Content = h.stream.String()
	h.messageBytes += len(ev.Text)
}
func messageSize(m *Message) int {
	return len(m.Content) + len(m.Args) + len(m.Output) + len(m.Name) + len(m.ID)
}
func (h *Hub) loadTail(messages []Message) {
	if len(messages) > viewCount {
		messages = messages[len(messages)-viewCount:]
	}
	messages = append([]Message(nil), messages...)
	h.messageBytes = 0
	start := len(messages)
	for start > 0 && len(messages)-start < viewCount {
		m := &messages[start-1]
		m.Content = viewText(m.Content)
		m.Args = viewText(m.Args)
		m.Output = viewText(m.Output)
		n := messageSize(m)
		if h.messageBytes+n > viewBytes {
			break
		}
		h.messageBytes += n
		start--
	}
	h.snap.Messages = append([]Message(nil), messages[start:]...)
}
func (h *Hub) trimView(ev *Event) {
	if ev.Kind == "tool_call" || ev.Kind == "tool_result" || ev.Kind == "user_message" {
		h.messageBytes = 0
		for i := range h.snap.Messages {
			h.messageBytes += messageSize(&h.snap.Messages[i])
		}
		calls := h.snap.ToolCalls
		used := 0
		for i := len(calls) - 1; i >= 0; i-- {
			c := &calls[i]
			used += len(c.Args) + len(c.Output) + len(c.Name) + len(c.ID)
			if used > viewBytes || len(calls)-i > viewCount {
				ev.DropTools = i + 1
				clear(calls[:i+1])
				h.snap.ToolCalls = calls[i+1:]
				break
			}
		}
	}
	for len(h.snap.Messages) > viewCount || h.messageBytes > viewBytes {
		h.messageBytes -= messageSize(&h.snap.Messages[0])
		h.snap.Messages[0] = Message{}
		h.snap.Messages = h.snap.Messages[1:]
		ev.DropMessages++
	}
	h.openAssistant = max(-1, h.openAssistant-ev.DropMessages)
	h.openThinking = max(-1, h.openThinking-ev.DropMessages)
}
