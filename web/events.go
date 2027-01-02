// Package web serves the local dashboard and projects runtime events to SSE.
package web

import (
	"context"
	"errors"
	"fmt"

	"axoncode/agent"
	"axoncode/runner"
)

// Event 是发往浏览器的统一事件(SSE data 即它的 JSON)。
// 用扁平结构 + Kind 区分,前端按 kind 取对应字段,省去 JS 端的 union 解包。
type Event struct {
	Kind         string `json:"kind"`
	Streaming    bool   `json:"streaming,omitempty"`
	DropMessages int    `json:"dropMessages,omitempty"`
	DropTools    int    `json:"dropTools,omitempty"`

	// 文本类:token / reasoning_token / user_message / error
	Text string `json:"text,omitempty"`

	// tool_call / tool_result
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Args    string `json:"args,omitempty"`
	Output  string `json:"output,omitempty"`
	Success *bool  `json:"success,omitempty"`

	// model_switch
	Role    string `json:"role,omitempty"`
	ModelID string `json:"modelId,omitempty"`

	// models(全量模型名同步:/provider 切供应商后更新 flash/pro 展示名)
	Flash string `json:"flash,omitempty"`
	Pro   string `json:"pro,omitempty"`

	// plan(整份)/ plan_status(单节点)
	Plan     []PlanNode `json:"plan,omitempty"`
	PlanKind string     `json:"planKind,omitempty"` // "todo"(计划)| "createplan"(步骤)
	Status   string     `json:"status,omitempty"`
	Summary  string     `json:"summary,omitempty"`

	// usage
	Usage *Usage `json:"usage,omitempty"`

	// review_request / review_resolved
	Approve   *bool  `json:"approve,omitempty"`
	RequestID uint64 `json:"requestId,omitempty"`

	// ask_request(LLM 发起的选择题弹窗);ask_resolved 时为空
	Questions []agent.AskQuestion `json:"questions,omitempty"`

	// sessions(会话列表)/ session_loaded(切换会话后载入的消息)
	Sessions []SessionInfo `json:"sessions,omitempty"`
	Messages []Message     `json:"messages,omitempty"`

	// queued(流式/压缩中排队待发送的消息原文,FIFO);空 = 队列已清空
	Queued []string `json:"queued,omitempty"`
}

// PlanNode 是发往前端的 plan DAG 节点。
type PlanNode struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Model     string   `json:"model"`
	Status    string   `json:"status"`
	Summary   string   `json:"summary,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
}

// Usage 单次 API 用量(给右栏统计)。
type Usage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	CacheHit         int `json:"cacheHit"`
	CacheMiss        int `json:"cacheMiss"`
}

// ObserveTurn projects the runtime stream without waiting for the terminal to render it.
func (h *Hub) ObserveTurn(event runner.Event) {
	if event.RequestID != 0 {
		switch msg := event.Message.(type) {
		case agent.ToolCallStartMsg:
			if event.Resolved {
				h.Broadcast(Event{Kind: "review_resolved"})
				return
			}
			h.Broadcast(Event{Kind: "tool_call", Name: msg.Name, Args: msg.Args})
			h.Broadcast(Event{Kind: "review_request", RequestID: event.RequestID, Name: msg.Name, Args: msg.Args})
			return
		case agent.AskUserMsg:
			if event.Resolved {
				h.Broadcast(Event{Kind: "ask_resolved"})
			} else {
				h.Broadcast(Event{Kind: "ask_request", RequestID: event.RequestID, Questions: msg.Questions})
			}
			return
		}
	}
	if ev, ok := toWebEvent(event.Message); ok {
		h.Broadcast(ev)
	}
}

func toWebEvent(msg agent.Event) (Event, bool) {
	switch m := msg.(type) {
	case agent.OutputBudgetLowMsg:
		return Event{Kind: "notice", Text: fmt.Sprintf("本轮可用输出仅剩约 %d tok", m.Available)}, true
	case agent.CompactFailedMsg:
		return Event{Kind: "notice", Text: "自动压缩失败:" + m.Reason}, true
	case agent.CompactedMsg:
		return Event{Kind: "notice", Text: fmt.Sprintf("已自动压缩 %d 轮对话", m.Turns)}, true
	case agent.ContextReclaimedMsg:
		return Event{Kind: "notice", Text: fmt.Sprintf("已回收 %d 处旧工具输出", m.Count)}, true
	case agent.TokenMsg:
		return Event{Kind: "token", Text: string(m)}, m != ""
	case agent.ReasoningTokenMsg:
		return Event{Kind: "reasoning_token", Text: string(m)}, true
	case agent.ToolCallStartMsg:
		return Event{Kind: "tool_call", Name: m.Name, Args: m.Args}, true
	case agent.ToolCallResultMsg:
		ok := m.Success
		return Event{Kind: "tool_result", Name: m.Name, Output: m.Output, Success: &ok}, true
	case agent.ModelSwitchMsg:
		return Event{Kind: "model_switch", Role: m.Role, ModelID: m.ModelID}, true
	case agent.PlanCreatedMsg:
		return Event{Kind: "plan", Plan: toPlanNodes(m.Plans), PlanKind: m.Kind}, true
	case agent.TaskStatusMsg:
		return Event{Kind: "plan_status", ID: m.ID, Status: string(m.Status), Summary: m.Summary}, true
	case agent.UsageMsg:
		return Event{Kind: "usage", Usage: &Usage{
			PromptTokens:     m.Usage.PromptTokens,
			CompletionTokens: m.Usage.CompletionTokens,
			CacheHit:         m.Usage.PromptCacheHitTokens,
			CacheMiss:        m.Usage.PromptCacheMissTokens,
		}}, true
	case agent.StreamDoneMsg:
		return Event{Kind: "done"}, true
	case agent.StreamErrMsg:
		if errors.Is(m.Err, context.Canceled) {
			return Event{Kind: "interrupted"}, true
		}
		if m.Err == nil {
			return Event{Kind: "done"}, true
		}
		return Event{Kind: "error", Text: m.Err.Error()}, true
	}
	return Event{}, false
}

func toPlanNodes(items []agent.PlanItem) []PlanNode {
	out := make([]PlanNode, 0, len(items))
	for _, it := range items {
		st := string(it.Status)
		if st == "" {
			st = string(agent.PlanStatusPending)
		}
		out = append(out, PlanNode{
			ID:        it.ID,
			Title:     it.Title,
			Model:     it.Model,
			Status:    st,
			DependsOn: it.DependsOn, Summary: it.Summary,
		})
	}
	return out
}
