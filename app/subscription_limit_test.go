package app

import (
	"axoncode/agent"
	"axoncode/runner"
	"strings"
	"testing"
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
