// Package runner coordinates a single active Agent or Workflow turn independently of any UI.
package runner

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"axoncode/agent"
	"axoncode/session"
	"axoncode/tools"
	"axoncode/workflow"
)

var ErrBusy = errors.New("a turn is already running")

// Event is delivered in turn order. RequestID identifies an approval or question.
// Resolved events carry the original request metadata with its reply channel removed.
type Event struct {
	Message   agent.Event
	RequestID uint64
	Resolved  bool
}

type Options struct {
	// Interactive enables review and AskUser requests. Non-interactive runs decline them.
	Interactive bool
	// Observe projects events to an additional consumer, such as a Web dashboard.
	// It runs synchronously and must return promptly.
	Observe func(Event)
}

type Request struct {
	Models          agent.ModelConfig
	History         []agent.ChatMessage
	Mode            agent.AgentMode
	Workspace       string
	SkillCatalog    string
	Summary         string
	ForceRole       string
	WorkingMode     agent.WorkingMode
	Session         *session.Manager
	UserText        string
	PrefixSignature string
	historyVersion  *session.HistoryVersion
}

type Runner struct {
	opts                    Options
	mu                      sync.Mutex
	active                  *Turn
	versions                *tools.FileVersions
	conversation, workspace string
	manager                 *session.Manager
}

func New(opts Options) *Runner { return &Runner{opts: opts} }

// Active returns the current turn, including when it is still unwinding after cancellation.
func (r *Runner) Active() *Turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active
}

func (r *Runner) StartChat(ctx context.Context, req Request) (*Turn, error) {
	return r.start(ctx, req, func(ctx context.Context) <-chan agent.Event {
		if r.opts.Interactive {
			ctx = agent.WithInteractivePrompts(ctx)
		}
		return agent.StartStream(ctx, req.Models, req.History, req.Mode, req.Workspace,
			req.SkillCatalog, req.Summary, req.ForceRole, req.WorkingMode)
	})
}

func (r *Runner) StartWorkflow(ctx context.Context, req Request, script *workflow.Script, args any) (*Turn, error) {
	return r.start(ctx, req, func(ctx context.Context) <-chan agent.Event {
		return agent.StartWorkflow(ctx, req.Models, req.History, req.Mode, req.Workspace, req.SkillCatalog, script, args)
	})
}

type Turn struct {
	ctx    context.Context
	cancel context.CancelFunc
	events chan Event

	mu      sync.Mutex
	pending *request
}

func (t *Turn) Events() <-chan Event { return t.events }

func (t *Turn) Cancel() { t.cancel() }

type request struct {
	id     uint64
	review bool
	answer chan response
	done   <-chan struct{}
}

func (p *request) expired() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

type response struct {
	approve bool
	answer  string
}

var nextRequestID atomic.Uint64

func (t *Turn) Review(id uint64, approve bool) bool {
	return t.respond(id, true, response{approve: approve})
}

func (t *Turn) Answer(id uint64, answer string) bool {
	return t.respond(id, false, response{answer: answer})
}

func (t *Turn) respond(id uint64, review bool, answer response) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	pending := t.pending
	if pending == nil || pending.id != id || pending.review != review || t.ctx.Err() != nil {
		return false
	}
	if pending.expired() {
		return false
	}
	t.pending = nil
	pending.answer <- answer
	// Cancellation can race with enqueueing the answer.
	return t.ctx.Err() == nil && !pending.expired()
}

func (r *Runner) start(ctx context.Context, req Request, produce func(context.Context) <-chan agent.Event) (*Turn, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil {
		return nil, ErrBusy
	}
	var conversation string
	if req.Session != nil {
		conversation = req.Session.CurrentConversation()
	}
	if r.versions == nil || r.manager != req.Session || r.conversation != conversation || r.workspace != req.Workspace {
		r.versions = new(tools.FileVersions)
		r.manager, r.conversation, r.workspace = req.Session, conversation, req.Workspace
	}
	ctx = tools.WithCommandTurn(tools.WithFileVersions(ctx, r.versions))
	ctx, cancel := context.WithCancel(ctx)
	t := &Turn{ctx: ctx, cancel: cancel, events: make(chan Event, 128)}
	store := newTurnStore(req)
	r.active = t
	go r.run(t, store, produce(ctx))
	return t, nil
}

