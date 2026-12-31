package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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
	for _, delta := range []int{3, 6} {
		m := scrollSample(100, 30, 200)
		m.chatViewport.MouseWheelDelta = delta
		down := tea.MouseWheelMsg{Button: tea.MouseWheelDown, Y: 3}
		m = mustModel(m.Update(down))
		first := m.chatViewport.YOffset()
		if first <= 0 || first >= delta {
			t.Fatal("滚轮首帧应立即移动一部分")
		}
		next, cmd := m.Update(down)
		m = next.(model)
		if cmd != nil || m.chatViewport.YOffset() != first {
			t.Fatal("连续滚轮应合并")
		}
		for i := 0; i < 8 && m.chatScroll.remaining != 0; i++ {
			m = mustModel(m.Update(m.chatScroll.id))
		}
		if m.chatViewport.YOffset() != 2*delta {
			t.Fatal("丢失滚动距离")
		}
		m = mustModel(m.Update(down))
		old := m.chatScroll.id
		m = mustModel(m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, Y: 3}))
		m = mustModel(m.Update(old))
		if m.chatViewport.YOffset() != 2*delta {
			t.Fatal("反向后旧帧仍生效")
		}
	}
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
