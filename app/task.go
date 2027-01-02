package app

import (
	"time"

	"axoncode/agent"
)

// Task records the user's goal and the plan reported by agent/workflow events.
// A completed turn does not imply external acceptance of its result.
type Task struct {
	Mode     agent.AgentMode
	Required string
	Attempt  int
	Verdict  string
	Workflow bool
	Children []Child
	Goal     string
	Status   string
	Plan     []agent.PlanItem
	Phases   []string
	PlanKind string
}

// Coalesce bursts of progress under Service.mu. Start, completion and
// shutdown write synchronously and invalidate any stale timer callback.
func (s *Service) saveProgress() {
	if s.cfg.Session == nil || s.state.Pending || s.progressTimer != nil {
		return
	}
	if s.state.Turn == nil || s.closed {
		s.saveTask()
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(250*time.Millisecond, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.progressTimer == timer {
			s.saveTask()
		}
	})
	s.progressTimer = timer
}

func (s *Service) saveTask() {
	if s.progressTimer != nil {
		s.progressTimer.Stop()
		s.progressTimer = nil
	}
	if mgr := s.cfg.Session; mgr != nil && !s.state.Pending {
		if err := mgr.SaveGob("task.gob", s.state.Task); err != nil {
			s.notice(err.Error())
		}
	}
}

func (s *Service) readTask() Task {
	var task Task
	if s.cfg.Session.LoadGob("task.gob", &task) != nil {
		return Task{}
	}
	if task.Status == "running" {
		task.Status = "interrupted"
	}
	if task.Status == "interrupted" || task.Status == "failed" {
		for i, p := range task.Plan {
			if p.Status == agent.PlanStatusRunning || p.Status == agent.PlanStatusPending {
				task.Plan[i].Status = agent.PlanStatusBlocked
			}
		}
	}
	task.stopChildren()
	return task
}
