package tui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func scrollSample(width, height, lines int) model {
	m := buildRichSampleModel(width, height)
	m.chatContent.Reset()
	m.chatContent.Open(kindTools, strings.Repeat("  ✓ read  tui/model.go   已读取文件内容  1234567890 abcdefghijklmnop\n", lines))
	m.refreshViewport()
	m.chatViewport.GotoTop()
	return m
}

func TestChatDragWheelAcrossInput(t *testing.T) {
	t.Setenv("SSH_TTY", "test") // 不触碰本机剪贴板
	for _, w := range []int{40, 160} {
		m := scrollSample(w, 24, 200)
		m.input.SetValue("one\ntwo")
		m.input.MoveToBegin()
		layout := m.metrics()
		m = mustModel(m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 3, Y: 1}))
		m = mustModel(m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: 8, Y: 4}))
		wheel := tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 9, Y: layout.inputTextY}
		for i := 0; i < 10; i++ {
			m = mustModel(m.Update(wheel))
		}
		offset := m.chatViewport.YOffset()
		if !m.chatDragging || m.selAnchor != (cellPos{3, 1}) || offset != 30 ||
			m.selEnd != (cellPos{layout.chatW - 1, offset + layout.bodyH - 1}) || m.input.Line() != 0 {
			t.Fatalf("width=%d offset=%d selection=%v..%v", w, offset, m.selAnchor, m.selEnd)
		}
		if strings.Contains(m.chatViewport.GetContent(), ansiReverseOn) {
			t.Fatal("高亮污染历史")
		}
		rows := strings.Split(m.View().Content, "\n")
		for _, row := range rows[:layout.bodyH] {
			if !strings.Contains(row, ansiReverseOn) || ansi.StringWidth(row) != w {
				t.Fatalf("高亮或行宽错误 %q", row)
			}
		}
		wheel.Button = tea.MouseWheelUp
		wheel.Y = 6
		m = mustModel(m.Update(wheel))
		if m.selEnd.line != offset-3+6 {
			t.Fatal("反向滚动未收缩选区")
		}
		m = mustModel(m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: 6, Y: 7}))
		if n := len(strings.Split(m.collectSelectionText(), "\n")); n != offset-3+7 {
			t.Fatalf("跨屏复制行数 %d", n)
		}
		m = mustModel(m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 6, Y: 7}))
		if m.chatDragging || !m.selecting || m.copyHint == "" {
			t.Fatal("松手应复制并保留高亮")
		}
		m = mustModel(m.Update(wheel))
		if m.selecting || strings.Contains(strings.Split(m.View().Content, "\n")[0], ansiReverseOn) {
			t.Fatal("普通滚轮未清掉高亮")
		}
	}
}

func TestChatKeyCancelsOnlyActiveDrag(t *testing.T) {
	t.Setenv("SSH_TTY", "test")
	m := scrollSample(100, 30, 100)
	y := m.metrics().bodyH - 1
	m = mustModel(m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1, Y: 2}))
	m = mustModel(m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: 8, Y: y}))
	release := tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 8, Y: y}
	p := mustModel(m.Update(tea.KeyPressMsg{Code: tea.KeyEsc}))
	p = mustModel(p.Update(m.chatScroll.id))
	p = mustModel(p.Update(release))
	if p.chatDragging || p.selecting || !p.chatViewport.AtTop() || p.copyHint != "" {
		t.Fatal("Esc 应取消拖选和自动滚动，随后松手不应复制")
	}

	key := tea.KeyPressMsg{Code: tea.KeyLeft}
	m = mustModel(m.Update(release))
	m = mustModel(m.Update(key))
	if !m.selecting {
		t.Fatal("普通按键不应清除已完成的选区")
	}
	m = mustModel(m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, Y: 3}))
	m = mustModel(m.Update(key))
	if m.selecting {
		t.Fatal("按键不应恢复已取消的选区")
	}
}

