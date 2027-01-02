// Package app owns workspace state and drives turns without a frontend event loop.
package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"axoncode/agent"
	"axoncode/runner"
	"axoncode/session"
	"axoncode/workflow"
)

type Input struct {
	Required     string
	Retry        bool
	continuation *Task
	Text         string
	Images       []string
	Workflow     *workflow.Script
	Args         any
	// Draft is an opaque terminal edit buffer, never sent to the model.
	Draft string
}

// Turn exposes only user actions. Service is the sole consumer of runner events.
type Turn interface {
	Cancel()
	Review(uint64, bool) bool
	Answer(uint64, string) bool
}
type queuedInput struct {
	ctx   context.Context
	input Input
}

type State struct {
	History             []agent.ChatMessage
	Summary             string
	Pin                 string
	Mode                agent.AgentMode
	Working             agent.WorkingMode
	Usage               *agent.UsageInfo
	Pending, Compacting bool
	Turn                Turn
	Task
}

type Update struct {
	mailboxSize int // Computed once for all subscribers, including dequeue.
	Retrying    bool
	Flash, Pro  string
	Kind        string
	Text        string
	State       State
	Input       Input
	Event       runner.Event
	Sessions    []session.ConvInfo
	Queue       []string
}

type Service struct {
	progressTimer         *time.Timer
	children              map[uint64]context.CancelFunc
	nextChild             uint64
	current               Input
	turnCtx               context.Context
	usedTool              bool
	ctx                   context.Context
	cancel                context.CancelFunc
	waiting               *Update
	stopProbe             context.CancelFunc
	mu                    sync.Mutex
	run                   *runner.Runner
	cfg                   runner.Request
	state                 State
	queue                 []queuedInput
	listeners             map[*Subscription]struct{}
	closed                bool
	workers               sync.WaitGroup
	generation, shadowPct int
	shadowing             bool
	historyBytes          int
}

// New accepts an optional session. A nil session is suitable for one-shot exec.
func New(cfg runner.Request, interactive, pending bool) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{ctx: ctx, cancel: cancel, run: runner.New(runner.Options{Interactive: interactive}), cfg: cfg, listeners: make(map[*Subscription]struct{})}
	s.state = State{History: cloneHistory(cfg.History), Summary: cfg.Summary, Pin: cfg.ForceRole, Mode: cfg.Mode, Working: cfg.WorkingMode, Pending: pending}
	if s.state.Pin == "" {
		s.state.Pin = ModelPinDefault()
	}
	s.state.Pin, _ = cfg.Models.Selected(s.state.Pin)
	if s.state.Mode == "" {
		s.state.Mode = agent.AgentMode_Auto
	}
	if s.state.Working == "" {
		s.state.Working = agent.WorkingModeDefault
	}
	return s
}

func (s *Service) Snapshot() State { s.mu.Lock(); defer s.mu.Unlock(); return s.snapshot() }
func (s *Service) snapshot() State {
	st := s.state
	st.History = cloneHistory(st.History)
	st.Children = slices.Clone(st.Children)
	st.Plan = slices.Clone(st.Plan)
	st.Phases = slices.Clone(st.Phases)
	for i := range st.Plan {
		st.Plan[i].DependsOn = slices.Clone(st.Plan[i].DependsOn)
	}
	if st.Usage != nil {
		u := *st.Usage
		st.Usage = &u
	}
	return st
}

func (s *Service) Active() Turn { s.mu.Lock(); defer s.mu.Unlock(); return s.state.Turn }
func (s *Service) Close() {
	s.mu.Lock()
	if s.progressTimer != nil {
		s.saveTask()
	}
	s.closed = true
	s.cancel()
	if s.stopProbe != nil {
		s.stopProbe()
	}
	s.queue = nil
	if t := s.state.Turn; t != nil {
		t.Cancel()
	}
	s.mu.Unlock()
	s.workers.Wait()
	s.mu.Lock()
	for sub := range s.listeners {
		sub.stop()
		delete(s.listeners, sub)
	}
	s.mu.Unlock()
}

