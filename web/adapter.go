package web

import (
	"context"
	"slices"
	"sort"
	"strings"

	"axoncode/agent"
	"axoncode/app"
	"axoncode/mcp"
	"axoncode/runner"
	"axoncode/tools"
)

// Bind connects HTTP handlers directly to the workspace. No terminal is required.
func (srv *Server) Bind(w *app.Workspace) func() {
	h := srv.hub
	if w.Skills != nil {
		srv.skills = w.Skills
	}
	report := func(err error) {
		if err != nil {
			h.Broadcast(Event{Kind: "notice", Text: err.Error()})
		}
	}
	srv.OnInput = func(text string) { report(w.Submit(context.Background(), text)) }
	srv.OnCompact = func() { report(w.Compact()) }
	srv.OnNewSession = func() { report(w.NewSession()) }
	srv.OnSwitchSession = func(id string) { report(w.Switch(id)) }
	srv.OnDeleteSession = func(id string) { report(w.Delete(id)) }
	srv.OnRenameSession = func(id, title string) { report(w.Rename(id, title)) }
	srv.OnMcpAdd = func(cfg mcp.ServerConfig) { report(w.AddMCP(cfg)) }
	srv.OnMcpDelete = func(name string) { report(w.DeleteMCP(name)) }
	srv.OnListFiles = func() []string { return app.ListWorkspaceFiles(w.Root) }
	control := func(k string) func(string) { return func(v string) { report(w.SetControl(k, v)) } }
	srv.OnSetModel = control("routing")
	srv.OnSetMode = control("mode")
	srv.OnSetSandbox = control("sandbox")
	srv.OnSetWorkingMode = control("working_mode")
	srv.OnSetLang = control("lang")
	srv.OnReview = func(id uint64, approve bool) bool { t := w.Active(); return t != nil && t.Review(id, approve) }
	srv.OnAskAnswer = func(id uint64, answer string) bool { t := w.Active(); return t != nil && t.Answer(id, answer) }
	srv.OnInterrupt = func() {
		if t := w.Active(); t != nil {
			t.Cancel()
		}
	}
	h.Broadcast(Event{Kind: "vendor", Text: endpointHost(w.Models)})
	h.Broadcast(Event{Kind: "sandbox", Text: string(tools.CurrentSandboxMode())})
	h.Broadcast(Event{Kind: "codegraph", Text: tools.CodeGraphStatus()})
	h.Broadcast(Event{Kind: "show_thinking", Text: onOff(app.Settings().ShowThinking)})
	sub := w.Subscribe()
	go func() {
		reclaim := false
		for {
			u, ok := sub.Next()
			if !ok {
				return
			}
			switch m := u.Event.Message.(type) {
			case agent.ContextReclaimedMsg:
				reclaim = true
			case agent.HistoryUpdateMsg:
				if reclaim {
					h.replaceHistory(m.History)
					reclaim = false
				}
			case agent.CompactedMsg:
				if len(m.History) > 0 {
					h.replaceHistory(m.History)
				}
			}
			if u.Kind == "loaded" || u.Kind == "resync" || u.Kind == "started" {
				reclaim = false
			}
			h.project(u)
		}
	}()
	return sub.Close
}

func (h *Hub) replaceHistory(history []agent.ChatMessage) {
	h.Broadcast(Event{Kind: "history_replaced", Messages: messages(history)})
}

func (h *Hub) project(u app.Update) {
	switch u.Kind {
	case "skills":
		return
	case "started":
		h.Broadcast(Event{Kind: "user_message", Text: u.Input.Text})
	case "event":
		h.ObserveTurn(u.Event)
	case "queued":
		h.Broadcast(Event{Kind: "queued", Queued: u.Queue})
	case "loaded", "resync":
		h.Broadcast(Event{Kind: "session_loaded", Streaming: u.State.Turn != nil, Messages: messages(u.State.History)})
		h.Broadcast(Event{Kind: "routing", Text: u.State.Pin})
		h.Broadcast(Event{Kind: "mode", Text: string(u.State.Mode)})
		h.Broadcast(Event{Kind: "working_mode", Text: string(u.State.Working)})
		if len(u.State.Plan) > 0 {
			h.Broadcast(Event{Kind: "plan", Plan: toPlanNodes(u.State.Plan), PlanKind: u.State.PlanKind})
		}
		if u.State.Usage != nil {
			h.ObserveTurn(runner.Event{Message: agent.UsageMsg{Usage: *u.State.Usage}})
		}
	case "sessions":
		convs := slices.Clone(u.Sessions)
		sort.Slice(convs, func(i, j int) bool { return convs[i].CreatedAt.After(convs[j].CreatedAt) })
		out := make([]SessionInfo, 0, len(convs))
		for _, c := range convs {
			title := c.Title
			if title == "" {
				title = "未命名"
			}
			out = append(out, SessionInfo{ID: c.ID, Title: title, Active: c.Active && !u.State.Pending})
		}
		h.Broadcast(Event{Kind: "sessions", Sessions: out})

	case "compacted", "compact_failed":
		if u.Kind == "compacted" || u.State.History != nil {
			h.replaceHistory(u.State.History)
		}
		if u.Text != "" {
			h.Broadcast(Event{Kind: "notice", Text: u.Text})
		}
	case "compacting":
		h.Broadcast(Event{Kind: "notice", Text: "压缩中…"})
	case "models":
		h.SetModels(u.Flash, u.Pro, u.State.Pin)
	default:
		h.Broadcast(Event{Kind: u.Kind, Text: u.Text})
	}
}

func messages(history []agent.ChatMessage) []Message {
	// 工具结果:历史里 tool 角色消息按 ToolCallID 携带输出,先建映射供工具条还原。
	toolOut := map[string]string{}
	for _, h := range history {
		if h.Role == "tool" && h.ToolCallID != "" {
			toolOut[h.ToolCallID] = h.Content
		}
	}
	msgs := make([]Message, 0, len(history))
	for _, h := range history {
		switch h.Role {
		case "user":
			if strings.TrimSpace(h.Content) == "" {
				continue
			}
			msgs = append(msgs, Message{Role: "user", Content: h.Content})
		case "assistant":
			if strings.TrimSpace(h.Content) != "" {
				msgs = append(msgs, Message{Role: "assistant", Content: h.Content})
			}
			// 还原该 assistant 消息发起的工具调用,内联到对话流。
			// 历史不存 success 标志,统一按已完成("done")展示。
			for _, tc := range h.ToolCalls {
				msgs = append(msgs, Message{
					Role:   "tool",
					ID:     tc.ID,
					Name:   tc.Function.Name,
					Args:   tc.Function.Arguments,
					Status: "done",
					Output: toolOut[tc.ID],
				})
			}
		}
		// 其余(tool 结果 / system)不单独成行:tool 结果已并入上面的工具条。
	}

	return msgs
}

func endpointHost(models agent.ModelConfig) string {
	host := models.Flash.BaseURL
	if host == "" {
		host = models.Pro.BaseURL
	}
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/?"); i >= 0 {
		host = host[:i]
	}
	return host
}

// onOff 把布尔映射成 web 控制事件用的 "on"/"off" 文本。
func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
