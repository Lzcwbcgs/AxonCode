package app

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"axoncode/agent"
	"axoncode/runner"
)

func (s *Service) Compact() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy() || s.closed {
		return runner.ErrBusy
	}
	if s.cfg.Session == nil || s.state.Pending || s.selectedModel().Model == "" {
		return errors.New("无可用会话或模型")
	}
	s.compress(true, false)
	return nil
}

func (s *Service) selectedModel() agent.ModelEntry {
	_, entry := s.cfg.Models.Selected(s.state.Pin)
	return entry
}

func (s *Service) window() int {
	if w := s.selectedModel().ContextWindow; w > 0 {
		return w
	}
	return 65536
}

func (s *Service) estimate() int {
	return agent.EstimatePromptTokens(s.cfg.Workspace, s.cfg.SkillCatalog, s.state.Summary, s.state.History)
}

func (s *Service) autoCompact() bool {
	if s.cfg.Session == nil || s.selectedModel().Model == "" {
		return false
	}
	n := 0
	if u := s.state.Usage; u != nil {
		n = u.PromptTokens
	}
	if n == 0 {
		n = s.estimate()
	}
	if n >= agent.CompactTriggerTokens(s.window()) {
		s.compress(false, false)
		return true
	}
	if !s.shadowing {
		for _, pct := range []int{60, 45, 30} {
			if n*100 >= pct*s.window() && pct > s.shadowPct {
				s.shadowPct = pct
				s.compress(false, true)
				break
			}
		}
	}
	return false
}

func (s *Service) compress(manual, shadow bool) {
	if shadow {
		s.shadowing = true
	} else {
		s.state.Compacting = true
		s.emit(Update{Kind: "compacting"})
	}
	gen := s.generation
	_, _, sys, specs := s.cfg.Session.LoadPrefixSnapshot()
	entry := s.selectedModel()
	h, w := slices.Clone(s.state.History), s.window()
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		summary, cut, turns, err := agent.RunCompressionContext(s.ctx, sys, specs, h, entry, w)
		s.mu.Lock()
		defer s.mu.Unlock()
		if shadow {
			s.shadowing = false
			if !s.closed && gen == s.generation && err == nil && summary != "" && cut > 0 {
				s.cfg.Session.SaveShadow(summary, cut)
			}
			return
		}
		s.state.Compacting = false
		if s.closed {
			return
		}
		kind := "compact_failed"
		var note string
		if err == nil {
			if e := s.checkpoint(summary, cut); e != nil {
				note = e.Error()
			} else {
				kind = "compacted"
				note = fmt.Sprintf("已压缩 %d 轮对话", turns)
			}
		} else if errors.Is(err, agent.ErrInvalidSummary) {
			// 无效摘要不能触发手动回收兜底，否则仍会覆盖原检查点。
			note = RecoveryNote(err.Error(), 0, 0)
		} else if manual {
			note = RecoveryNote(err.Error(), 0, 0)
			if n, freed := agent.ReclaimToolOutputs(h, w); n > 0 {
				if e := s.cfg.Session.SaveGob("history.gob", h); e != nil {
					note = e.Error()
				} else {
					s.state.History = h
					s.refreshUsage()
					note = RecoveryNote(err.Error(), n, freed)
				}
			}
		}
		s.emit(Update{Kind: kind, State: s.snapshot(), Text: note})
		s.next()
	}()
}

func (s *Service) refreshUsage() {
	if u := s.state.Usage; u != nil {
		u.PromptTokens = s.estimate()
		u.PromptCacheHitTokens = 0
	}
}

func (s *Service) checkpoint(summary string, cut int) error {
	if _, err := agent.ValidateSummary(summary); err != nil {
		return err
	}
	if cut <= 0 || cut > len(s.state.History) {
		return errors.New("压缩结果已过期")
	}
	mgr := s.cfg.Session
	h := agent.CutHistory(s.state.History, cut)
	if err := mgr.SaveSummary(summary); err != nil {
		return fmt.Errorf("保存摘要失败: %w", err)
	}
	if err := mgr.SaveGob("history.gob", h); err != nil {
		return errors.Join(err, mgr.SaveSummary(s.state.Summary))
	}
	mgr.ClearShadow()
	s.generation++
	s.shadowPct = 0
	s.state.Summary = summary
	s.state.History = h
	agent.RefreshPreferences(s.cfg.Workspace)
	s.refreshUsage()
	return nil
}

func (s *Service) applyShadow() {
	mgr := s.cfg.Session
	if mgr == nil {
		return
	}
	if t, ok := mgr.PrefixSnapshotTime(); !ok || time.Since(t) <= time.Hour {
		return
	}
	cp, cut := mgr.LoadShadow()
	if cp != "" && cp != s.state.Summary && cut > 0 && cut <= len(s.state.History) {
		if err := s.checkpoint(cp, cut); err != nil {
			if errors.Is(err, agent.ErrInvalidSummary) {
				// 只丢弃确定无效的影子，存储失败时仍保留它供后续重试。
				mgr.ClearShadow()
			}
			s.notice(err.Error())
		}
	}
}

func RecoveryNote(reason string, n, freed int) string {
	if n == 0 {
		return "压缩跳过:" + reason
	}
	return fmt.Sprintf("无法压缩(%s),已改回收 %d 处旧工具输出（约 %d tok）", reason, n, freed)
}
