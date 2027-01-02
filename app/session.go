package app

import (
	"errors"
	"fmt"
	"strings"

	"axoncode/agent"
	"axoncode/runner"
	"axoncode/session"
	"axoncode/tools"
)

var ErrNoSession = errors.New("no active session")

func (s *Service) Sessions() []session.ConvInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.Session == nil {
		return nil
	}
	return s.cfg.Session.ListConversations()
}

func (s *Service) sessions() {
	if mgr := s.cfg.Session; mgr != nil {
		s.emit(Update{Kind: "sessions", Sessions: mgr.ListConversations(), State: State{Pending: s.state.Pending}})
	}
}

func (s *Service) ensure() error {
	mgr := s.cfg.Session
	if !s.state.Pending || mgr == nil {
		return nil
	}
	if _, err := mgr.NewConversation(); err != nil {
		return err
	}
	s.state.Pending = false
	mgr.SaveWorkingMode(string(s.state.Working))
	mgr.SaveModelPin(s.state.Pin)
	s.sessions()
	return nil
}

func (s *Service) load() {
	mgr := s.cfg.Session
	h, fallback := runner.LoadHistory(mgr)
	h = runner.ConversationMessages(h)
	summary := mgr.LoadSummary()
	if len(h) > 0 && h[0].Role == "assistant" && strings.HasPrefix(h[0].Content, "## 会话摘要") {
		if summary == "" {
			summary = strings.TrimPrefix(h[0].Content, "## 会话摘要\n")
		}
		h = h[1:]
	}
	h, repair := agent.RepairHistory(h)
	pin := mgr.LoadModelPin()
	if pin == "" {
		pin = ModelPinDefault()
	}
	pin, _ = s.cfg.Models.Selected(pin)
	s.state = State{History: h, Summary: summary, Pin: pin, Mode: s.state.Mode, Working: agent.NormalizeWorkingMode(mgr.LoadWorkingMode())}
	s.state.Task = s.readTask()
	if u := mgr.LoadUsage(); u != nil {
		s.state.Usage = &agent.UsageInfo{PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, PromptCacheHitTokens: u.PromptCacheHitTokens, PromptCacheMissTokens: u.PromptCacheMissTokens}
	}
	s.generation++
	s.shadowPct = 0
	s.emit(Update{Kind: "loaded", State: s.snapshot()})
	if fallback && len(h) > 0 {
		s.notice("已从消息日志恢复历史")
	}
	if repair.Any() {
		s.notice(fmt.Sprintf("历史已修复，补全 %d 条、丢弃 %d 条", repair.Filled, repair.Dropped))
	}
	s.sessions()
}

func (s *Service) NewSession() error             { return s.change("new", "", "") }
func (s *Service) Switch(id string) error        { return s.change("switch", id, "") }
func (s *Service) Delete(id string) error        { return s.change("delete", id, "") }
func (s *Service) Rename(id, title string) error { return s.change("rename", id, title) }
func (s *Service) change(op, id, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.busy() {
		return runner.ErrBusy
	}
	mgr := s.cfg.Session
	if mgr == nil {
		return ErrNoSession
	}
	if s.progressTimer != nil {
		s.saveTask()
	}
	if op == "rename" && id == "" {
		if err := s.ensure(); err != nil {
			return err
		}
		id = mgr.CurrentConversation()
	}
	switch op {
	case "new":
		if s.state.Pending {
			s.state.History = nil
			s.emit(Update{Kind: "loaded", State: s.snapshot()})
			return nil
		}
		if _, err := mgr.NewConversation(); err != nil {
			return err
		}
		pin, _ := s.cfg.Models.Selected(ModelPinDefault())
		mgr.SaveModelPin(pin)
		agent.RefreshPreferences(s.cfg.Workspace)
	case "switch":
		if err := mgr.SwitchConversation(id); err != nil {
			return err
		}
	case "rename":
		if err := mgr.RenameConversation(id, title); err != nil {
			return err
		}
		s.sessions()
		return nil
	case "delete":
		current := mgr.CurrentConversation() == id && !s.state.Pending
		if err := mgr.DeleteConversation(id); err != nil {
			return err
		}
		if !current {
			s.sessions()
			return nil
		}
	}
	s.load()
	return nil
}

func (s *Service) Undo() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy() || s.closed {
		return "", runner.ErrBusy
	}
	for i := len(s.state.History) - 1; i >= 0; i-- {
		if msg := s.state.History[i]; msg.Role == "user" {
			h := s.state.History[:i]
			if mgr := s.cfg.Session; mgr != nil && !s.state.Pending {
				if err := mgr.SaveGob("history.gob", h); err != nil {
					return "", err
				}
				mgr.ClearShadow()
			}
			s.state.History = h
			s.state.Task = Task{}
			s.state.Usage = nil
			s.saveTask()
			s.generation++
			s.shadowPct = 0
			s.emit(Update{Kind: "loaded", State: s.snapshot()})
			return msg.Content, nil
		}
	}
	return "", errors.New("没有可撤销的消息")
}

// SetControl validates changes at the same boundary for all interactive clients.
func (s *Service) SetControl(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.busy() && key != "lang" {
		return runner.ErrBusy
	}
	mgr := s.cfg.Session
	if s.state.Pending {
		mgr = nil
	}
	invalid := fmt.Errorf("invalid %s: %q", key, value)
	switch key {
	case "routing":
		if role, entry := s.cfg.Models.Selected(value); role != value || entry.Model == "" {
			return invalid
		}
		s.state.Pin = value
		if mgr != nil {
			mgr.SaveModelPin(value)
		}
		if ModelPinDefault() != value {
			UpdateSettings(func(m *Preferences) { m.ModelPin = value })
		}
	case "working_mode":
		mode := agent.NormalizeWorkingMode(value)
		if string(mode) != value && value != "kp" && value != "sp" && value != "spec" {
			return invalid
		}
		value = string(mode)
		s.state.Working = mode
		if mgr != nil {
			mgr.SaveWorkingMode(value)
		}
	case "mode":
		mode := agent.AgentMode(value)
		if mode != agent.AgentMode_Auto && mode != agent.AgentMode_Review && mode != agent.AgentMode_Plan {
			return invalid
		}
		s.state.Mode = mode
	case "sandbox":
		mode := tools.SandboxMode(value)
		switch mode {
		case tools.SandboxDocker:
			if err := tools.DockerAvailable(); err != nil {
				return err
			}
		case tools.SandboxNative, tools.SandboxOff:
		default:
			return invalid
		}
		tools.SetSandboxMode(mode)
		UpdateSettings(func(m *Preferences) {
			m.Sandbox = value
			if mode == tools.SandboxDocker {
				m.SandboxDockerImage = tools.SandboxDockerImage()
			}
		})
	case "lang":
		if value != "zh" && value != "en" {
			return invalid
		}
		UpdateSettings(func(m *Preferences) { m.Lang = value })
	default:
		return invalid
	}
	s.emit(Update{Kind: key, Text: value, State: s.snapshot()})
	return nil
}

func (s *Service) SetDockerImage(image string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.busy() {
		return runner.ErrBusy
	}
	tools.SetSandboxDockerImage(image)
	return nil
}