func (s *Service) busy() bool { return s.state.Turn != nil || s.state.Compacting }

func (s *Service) Send(ctx context.Context, in Input) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return State{}, context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" && len(in.Images) == 0 {
		return State{}, errors.New("empty message")
	}
	in.Images = slices.Clone(in.Images)
	if s.busy() {
		s.queue = append(s.queue, queuedInput{ctx, in})
		s.publishQueue()
		return s.snapshot(), nil
	}
	if err := s.start(ctx, in); err != nil {
		return State{}, err
	}
	return s.snapshot(), nil
}

func (s *Service) start(ctx context.Context, in Input) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.applyShadow()
	st := &s.state
	req := s.cfg
	req.History = append(cloneHistory(st.History), agent.ChatMessage{Role: "user", Content: ResolveFileMentions(in.Text, req.Workspace), ImagePaths: in.Images, WorkingMode: st.Working})
	req.UserText = in.Text
	req.Mode, req.ForceRole, req.Summary, req.WorkingMode = st.Mode, st.Pin, st.Summary, st.Working
	if req.Session != nil {
		req.PrefixSignature = PrefixSignature(req.Workspace, req.SkillCatalog)
		// Save the submitted question even if cancellation precedes the first token.
		if err := req.SaveSubmittedHistory(); err != nil {
			return err
		}
		if req.Session.ConvTitle() == "" {
			title := []rune(in.Text)
			req.Session.SetConvTitle(string(title[:min(40, len(title))]))
			s.sessions()
		}
	}
	parent := ctx
	ctx = agent.WithChildSupervisor(ctx, s)
	var t *runner.Turn
	var err error
	if in.Workflow != nil {
		t, err = s.run.StartWorkflow(ctx, req, in.Workflow, in.Args)
	} else {
		t, err = s.run.StartChat(ctx, req)
	}
	if err != nil {
		return err
	}
	st.Turn = t
	st.History = cloneHistory(req.History)
	s.historyBytes = historyCost(st.History)
	s.current = in
	s.turnCtx = parent
	s.usedTool = false
	st.Task = Task{Mode: req.Mode, Goal: in.Text, Required: in.Required, Status: "running", Attempt: 1, Workflow: in.Workflow != nil}
	if prev := in.continuation; prev != nil {
		st.Goal = prev.Goal
		st.Required = prev.Required
		st.Attempt = prev.Attempt + 1
	}
	s.saveTask()
	s.emit(Update{Kind: "started", Input: in, State: s.snapshot(), mailboxSize: s.historyBytes + len(in.Text)})
	var outputs []*Subscription
	for sub := range s.listeners {
		if sub.space != nil {
			outputs = append(outputs, sub)
		}
	}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
	events:
		for ev := range t.Events() {
			if token, ok := ev.Message.(agent.TokenMsg); ok {
				for _, sub := range outputs {
					if !sub.waitOutput(ctx, len(token)) && (ctx.Err() != nil || s.ctx.Err() != nil) {
						continue events
					}
				}
			}
			s.accept(t, ev)
		}
	}()
	return nil
}

