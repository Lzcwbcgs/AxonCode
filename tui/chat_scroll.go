package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// 普通滚轮和边缘拖选互斥，同一时间只安排一个下一帧。
// 代号使取消后才到达的 tick 失效（包括松手后立即开始下一次拖选）。
type chatScrollTick uint64

type chatScrollState struct {
	id        chatScrollTick
	remaining int // 滚轮累计的剩余行数，向上为负
	edge      int // 边缘拖选每次移动的行数
}

func (m *model) chatMouseBlocked() bool {
	return m.mousePassthrough || m.lspMenu != nil || m.showSetup || m.showLangModal ||
		m.showWorkingModeModal || m.showModelModal || m.showSandboxModal ||
		m.showReasoningModal || m.showSessionList || m.showProviderModal ||
		m.showMcpAdd || m.showSkillAdd || m.showWebConfig
}

func (m *model) stopChatScroll() {
	m.chatScroll = chatScrollState{id: m.chatScroll.id + 1}
}

func (m *model) resetChatInteraction() {
	m.stopChatScroll()
	m.selecting, m.chatDragging = false, false
}

func (m *model) scheduleChatScroll(delay time.Duration) tea.Cmd {
	m.chatScroll.id++
	id := m.chatScroll.id
	return tea.Tick(delay, func(time.Time) tea.Msg { return id })
}

func (m *model) moveChatSelection(x, y int, layout frameMetrics) {
	// 拖出聊天区后应包含整行，尤其是已经滚到会话末尾时。
	if y >= layout.bodyH {
		x = layout.chatW - 1
	} else if y < 0 {
		x = 0
	}
	m.selEnd = cellPos{
		col:  min(max(0, x), layout.chatW-1),
		line: m.chatViewport.YOffset() + min(max(0, y), layout.bodyH-1),
	}
}

// 先响应一小步，同一帧内的连续滚轮合并到目标位置，反向时立即丢弃余量。
func (m *model) scrollChatWheel(msg tea.MouseWheelMsg) tea.Cmd {
	v := &m.chatViewport
	if !v.MouseWheelEnabled || msg.Mod.Contains(tea.ModShift) ||
		(msg.Button != tea.MouseWheelUp && msg.Button != tea.MouseWheelDown) {
		m.stopChatScroll()
		var cmd tea.Cmd
		*v, cmd = v.Update(msg)
		return cmd
	}
	delta := v.MouseWheelDelta
	if msg.Button == tea.MouseWheelUp {
		delta = -delta
	}
	if m.chatScroll.remaining*delta < 0 {
		m.stopChatScroll()
	}
	pending := m.chatScroll.remaining != 0
	target := v.YOffset() + m.chatScroll.remaining + delta
	m.chatScroll.remaining = max(0, min(target, v.TotalLineCount()-v.Height())) - v.YOffset()
	if pending || m.chatScroll.remaining == 0 {
		return nil
	}
	return m.stepChatWheel()
}

func (m *model) stepChatWheel() tea.Cmd {
	left := m.chatScroll.remaining
	step := left / 2
	if step == 0 {
		step = left
	}
	v := &m.chatViewport
	v.SetYOffset(v.YOffset() + step)
	m.chatScroll.remaining -= step
	if (step < 0 && v.AtTop()) || (step > 0 && v.AtBottom()) {
		m.chatScroll.remaining = 0
	}
	if m.chatScroll.remaining == 0 {
		return nil
	}
	return m.scheduleChatScroll(time.Second / 60)
}

// 终端通常不会报告负坐标，所以首末行就要能触发。越过底边时加速。
// 短暂停留后开始，避免用户只是想选中最后一行时立即移走文字。
func (m *model) trackChatEdge(y, h int) tea.Cmd {
	speed := 0
	switch {
	case y <= 0 && !m.chatViewport.AtTop():
		speed = -1
	case y >= h-1 && !m.chatViewport.AtBottom():
		speed = min(4, y-h+2)
	}
	old := m.chatScroll.edge
	if old == speed {
		return nil
	}
	if old*speed > 0 {
		m.chatScroll.edge = speed
		return nil
	}
	m.stopChatScroll()
	if speed == 0 {
		return nil
	}
	m.chatScroll.edge = speed
	return m.scheduleChatScroll(160 * time.Millisecond)
}

func (m *model) advanceChatScroll(id chatScrollTick) tea.Cmd {
	if id != m.chatScroll.id {
		return nil
	}
	if m.chatMouseBlocked() {
		m.resetChatInteraction()
		return nil
	}
	if m.chatScroll.remaining != 0 {
		return m.stepChatWheel()
	}
	step := m.chatScroll.edge
	if !m.chatDragging || step == 0 {
		return nil
	}
	v := &m.chatViewport
	v.SetYOffset(v.YOffset() + step)
	layout := m.metrics()
	y := 0
	if step > 0 {
		y = layout.bodyH - 1
	}
	m.moveChatSelection(m.selEnd.col, y, layout)
	// 即使终端漏报松手和失焦，到达边界后也不再安排下一次滚动。
	if (step < 0 && v.AtTop()) || (step > 0 && v.AtBottom()) {
		m.stopChatScroll()
		return nil
	}
	return m.scheduleChatScroll(40 * time.Millisecond)
}
