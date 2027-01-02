package tui

import (
	"context"
	"errors"
	"strings"
	"time"

	"axoncode/agent"
	"axoncode/app"

	tea "charm.land/bubbletea/v2"
)

func (m *model) control(k, v string) bool {
	if err := m.service.SetControl(k, v); err != nil {
		m.appendChat("System", err.Error())
		return false
	}
	return true
}

func (m *model) publish(k, v string) {
	if m.service != nil {
		m.service.Notify(k, v)
	}
}

func (m *model) syncState(st app.State) {
	m.history, m.summary, m.lastUsage = st.History, st.Summary, st.Usage
	m.mode, m.workingMode, m.pendingNewConv = st.Mode, st.Working, st.Pending
	m.restoreModelPin(st.Pin)
}

func (m model) enqueue(raw string) (model, tea.Cmd) {
	text := normalizeNewlines(expandPastedTextRefs(raw, m.pastedTexts))
	if fields := strings.Fields(text); len(fields) > 0 {
		switch strings.ToLower(fields[0]) {
		case "/agents", "/cancel-agent", "/goal", "/resume":
			cmd := m.handleSlashCommand(text)
			return m, cmd
		}
	}
	if _, err := m.service.Send(context.Background(), app.Input{Text: text, Draft: raw}); err != nil {
		m.appendChat("System", err.Error())
	}
	return m, nil
}

func (m *model) send(in app.Input) tea.Cmd {
	st, err := m.service.Send(context.Background(), in)
	if err != nil {
		if m.input.Value() == "" {
			m.input.SetValue(in.Draft)
			m.input.CursorEnd()
			m.syncInputHeight()
		}
		m.appendChat("System", err.Error())
		return nil
	}
	m.attachedImagePaths = nil
	m.pendingNewConv = st.Pending
	return m.spinner.Tick
}

func listen(sub *app.Subscription) tea.Cmd {
	if sub == nil {
		return nil
	}
	return func() tea.Msg {
		u, ok := sub.Next()
		if !ok {
			return nil
		}
		return u
	}
}

func (m model) project(u app.Update) (tea.Model, tea.Cmd) {
	switch u.Kind {
	case "loaded", "resync":
		if u.Kind == "resync" {
			m.reviewPending, m.askPending = false, false
			m.reviewRequestID, m.askRequestID = 0, 0
			m.compacting, m.compactingFG = u.State.Compacting, u.State.Compacting
			m.thinking = u.State.Turn != nil
			m.activeTool = ""
		}
		m.syncState(u.State)
		m.turn = u.State.Turn
		m.streaming = m.turn != nil
		m.plan = nil
		m.planKind = u.State.PlanKind
		if len(u.State.Plan) > 0 {
			m.plan = &planState{items: u.State.Plan, phases: u.State.Phases}
		}
		if m.initialized || len(m.history) > 0 {
			m.resetChatInteraction()
			m.chatContent.Reset()
			rebuildChatFromHistory(m.chatContent, m.history)
			if len(m.history) == 0 {
				m.openWelcomeBanner()
			}
			m.chatViewport.GotoBottom()
		}
		m.initialized = true
	case "started":
		m.syncState(u.State)
		m.pendingInputOriginal = u.Input.Draft
		m.turn = u.State.Turn
		m.status = "thinking"
		m.streaming = true
		m.thinking = true
		m.turnStartedAt = time.Now()
		m.turnInputChars = sumHistoryChars(m.history)
		m.turnOutputChars = 0
		m.turnToolCalls = 0
		m.activeTool = ""
		m.plan = nil
		m.planKind = ""
		m.appendChat("You", u.Input.Text)
		return m, m.spinner.Tick
	case "event":
		if u.State.Turn != m.turn {
			return m, nil
		}
		event := u.Event
		switch ev := event.Message.(type) {
		case agent.ToolCallStartMsg:
			if event.Resolved {
				m.reviewPending = false
				m.reviewRequestID = 0
				m.refreshViewport()
				return m, nil
			}
			m.reviewRequestID = event.RequestID
		case agent.AskUserMsg:
			if event.Resolved {
				m.askPending = false
				m.askRequestID = 0
				m.refreshViewport()
				return m, nil
			}
			m.askRequestID = event.RequestID
		case agent.StreamErrMsg:
			if errors.Is(ev.Err, context.Canceled) {
				return m.finishInterrupted(), nil
			}
		case agent.PrefixSnapshotMsg:
			return m, nil
		}
		return m.Update(event.Message)
	case "skills":
		m.skillCatalog = u.Text
	case "queued":
		m.queuedInput = u.Queue
	case "compacting":
		m.compacting, m.compactingFG = true, true
		return m, m.spinner.Tick
	case "compacted", "compact_failed":
		m.compacting, m.compactingFG = false, false
		m.syncState(u.State)
		if u.Text != "" {
			m.appendChat("System", u.Text)
		}
	case "notice":
		m.appendChat("System", u.Text)
	case "lang":
		if Lang(u.Text) != CurrentLang() {
			SetLang(Lang(u.Text))
			m.invalidateBanner()
		}
	case "routing", "working_mode", "mode", "sandbox":
		m.syncState(u.State)
		m.invalidateBanner()
	default:
		return m, nil
	}
	m.refreshViewport()
	return m, nil
}