func (r *Runner) run(t *Turn, store *turnStore, source <-chan agent.Event) {
	defer t.cancel()
	defer close(t.events)

	// Keep draining after cancel so the producer and its workflow workers can exit.
	var terminal agent.Event
	for msg := range source {
		if t.ctx.Err() != nil || terminal != nil {
			continue
		}
		switch msg := msg.(type) {
		case agent.StreamDoneMsg, agent.StreamErrMsg:
			terminal = msg
		case agent.ToolCallStartMsg:
			reply, done := msg.ReviewCh, msg.ReviewDone
			msg.ReviewCh, msg.ReviewDone = nil, nil
			if reply == nil {
				r.publish(t, Event{Message: msg})
			} else if answer, ok := r.await(t, msg, true, done); ok {
				reply <- answer.approve
			}
		case agent.AskUserMsg:
			reply := msg.ResponseCh
			msg.ResponseCh = nil
			if answer, ok := r.await(t, msg, false, nil); ok {
				reply <- answer.answer
			}
		case agent.CompactedMsg:
			// A failed checkpoint must not replace the frontend's recoverable history.
			store.apply(msg)
			if store.summaryErr != nil {
				t.cancel()
				continue
			}
			r.publish(t, Event{Message: msg})
		default:
			if r.publish(t, Event{Message: msg}) {
				store.apply(msg)
			}
		}
	}

	store.flushUsage()
	if store.summaryErr != nil {
		terminal = agent.StreamErrMsg{Err: store.summaryErr}
	} else if err := t.ctx.Err(); err != nil {
		terminal = agent.StreamErrMsg{Err: err}
	} else if terminal == nil {
		terminal = agent.StreamErrMsg{Err: errors.New("agent stream ended without a result")}
	}
	if _, ok := terminal.(agent.StreamDoneMsg); ok {
		if err := store.finish(); err != nil {
			terminal = agent.StreamErrMsg{Err: err}
		}
	}
	if _, ok := terminal.(agent.StreamDoneMsg); ok && t.ctx.Err() == nil {
		tools.CompleteCommandTurn(t.ctx)
	}
	final := Event{Message: terminal}
	r.observe(final)
	r.mu.Lock()
	r.active = nil
	r.mu.Unlock()
	select {
	case t.events <- final:
	case <-t.ctx.Done():
		// The front end may have quit. Make room for the terminal event without blocking.
		select {
		case t.events <- final:
		default:
			select {
			case <-t.events:
			default:
			}
			t.events <- final
		}
	}
}

func (r *Runner) await(t *Turn, msg agent.Event, review bool, done <-chan struct{}) (response, bool) {
	// A queued child request can expire while another review is open.
	pending := &request{done: done, review: review}
	if pending.expired() {
		return response{}, false
	}
	if !r.opts.Interactive {
		return response{}, r.publish(t, Event{Message: msg}) && !pending.expired()
	}
	pending.id = nextRequestID.Add(1)
	pending.answer = make(chan response, 1)
	t.mu.Lock()
	t.pending = pending
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.pending = nil
		t.mu.Unlock()
	}()
	ev := Event{Message: msg, RequestID: pending.id}
	if !r.publish(t, ev) {
		return response{}, false
	}
	var answer response
	select {
	case answer = <-pending.answer:
	case <-done:
	case <-t.ctx.Done():
		return response{}, false
	}
	// Resolve the UI even when the child was cancelled. If both channels
	// were ready, select alone cannot give cancellation precedence.
	ev.Resolved = true
	if !r.publish(t, ev) || pending.expired() {
		return response{}, false
	}
	return answer, true
}

func (r *Runner) publish(t *Turn, ev Event) bool {
	if t.ctx.Err() != nil {
		return false
	}
	r.observe(ev)
	select {
	case t.events <- ev:
		return true
	case <-t.ctx.Done():
		return false
	}
}

func (r *Runner) observe(ev Event) {
	if r.opts.Observe != nil {
		r.opts.Observe(ev)
	}
}