func TestChatEdgeScroll(t *testing.T) {
	t.Setenv("SSH_TTY", "test")
	m := scrollSample(100, 30, 100)
	m.chatViewport.SetYOffset(10)
	click := tea.MouseClickMsg{Button: tea.MouseLeft, X: 4, Y: 5}
	m = mustModel(m.Update(click))
	edge := tea.MouseMotionMsg{Button: tea.MouseLeft, X: 7, Y: m.metrics().bodyH - 1}
	next, cmd := m.Update(edge)
	if cmd == nil {
		t.Fatal("末行没有启动自动滚动")
	}
	m = next.(model)
	for i := 0; i < 3; i++ {
		m = mustModel(m.Update(m.chatScroll.id))
	}
	if m.chatViewport.YOffset() != 13 || m.selEnd.line != 13+edge.Y {
		t.Fatal("停在末行应持续延伸")
	}
	old := m.chatScroll.id
	edge.Y = 0
	m = mustModel(m.Update(edge))
	m = mustModel(m.Update(old))
	m = mustModel(m.Update(m.chatScroll.id))
	if m.selEnd.line != 12 || m.selAnchor.line != 15 {
		t.Fatal("首行反向拖选错误")
	}
	for _, stop := range []tea.Msg{
		tea.MouseMotionMsg{Button: tea.MouseLeft, X: 4, Y: 4},
		tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 7, Y: 0},
		tea.WindowSizeMsg{Width: 120, Height: 30}, tea.BlurMsg{},
	} {
		p := mustModel(m.Update(stop))
		before := p.chatViewport.YOffset()
		p = mustModel(p.Update(m.chatScroll.id))
		if p.chatViewport.YOffset() != before || p.chatScroll.edge != 0 {
			t.Fatalf("%T 后仍在滚动", stop)
		}
	}
	for i := 0; i < 12; i++ {
		next, cmd = m.Update(m.chatScroll.id)
		m = next.(model)
	}
	if cmd != nil || !m.chatViewport.AtTop() || m.chatScroll.edge != 0 || m.selEnd.line != 0 {
		t.Fatal("到达顶部应停止")
	}
}

func TestChatWheelFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, delta := range []int{3, 6} {
			m := scrollSample(100, 30, 500)
			m.chatViewport.MouseWheelDelta = delta
			down := tea.MouseWheelMsg{Button: tea.MouseWheelDown, Y: 3}
			next, cmd := m.Update(down)
			m = next.(model)
			for i := 1; i < 10; i++ {
				next, extra := m.Update(down)
				m = next.(model)
				if extra != nil {
					t.Fatal("重复安排滚动定时器")
				}
			}
			if m.chatViewport.YOffset() != 1 {
				t.Fatal("滚轮首帧应立即前进一行")
			}
			start := time.Now()
			for cmd != nil {
				prev := m.chatViewport.YOffset()
				next, cmd = m.Update(cmd())
				m = next.(model)
				if d := m.chatViewport.YOffset() - prev; d < 0 || d > delta*4 {
					t.Fatalf("连续滚轮位移过于集中 %d", d)
				}
				if time.Since(start) > 100*time.Millisecond {
					t.Fatal("连续滚动拖尾过长")
				}
			}
			if m.chatViewport.YOffset() != delta*10 {
				t.Fatal("丢失滚动距离")
			}
			m = mustModel(m.Update(down))
			old := m.chatScroll.id
			m = mustModel(m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, Y: 3}))
			m = mustModel(m.Update(old))
			if m.chatViewport.YOffset() != delta*10 {
				t.Fatal("反向后旧帧仍生效")
			}
		}
	})
}

func BenchmarkChatDrag(b *testing.B) {
	for _, offset := range []int{0, 1000, 4000} {
		b.Run(fmt.Sprint(offset), func(b *testing.B) {
			m := scrollSample(120, 40, 5000)
			m = mustModel(m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1, Y: 2}))
			m.chatViewport.SetYOffset(offset)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m = mustModel(m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: 8 + i%2, Y: 12}))
				_ = m.View()
			}
		})
	}
}

