package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// 普通滚轮、滚动条拖动和边缘拖选互斥，同一时间只安排一个下一帧。
// 代号使取消后才到达的 tick 失效（包括松手后立即开始下一次拖选）。
type chatScrollTick uint64

type chatScrollState struct {
	id        chatScrollTick
	remaining int    // 距目标的剩余行数，向上为负
	steps     [4]int // 未来几帧的位移，连续滚轮叠加，滚动条拖动覆盖
	edge      int    // 边缘拖选每次移动的行数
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
	m.selecting, m.chatDragging, m.scrollbarDragging = false, false, false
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

func (m *model) startScrollbar(y, height int) {
	s := m.chatTrack(height)
	if s.thumb == 0 {
		return
	}
	m.scrollbarDragging = true
	m.scrollbarStart = m.chatViewport.YOffset()
	m.scrollbarGrip = y - s.position(m.scrollbarStart)
	if m.scrollbarGrip < 0 || m.scrollbarGrip >= s.thumb {
		// 点击轨道时居中定位；抓住滑块时保持原先的抓取点。
		m.scrollbarGrip = s.thumb / 2
		m.scrollbarStart = s.offset(y - m.scrollbarGrip)
		m.scrollbarGrip = y - s.position(m.scrollbarStart)
		m.chatViewport.SetYOffset(m.scrollbarStart)
	}
}

func (m *model) scrollbarTarget(y, height int) int {
	s := m.chatTrack(height)
	pos := y - m.scrollbarGrip
	// 长会话中一格可能代表数百行。原地按下、横移、松手都不应丢失格内偏移。
	if pos == s.position(m.scrollbarStart) {
		return m.scrollbarStart
	}
	return s.offset(pos)
}

func (m *model) dragScrollbar(y, height int) tea.Cmd {
	distance := m.scrollbarTarget(y, height) - m.chatViewport.YOffset()
	if distance == m.chatScroll.remaining {
		return nil
	}
	if distance == 0 {
		m.stopChatScroll()
		return nil
	}
	// 指针给出的是绝对目标，只保留最新位置。首帧跟进一半，两帧内收尾。
	first, last := distance/2, distance/4
	if first == 0 {
		first = distance
	}
	return m.queueScroll([4]int{first, distance - first - last, last}, false)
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
	from := v.YOffset() + m.chatScroll.remaining
	target := max(0, min(from+delta, v.TotalLineCount()-v.Height()))
	delta = target - from
	if delta == 0 {
		return nil
	}
	// 每个刻度独立分摊到最多四帧。3 行走 1/1/1，6 行走 1/2/2/1。
	// 连续输入叠加各自的位移，避免积压后一次跳过一半、停手又拖很长的尾巴。
	sign := 1
	if delta < 0 {
		sign, delta = -1, -delta
	}
	var steps [4]int
	if delta <= 4 {
		for i := range delta {
			steps[i] = sign
		}
	} else {
		outer := delta / 5
		inner := delta - 2*outer
		steps = [4]int{sign * outer, sign * (inner / 2), sign * (inner - inner/2), sign * outer}
	}
	return m.queueScroll(steps, true)
}

func (m *model) queueScroll(steps [4]int, add bool) tea.Cmd {
	s := &m.chatScroll
	pending := s.remaining != 0
	if !add {
		s.remaining = 0
		s.steps = [4]int{}
	}
	for i, step := range steps {
		s.steps[i] += step
		s.remaining += step
	}
	if pending {
		return nil
	}
	return m.stepChatScroll()
}

func (m *model) stepChatScroll() tea.Cmd {
	s := &m.chatScroll
	step := s.steps[0]
	copy(s.steps[:], s.steps[1:])
	s.steps[len(s.steps)-1] = 0
	s.remaining -= step
	v := &m.chatViewport
	v.SetYOffset(v.YOffset() + step)
	if s.remaining == 0 || (step < 0 && v.AtTop()) || (step > 0 && v.AtBottom()) {
		m.stopChatScroll()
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
		return m.stepChatScroll()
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
