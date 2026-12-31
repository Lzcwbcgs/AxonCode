package tui

import (
	"fmt"
	"strings"

	"axoncode/agent"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// /sessions 历史对话列表 + /new 新建对话。
// 底层多对话能力在 session 包(零迁移:默认对话=rootDir,新对话进 conversations/)。

// openSessionListModal 弹出历史对话列表,默认光标落在当前对话上。
func (m *model) openSessionListModal() {
	if m.service == nil {
		m.appendChat("System", "会话存储不可用")
		return
	}
	m.sessionConvs = m.service.Sessions()
	m.sessionListIdx = 0
	for i, c := range m.sessionConvs {
		if c.Active && !m.pendingNewConv {
			m.sessionListIdx = i
			break
		}
	}
	m.showSessionList = true
	m.sessionListDelete = false
	m.input.Blur()
}

// submitSessionSwitch 切到列表里选中的对话。流式中拒绝;已是当前对话则不动。
func (m *model) submitSessionSwitch() {
	defer func() { m.showSessionList = false; m.input.Focus() }()
	if m.streaming || m.compacting {
		m.appendChat("System", T("session.streaming"))
		return
	}
	if m.sessionListIdx < 0 || m.sessionListIdx >= len(m.sessionConvs) {
		return
	}
	target := m.sessionConvs[m.sessionListIdx]
	if target.Active && !m.pendingNewConv {
		return
	}
	if err := m.service.Switch(target.ID); err != nil {
		m.appendChat("System", err.Error())
		return
	}
	m.syncState(m.service.Snapshot())
	m.resetChatInteraction()
	m.chatContent.Reset()
	rebuildChatFromHistory(m.chatContent, m.history)
	title := target.Title
	if title == "" {
		title = T("session.untitled")
	}
	m.appendChat("System", fmt.Sprintf(T("session.switched"), title))
}

// startNewConversation 新建一条空对话并切过去(/new)。流式中拒绝。
func (m *model) startNewConversation() {
	if err := m.service.NewSession(); err != nil {
		m.appendChat("System", err.Error())
		return
	}
	m.syncState(m.service.Snapshot())
	m.resetChatInteraction()
	m.chatContent.Reset()
	m.openWelcomeBanner()
	m.appendChat("System", T("session.new"))
}

// toggleStatusPanel 显隐右侧状态栏并记忆到 meta。chat 宽度随之变化,需重设 viewport 宽度、
// 重排内容并清掉选区(选区坐标按旧宽算的)。
func (m *model) toggleStatusPanel() {
	m.hideStatusPanel = !m.hideStatusPanel
	metaUpdate(func(mm *meta) { mm.HideStatus = m.hideStatusPanel })
	leftW, vpH := m.layout()
	m.chatViewport.SetWidth(leftW)
	m.chatViewport.SetHeight(vpH)
	m.input.SetWidth(leftW - inputGutterWidth) // 输入区跟着左列宽变化(状态栏显隐改变 leftW)
	m.resetChatInteraction()
	m.refreshViewport()
}

// toggleThinking 显隐"模型思考(reasoning_content)暗显"并记忆到 meta。
// 只影响之后回合的思考渲染,不改已有段;给一条系统提示让用户知道当前状态。
func (m *model) toggleThinking() {
	m.showThinking = !m.showThinking
	metaUpdate(func(mm *meta) { mm.ShowThinking = m.showThinking })
	m.publish("show_thinking", onOff(m.showThinking)) // 同步给 web
	if m.showThinking {
		m.chatContent.Open(kindSystem, T("thinking.on"))
	} else {
		m.chatContent.Open(kindSystem, T("thinking.off"))
	}
	m.refreshViewport()
}

// firstUserText 取历史里第一条用户消息的显示文本(用作对话标题)。没有则空串。
func firstUserText(history []agent.ChatMessage) string {
	for _, msg := range history {
		if msg.Role == "user" {
			return chatDisplayText(msg)
		}
	}
	return ""
}

func truncTitle(s string, max int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func (m model) sessionListModalBlock() string {
	const modalW = 56
	innerW := modalW - 6 // 减边框/内边距余量
	if maxW := m.width - 10; innerW > maxW {
		innerW = maxW
	}
	if innerW < 20 {
		innerW = 20
	}

	titleKey := "session.modal.title"
	if m.sessionListDelete {
		titleKey = "session.modal.title_delete"
	}
	title := lipgloss.NewStyle().Bold(true).Foreground(strongFgColor).Render(T(titleKey))
	// "当前对话"标记的固定槽位:所有行都留这么宽,非当前行填空格 → 日期右边界对齐。
	tagStr := " ·" + T("session.current")
	tagW := ansi.StringWidth(tagStr)
	const dateW = 11 // "01-02 15:04"

	var rows []string
	if len(m.sessionConvs) == 0 {
		rows = append(rows, lipgloss.NewStyle().Foreground(dimColor).Render(T("session.modal.empty")))
	}
	for i, c := range m.sessionConvs {
		label := c.Title
		if label == "" {
			label = T("session.untitled")
		}
		marker := "  "
		if i == m.sessionListIdx {
			marker = "▸ "
		}
		date := c.LastSeenAt.Format("01-02 15:04")
		tagSlot := strings.Repeat(" ", tagW)
		if c.Active && !m.pendingNewConv {
			tagSlot = tagStr
		}
		// 右侧固定区 = 日期(定宽)+ 标记槽(定宽);标题按显示宽度截断填左侧,整行 pad 到 innerW。
		fixedRight := dateW + tagW
		avail := innerW - ansi.StringWidth(marker) - fixedRight - 1
		titleSeg := truncWidth(label, avail)
		left := marker + titleSeg
		pad := innerW - ansi.StringWidth(left) - fixedRight
		if pad < 1 {
			pad = 1
		}
		line := ansi.Cut(left+strings.Repeat(" ", pad)+date+tagSlot, 0, innerW)

		if i == m.sessionListIdx {
			rows = append(rows, modalOptionStyle(true, m.sessionListDelete).Render(line))
		} else {
			rows = append(rows, lipgloss.NewStyle().Foreground(softFgColor).Render(line))
		}
	}
	footerKey := "session.modal.footer"
	if m.sessionListDelete {
		footerKey = "session.modal.footer_delete"
	}
	footer := lipgloss.NewStyle().Foreground(dimColor).Render(T(footerKey))
	parts := append([]string{title, ""}, rows...)
	parts = append(parts, "", footer)
	return wrapModal(lipgloss.JoinVertical(lipgloss.Left, parts...), modalW, m.width)
}

// truncWidth 按显示宽度(CJK 算 2 列)把 s 截到 w 列;超长则截到 w-1 列再接 "…"。
func truncWidth(s string, w int) string {
	if w < 1 {
		return ""
	}
	if ansi.StringWidth(s) <= w {
		return s
	}
	return ansi.Cut(s, 0, w-1) + "…"
}