func TestChatDragToEndWhileStreaming(t *testing.T) {
	m := scrollSample(100, 30, 100)
	m = mustModel(m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 0, Y: 0}))
	m = mustModel(m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: 1, Y: m.metrics().inputTextY}))
	for i := 0; i < 100 && m.chatScroll.edge != 0; i++ {
		m = mustModel(m.Update(m.chatScroll.id))
	}
	if !m.chatViewport.AtBottom() || m.chatScroll.edge != 0 || m.selEnd.line != m.chatViewport.TotalLineCount()-1 ||
		m.selEnd.col != m.chatViewport.Width()-1 || strings.Count(m.collectSelectionText(), "abcdefghijklmnop") != 100 {
		t.Fatal("拖出底边应选到最后一行末尾并停止")
	}
	before := m.chatViewport.YOffset()
	m.chatContent.Append("more output\n")
	m.refreshViewport()
	if m.chatViewport.YOffset() != before || strings.Contains(m.collectSelectionText(), "more output") {
		t.Fatal("拖选期间流式输出不应带走视口或扩展选区")
	}
}

func BenchmarkChatScrollFrame(b *testing.B) {
	for _, size := range [][2]int{{120, 40}, {200, 60}} {
		b.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(b *testing.B) {
			m := scrollSample(size[0], size[1], 5000)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m.chatViewport.SetYOffset(i % 4900)
				_ = m.View()
			}
		})
	}
}

func TestScrollbarGripAndRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, n := range []int{80, 5000} {
			m := scrollSample(120, 40, n)
			layout := m.metrics()
			h, x := layout.bodyH, layout.chatW
			start := n/3 + 1
			m.chatViewport.SetYOffset(start)
			top := -1
			for i, cell := range m.scrollbarDividers(h) {
				if ansi.Strip(cell) != " " {
					top = i
					break
				}
			}
			if top < 1 {
				t.Fatal("未找到滑块")
			}
			m = mustModel(m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: top}))
			m = mustModel(m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: x - 2, Y: top}))
			if !m.scrollbarDragging || m.chatViewport.YOffset() != start {
				t.Fatal("按下或横移导致跳动")
			}
			next, cmd := m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: x, Y: top + 3})
			m = next.(model)
			if cmd == nil || ansi.Strip(m.scrollbarDividers(h)[top]) == " " {
				t.Fatal("拖动时滑块直接跳到目标")
			}
			next, cmd = m.Update(cmd())
			m = next.(model)
			first := m.chatViewport.YOffset()
			if first <= start || float64(first) >= m.chatScroll.motion.target {
				t.Fatal("首帧应位于起点和终点之间")
			}
			for cmd != nil {
				prev := m.chatViewport.YOffset()
				next, cmd = m.Update(cmd())
				m = next.(model)
				if m.chatViewport.YOffset() < prev {
					t.Fatal("拖动中意外反向")
				}
			}
			if ansi.Strip(m.scrollbarDividers(h)[top+3]) == " " {
				t.Fatal("滑块未跟上鼠标")
			}
			next, cmd = m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: x, Y: top})
			m = next.(model)
			if m.scrollbarDragging || cmd == nil || m.chatViewport.YOffset() <= start {
				t.Fatal("松手时不应瞬移")
			}
			for cmd != nil {
				next, cmd = m.Update(cmd())
				m = next.(model)
			}
			if m.chatViewport.YOffset() != start {
				t.Fatal("拖回起点应恢复原始行")
			}
		}
	})
}

