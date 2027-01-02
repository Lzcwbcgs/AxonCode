package app

import (
	"context"
	"fmt"
	"strings"
)

type Child struct {
	ID                  uint64
	Node, Model, Status string
}

func (t *Task) stopChildren() {
	for i, c := range t.Children {
		if c.Status == "running" || c.Status == "canceling" {
			t.Children[i].Status = "interrupted"
		}
	}
}

func (s *Service) StartChild(parent context.Context, node, model string) (context.Context, func(error)) {
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.state.Turn == nil || parent.Err() != nil {
		cancel()
		return ctx, func(error) {}
	}
	if s.children == nil {
		s.children = make(map[uint64]context.CancelFunc)
	}
	s.nextChild++
	id := s.nextChild
	s.children[id] = cancel
	s.usedTool = true
	s.state.Children = append(s.state.Children, Child{ID: id, Node: node, Model: model, Status: "running"})
	s.childChanged(id, "running")
	return ctx, func(err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		defer cancel()
		if _, ok := s.children[id]; !ok {
			return
		}
		delete(s.children, id)
		status := "done"
		if err != nil {
			status = "failed"
		}
		if ctx.Err() != nil {
			status = "interrupted"
		}
		s.childChanged(id, status)
	}
}

func (s *Service) childChanged(id uint64, status string) {
	for i, c := range s.state.Children {
		if c.ID != id {
			continue
		}
		s.state.Children[i].Status = status
		s.saveProgress()
		s.notice(fmt.Sprintf("子代理 #%d (%s) %s", id, c.Node, status))
		return
	}
}

func (s *Service) CancelChild(id uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cancel := s.children[id]
	if cancel == nil {
		return fmt.Errorf("子代理 #%d 已结束或不存在", id)
	}
	for _, c := range s.state.Children {
		if c.ID == id && c.Status == "canceling" {
			return fmt.Errorf("子代理 #%d 正在取消", id)
		}
	}
	cancel()
	s.childChanged(id, "canceling")
	return nil
}

func (s *Service) reportTask() {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "任务 %s · 第 %d 次 · %s", s.state.Status, s.state.Attempt, s.state.Verdict)
	for _, c := range s.state.Children {
		fmt.Fprintf(&b, "\n#%d %s %s %s", c.ID, c.Node, c.Model, c.Status)
	}
	s.notice(b.String())
}
