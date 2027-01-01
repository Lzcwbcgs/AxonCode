package tui

import (
	"math"
	"time"

	tea "charm.land/bubbletea/v2"
)

// 普通滚轮、滚动条拖动和边缘拖选互斥，同一时间只安排一个下一帧。
// 代号使取消后才到达的 tick 失效（包括松手后立即开始下一次拖选）。
type chatScrollTick uint64

type chatScrollState struct {
	id     chatScrollTick
	motion scrollMotion
	edge   int // 边缘拖选每次移动的行数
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

// 时间以实际经过的秒数计，速度为行/秒。定时器只负责唤醒，不计帧数。
type scrollMotion struct {
	start, target, velocity float64
	position                float64
	began                   time.Time
	duration                time.Duration
}

func (a scrollMotion) active() bool { return a.duration > 0 }

// 三次 Hermite 插值，终点速度为零。重定向时取同一时刻的位置与导数。
func (a scrollMotion) sample(now time.Time) (position, velocity float64) {
	if !a.active() || now.Sub(a.began) >= a.duration {
		return a.target, 0
	}
	t := max(0, float64(now.Sub(a.began))/float64(a.duration))
	d := a.target - a.start
	v := a.velocity * a.duration.Seconds()
	position = a.start + d*t*t*(3-2*t) + v*t*(1-t)*(1-t)
	velocity = (6*d*t*(1-t) + v*(1-t)*(1-3*t)) / a.duration.Seconds()
	return
}

func (m *model) scrollLimit() int {
	return max(0, m.chatViewport.TotalLineCount()-m.chatViewport.Height())
}

// wheel 标识滚轮输入：首个事件已立即移动一行，无需提前采样。
// 滑块拖动没有首行跳步，长距离拖动可在半帧时提前显示进度。
func (m *model) animateScroll(target float64, duration time.Duration, wheel bool) tea.Cmd {
	now := time.Now()
	a := &m.chatScroll.motion
	pending := a.active()
	if pending && target == a.target {
		return nil
	}
	pos, velocity := float64(m.chatViewport.YOffset()), 0.0
	if pending {
		pos, velocity = a.sample(now)
	}
	d := target - pos
	if wheel && !pending && d != 0 {
		// 首个滚轮事件立即响应一行，后续位移由同一条曲线承接。
		pos += math.Copysign(1, d)
		d = target - pos
		velocity = d / duration.Seconds()
	}
	m.chatViewport.SetYOffset(int(math.Round(pos)))
	if d == 0 {
		m.stopChatScroll()
		return nil
	}
	// 反向时刹停；同向保留速度并限制切线，保证单调、不越过目标。
	if velocity*d < 0 {
		velocity = 0
	}
	velocity = math.Copysign(min(math.Abs(velocity), 3*math.Abs(d)/duration.Seconds()), d)
	*a = scrollMotion{start: pos, position: pos, target: target, velocity: velocity, began: now, duration: duration}
	if pending {
		return nil
	}
	// 如果半个周期已足够移动正文一行，就提前采样以减少首帧延迟。
	if !wheel {
		early, _ := a.sample(now.Add(scrollFrame / 2))
		if math.Round(early) != math.Round(pos) {
			return m.scheduleChatScroll(scrollFrame / 2)
		}
	}
	return m.scheduleChatScroll(scrollFrame)
}

const (
	scrollFrame = time.Second / 60
	// 交互参数，按 60 Hz 约为 4 帧到 6 帧。这里只约束时长，不依赖实际帧数。
	scrollDuration    = 65 * time.Millisecond
	fullTrackDuration = 100 * time.Millisecond
	// 跨行间隔达到两次全轨移动的时长，按停顿后重新起步处理。
	dragPause = 2 * fullTrackDuration
)

func (m *model) stepChatScroll() tea.Cmd {
	now := time.Now()
	a := &m.chatScroll.motion
	elapsed := now.Sub(a.began)
	a.position, _ = a.sample(now)
	m.chatViewport.SetYOffset(int(math.Round(a.position)))
	if elapsed >= a.duration {
		m.stopChatScroll()
		return nil
	}
	// 对齐起点，迟到的帧直接跳过，不逐帧补播。
	return m.scheduleChatScroll(min(scrollFrame-elapsed%scrollFrame, a.duration-elapsed))
}

func (m *model) startScrollbar(y, height int) {
	s := m.chatTrack(height)
	if s.thumb == 0 {
		return
	}
	m.scrollbarDragging = true
	m.scrollbarStart = m.chatViewport.YOffset()
	m.scrollbarStartY = y
	m.scrollbarY = y
	m.scrollbarMoved = time.Time{}
	topEighths := s.positionEighths(float64(m.scrollbarStart))
	if y*8 >= topEighths+s.thumb*8 || (y+1)*8 <= topEighths {
		// 轨道点击仍直接定位。滑块的两个局部覆盖格都可抓取。
		m.scrollbarStart = int(math.Round(s.offsetForRow(float64(y) - float64(s.thumb-1)/2)))
		m.chatViewport.SetYOffset(m.scrollbarStart)
	}
}

func (m *model) dragScrollbar(y, height int) tea.Cmd {
	if y == m.scrollbarY {
		return nil
	}
	m.scrollbarY = y
	s := m.chatTrack(height)
	dy := y - m.scrollbarStartY
	target := float64(m.scrollbarStart)
	if dy != 0 && s.travel > 0 {
		target += float64(dy) * float64(s.maxOffset) / float64(s.travel)
		// 抓住上缘或下缘的局部格时，鼠标到达端点仍可能差不到一格的行程。
		// 两端都显式对齐，不能只依赖下方的范围裁剪。
		if y <= 0 {
			target = 0
		} else if y >= height-1 {
			target = float64(s.maxOffset)
		}
	}
	target = math.Round(min(max(0, target), float64(s.maxOffset)))
	// 局部调整保持跟手，跨越整条轨道时留出更长的减速区间。
	fraction := math.Abs(target-float64(m.chatViewport.YOffset())) / float64(max(1, s.maxOffset))
	duration := scrollDuration + time.Duration(fraction*float64(fullTrackDuration-scrollDuration))
	// 慢拖时终端只在跨过字符行时报告位置。让相邻过渡略有重叠，
	// 保留上一段速度；长时间停顿后重新按首次移动处理。
	now := time.Now()
	if gap := now.Sub(m.scrollbarMoved); gap > 0 && gap < dragPause {
		// 按上一次间隔再留 25% 余量，等速慢拖时下次跨行仍有速度可继承。
		duration = max(duration, gap+gap/4)
	}
	m.scrollbarMoved = now
	return m.animateScroll(target, duration, false)
}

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
	from := v.YOffset()
	if a := m.chatScroll.motion; a.active() {
		if (a.target-a.position)*float64(delta) < 0 {
			m.stopChatScroll()
		} else {
			from = int(math.Round(a.target))
		}
	}
	target := max(0, min(from+delta, m.scrollLimit()))
	return m.animateScroll(float64(target), scrollDuration, true)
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
	if m.chatScroll.motion.active() {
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