func TestScrollbarFastDrag(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := scrollSample(100, 30, 5000)
		h, x := m.metrics().bodyH, m.metrics().chatW
		m.chatViewport.SetYOffset(500)
		m = mustModel(m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: 0}))
		if !m.chatViewport.AtTop() {
			t.Fatal("点击轨道起点应立即回到顶部")
		}
		drag := func(y int) tea.Cmd {
			next, cmd := m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: x, Y: y})
			m = next.(model)
			return cmd
		}
		cmd := drag(h - 1)
		if cmd == nil {
			t.Fatal("未安排动画")
		}
		// 故意让首帧迟到，100ms 的整轨移动在 50ms 时应走到中点。
		time.Sleep(50 * time.Millisecond)
		m = mustModel(m.Update(cmd()))
		mid := m.chatViewport.YOffset()
		if math.Abs(float64(mid)-float64(m.scrollLimit())/2) > 0.5 || ansi.Strip(m.scrollbarDividers(h)[h/2]) == " " {
			t.Fatal("掉帧后正文与滑块没有同步到中点")
		}
		if drag(h-2) != nil || drag(0) != nil || m.chatViewport.YOffset() != mid {
			t.Fatal("同一时刻应合并移动事件")
		}
		time.Sleep(scrollFrame)
		m = mustModel(m.Update(m.chatScroll.id))
		if m.chatViewport.YOffset() >= mid {
			t.Fatal("反向后仍向下滚动")
		}
		// 最后一次移动事件丢失，松手给出新目标，旧定时器继续驱动收尾。
		m = mustModel(m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: x, Y: h - 1}))
		if m.chatViewport.AtBottom() {
			t.Fatal("松手瞬移")
		}
		time.Sleep(110 * time.Millisecond)
		m = mustModel(m.Update(m.chatScroll.id))
		if !m.chatViewport.AtBottom() || m.chatScroll.motion.active() {
			t.Fatal("未按松手位置落到底部")
		}
		m = mustModel(m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: h - 1}))
		drag(0)
		stale := m.chatScroll.id
		m = mustModel(m.Update(tea.WindowSizeMsg{Width: 90, Height: 36}))
		before := m.chatViewport.YOffset()
		m = mustModel(m.Update(stale))
		if m.scrollbarDragging || m.chatViewport.YOffset() != before {
			t.Fatal("窗口变化后仍有拖动残留")
		}
	})
}

func TestScrollbarSubcells(t *testing.T) {
	m := scrollSample(120, 40, 5000)
	h := m.metrics().bodyH
	seen := map[string]bool{}
	for i := 0; i <= 8; i++ {
		m.chatViewport.SetYOffset(int(math.Round(float64(m.scrollLimit()*i) / float64((h-1)*8))))
		cells := m.scrollbarDividers(h)
		for _, cell := range cells {
			if ansi.StringWidth(cell) != 1 {
				t.Fatalf("滚动条宽度异常 %q", cell)
			}
		}
		track := lipgloss.NewStyle().Background(scrollTrackColor).Render(" ")
		if cells[h-1] != track {
			t.Fatal("滑块外的轨道应连续填充背景色")
		}
		if i > 0 && i < 8 {
			glyph := string([]rune("▇▆▅▄▃▂▁")[i-1])
			top := lipgloss.NewStyle().Foreground(scrollThumbColor).Background(scrollTrackColor).Render(glyph)
			bottom := lipgloss.NewStyle().Foreground(scrollTrackColor).Background(scrollThumbColor).Render(glyph)
			if cells[0] != top || cells[1] != bottom {
				t.Fatalf("滑块偏移 %d/8 时上下边缘未与轨道衔接", i)
			}
		}
		seen[strings.Join(cells, "")] = true
	}
	if len(seen) != 9 {
		t.Fatalf("移动一格应经过 8 个子步，实际 %d", len(seen)-1)
	}
}

func TestScrollbarContinuousRetarget(t *testing.T) {
	for _, gap := range []time.Duration{100, 125, 160, 199} {
		gap *= time.Millisecond
		t.Run(gap.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := scrollSample(120, 40, 5000)
				h := m.metrics().bodyH
				m.startScrollbar(0, h)
				m.dragScrollbar(1, h)
				time.Sleep(gap)
				m.advanceChatScroll(m.chatScroll.id)
				m.dragScrollbar(2, h)
				time.Sleep(gap)
				before, speed := m.chatScroll.motion.sample(time.Now())
				if speed <= 0 {
					t.Fatal("慢拖时在下一次跨行前提前停住")
				}
				if cmd := m.dragScrollbar(3, h); cmd != nil {
					t.Fatal("连续拖动不应重复安排定时器")
				}
				after, nextSpeed := m.chatScroll.motion.sample(time.Now())
				if before != after || math.Abs(nextSpeed-speed) > 1e-6 {
					t.Fatal("更新同向目标时位置或速度突变")
				}
				m.dragScrollbar(0, h)
				reversed, v := m.chatScroll.motion.sample(time.Now())
				if reversed != after || v != 0 {
					t.Fatal("反向时应保留当前位置并清除原方向速度")
				}
				pos, v := m.chatScroll.motion.sample(time.Now().Add(scrollFrame))
				if pos >= reversed || v >= 0 {
					t.Fatal("反向后应向新目标移动")
				}
			})
		})
	}
}

func TestScrollbarRestartsAfterPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := scrollSample(120, 40, 5000)
		h := m.metrics().bodyH
		m.startScrollbar(0, h)
		m.dragScrollbar(1, h)
		time.Sleep(200 * time.Millisecond)
		m.advanceChatScroll(m.chatScroll.id)
		m.dragScrollbar(2, h)
		time.Sleep(fullTrackDuration)
		m.advanceChatScroll(m.chatScroll.id)
		if m.chatScroll.motion.active() {
			t.Fatal("停顿后不应沿用上次跨行间隔")
		}
	})
}

func TestScrollbarPartialEdgeGrab(t *testing.T) {
	m := scrollSample(120, 40, 5000)
	h := m.metrics().bodyH
	limit := m.scrollLimit()
	half := int(math.Round(float64(limit) / float64(2*(h-1))))
	for _, tc := range []struct{ start, grab, end, want int }{
		{half, 1, h - 1, limit},
		{limit - half, h - 2, 0, 0},
	} {
		m.resetChatInteraction()
		m.chatViewport.SetYOffset(tc.start)
		m.startScrollbar(tc.grab, h)
		if m.chatViewport.YOffset() != tc.start {
			t.Fatal("抓住局部覆盖格时发生跳动")
		}
		m.dragScrollbar(tc.end, h)
		if m.chatScroll.motion.target != float64(tc.want) {
			t.Fatalf("拖到轨道端点 %d 后未对齐正文端点", tc.end)
		}
	}
}

func TestScrollbarLastPartialCell(t *testing.T) {
	for _, n := range []int{80, 5000} {
		m := scrollSample(120, 40, n)
		h := m.metrics().bodyH
		track := m.chatTrack(h)
		// 最后一个 1/8 格，滑块下缘恰好落在轨道末行。
		m.chatScroll.motion = scrollMotion{duration: time.Second, position: float64(track.maxOffset) * (1 - 1/float64(8*track.travel))}
		cells := m.scrollbarDividers(h)
		top := lipgloss.NewStyle().Foreground(scrollThumbColor).Background(scrollTrackColor).Render("▁")
		bottom := lipgloss.NewStyle().Foreground(scrollTrackColor).Background(scrollThumbColor).Render("▁")
		if cells[h-track.thumb-1] != top || cells[h-1] != bottom {
			t.Fatalf("滑块高度 %d 时末格未正确衔接", track.thumb)
		}
	}
}

func TestVisibleChatLinesMatchViewport(t *testing.T) {
	for _, width := range []int{40, 120} {
		m := scrollSample(width, 24, 100)
		m.chatContent.Open(kindTools, strings.Repeat("中文界面 👋 abcdefghijklmnopqrstuvwxyz\n", 30))
		m.refreshViewport()
		for _, offset := range []int{0, 10, m.chatViewport.TotalLineCount() - m.chatViewport.Height()} {
			m.chatViewport.SetYOffset(offset)
			layout := m.metrics()
			want := padLinesToWidth(m.chatViewport.View(), layout.chatW)
			got := strings.Join(m.visibleChatLines(layout), "\n")
			if ansi.Strip(got) != ansi.Strip(want) {
				t.Fatalf("可见行与 viewport 不一致 width=%d offset=%d", width, offset)
			}
		}
	}
}
