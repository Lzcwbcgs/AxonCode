package app

import (
	"sync"

	"axoncode/agent"
)

const mailboxLimit = 512
const mailboxBytes = 8 << 20

func updateBytes(u Update) int {
	if u.Kind == "resync" {
		return 0
	}
	n := len(u.Text) + len(u.Input.Text)
	for _, q := range u.Queue {
		n += len(q)
	}
	history := u.State.History
	switch m := u.Event.Message.(type) {
	case agent.HistoryUpdateMsg:
		history = m.History
	case agent.CompactedMsg:
		history = m.History
		n += len(m.Summary)
	case agent.PrefixSnapshotMsg:
		n += len(m.SystemPrompt) + len(m.ToolSpecsJSON)
	case agent.TokenMsg:
		n += len(m)
	case agent.ReasoningTokenMsg:
		n += len(m)
	case agent.ToolCallResultMsg:
		n += len(m.Output)
	case agent.ToolCallStartMsg:
		n += len(m.Args)
	}
	for _, msg := range history {
		n += 256 + len(msg.Content) + len(msg.ReasoningContent)
		for _, tc := range msg.ToolCalls {
			n += len(tc.Function.Arguments)
		}
	}
	return n
}

// Each adapter drains its own ordered mailbox. An idle renderer cannot stall
// an approval, another adapter, or the runner's session writes.
type Subscription struct {
	service    *Service
	outputOnly bool
	mu         sync.Mutex
	queue      []Update
	bytes      int
	ready      chan struct{}
	done       chan struct{}
}

func (s *Service) Subscribe() *Subscription { return s.subscribe(false) }
func (s *Service) subscribe(outputOnly bool) *Subscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := &Subscription{service: s, outputOnly: outputOnly, ready: make(chan struct{}, 1), done: make(chan struct{})}
	if s.closed {
		sub.stop()
		return sub
	}
	s.listeners[sub] = struct{}{}
	if outputOnly {
		return sub
	}
	sub.push(Update{Kind: "loaded", State: s.snapshot()})
	if s.waiting != nil {
		sub.push(*s.waiting)
	}
	if len(s.queue) > 0 {
		sub.push(Update{Kind: "queued", Queue: s.queued()})
	}
	if s.state.Compacting {
		sub.push(Update{Kind: "compacting"})
	}
	if s.cfg.Session != nil {
		sub.push(Update{Kind: "sessions", Sessions: s.cfg.Session.ListConversations(), State: State{Pending: s.state.Pending}})
	}
	return sub
}

func (s *Service) emit(u Update) {
	for sub := range s.listeners {
		sub.push(u)
	}
}

func (sub *Subscription) push(u Update) {
	// CLI output must not overflow due to full history or tool payloads it never consumes.
	if sub.outputOnly {
		switch u.Event.Message.(type) {
		case agent.TokenMsg, agent.StreamErrMsg, agent.StreamDoneMsg:
		default:
			return
		}
	}
	sub.mu.Lock()
	// Service.mu is held by the publisher. Restore current state and any
	// pending prompt instead of replaying an arbitrarily old backlog.
	size := updateBytes(u)
	if len(sub.queue) >= mailboxLimit || (sub.bytes > 0 && sub.bytes+size > mailboxBytes) {
		s := sub.service
		st := s.snapshot()
		// Terminal events are delivered after finishTask has detached the turn.
		switch u.Event.Message.(type) {
		case agent.StreamDoneMsg, agent.StreamErrMsg:
			st.Turn = u.State.Turn
		}
		sub.queue = []Update{{Kind: "resync", State: st}}
		if u.Kind == "started" {
			// The snapshot already contains the submitted user message.
			u = Update{Kind: "queued", Queue: s.queued()}
			size = updateBytes(u)
		} else if u.Kind != "queued" {
			sub.queue = append(sub.queue, Update{Kind: "queued", Queue: s.queued()})
		}
		if s.waiting != nil && u.Event.RequestID != s.waiting.Event.RequestID {
			sub.queue = append(sub.queue, *s.waiting)
		}
		sub.bytes = 0
		for _, item := range sub.queue {
			sub.bytes += updateBytes(item)
		}
	}
	sub.queue = append(sub.queue, u)
	sub.bytes += size
	sub.mu.Unlock()
	select {
	case sub.ready <- struct{}{}:
	default:
	}
}

func (sub *Subscription) Next() (Update, bool) {
	for {
		sub.mu.Lock()
		if len(sub.queue) > 0 {
			u := sub.queue[0]
			sub.bytes -= updateBytes(u)
			sub.queue[0] = Update{}
			sub.queue = sub.queue[1:]
			sub.mu.Unlock()
			return u, true
		}
		sub.mu.Unlock()
		select {
		case <-sub.ready:
		case <-sub.done:
			return Update{}, false
		}
	}
}

func (sub *Subscription) stop() { close(sub.done) }
func (sub *Subscription) Close() {
	s := sub.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.listeners[sub]; ok {
		delete(s.listeners, sub)
		sub.stop()
	}
}