func (s *Service) accept(t *runner.Turn, ev runner.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := &s.state
	if st.Turn != t {
		return
	}
	u := Update{Kind: "event", Event: ev}
	u.State.Turn = t
	done, failed, canceled := false, false, false
	switch m := ev.Message.(type) {
	case agent.ToolCallStartMsg:
		s.usedTool = true
	case agent.VisionUnsupportedMsg:
		if s.stopProbe != nil {
			s.stopProbe()
		}
		s.setVision(m.Model+"@"+m.BaseURL, false)
	case agent.HistoryUpdateMsg:
		history := runner.ConversationMessages(m.History)
		if m.Appended > 0 && len(history)-m.Appended == len(st.History) {
			s.historyBytes += historyCost(history[len(st.History):])
		} else {
			s.historyBytes = historyCost(history)
		}
		u.mailboxSize = s.historyBytes + historyCost(m.History[:len(m.History)-len(history)])
		st.History = slices.Clone(history)
	case agent.CompactedMsg:
		st.Summary = m.Summary
		s.lowerUsage(m.EstPromptTokens)
		if len(m.History) > 0 {
			st.History = slices.Clone(runner.ConversationMessages(m.History))
			s.historyBytes = historyCost(st.History)
		}
		s.generation++
		s.shadowPct = 0
	case agent.ContextReclaimedMsg:
		s.lowerUsage(m.EstPromptTokens)
	case agent.UsageMsg:
		st.Usage = &m.Usage
	case agent.PlanCreatedMsg:
		st.Plan = slices.Clone(m.Plans)
		st.PlanKind = m.Kind
		st.Phases = slices.Clone(m.Phases)
		s.saveProgress()
	case agent.TaskStatusMsg:
		for i, p := range st.Plan {
			if p.ID == m.ID {
				if p.Status == m.Status && (m.Summary == "" || p.Summary == m.Summary) {
					continue
				}
				st.Plan[i].Status = m.Status
				if m.Summary != "" {
					st.Plan[i].Summary = m.Summary
				}
				s.saveProgress()
			}
		}
	case agent.StreamDoneMsg:
		done = true
	case agent.StreamErrMsg:
		failed = true
		canceled = errors.Is(m.Err, context.Canceled)
	}
	if ev.RequestID != 0 {
		if ev.Resolved {
			s.waiting = nil
		} else {
			pending := u
			s.waiting = &pending
		}
	}
	if done || failed {
		s.finishTask(&u, done, canceled)
	}
	s.emit(u)
	if done || failed {
		s.sessions()
	}
	if canceled {
		s.queue = nil
		s.publishQueue()
		return
	}
	if done && st.Status == "done" && !s.closed && s.autoCompact() {
		return
	}
	if done || failed {
		s.next()
	}
}

func (s *Service) next() {
	for !s.closed && len(s.queue) > 0 {
		in := s.queue[0]
		s.queue[0] = queuedInput{}
		s.queue = s.queue[1:]
		s.publishQueue()
		err := in.ctx.Err()
		if err == nil {
			err = s.start(in.ctx, in.input)
		}
		if err != nil {
			if in.input.continuation != nil {
				s.emit(Update{Kind: "event", Event: runner.Event{Message: agent.StreamErrMsg{Err: err}}})
			}
			if in.ctx.Err() == nil {
				s.notice(err.Error())
			}
			continue
		}
		break
	}
}

func (s *Service) queued() []string {
	var q []string
	for _, in := range s.queue {
		q = append(q, in.input.Text)
	}
	return q
}

func (s *Service) publishQueue() {
	s.emit(Update{Kind: "queued", Queue: s.queued()})
}

func (s *Service) notice(text string) { s.emit(Update{Kind: "notice", Text: text}) }

func (s *Service) Notify(kind, text string) {
	if kind != "show_thinking" && kind != "balance" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emit(Update{Kind: kind, Text: text})
}

func (s *Service) lowerUsage(tokens int) {
	if u := s.state.Usage; u != nil && tokens > 0 && tokens < u.PromptTokens {
		u.PromptTokens = tokens
		u.PromptCacheHitTokens = 0
	}
}

func cloneHistory(src []agent.ChatMessage) []agent.ChatMessage {
	h := slices.Clone(src)
	for i := range h {
		h[i].ImagePaths = slices.Clone(h[i].ImagePaths)
		h[i].ToolCalls = slices.Clone(h[i].ToolCalls)
		h[i].ContentParts = slices.Clone(h[i].ContentParts)
		for j, v := range h[i].ContentParts {
			if v.ImageURL != nil {
				img := *v.ImageURL
				h[i].ContentParts[j].ImageURL = &img
			}
		}
	}
	return h
}
