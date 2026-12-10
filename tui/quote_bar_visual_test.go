package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestQuoteBarVisual 验证 Claude Code 风格聊天段渲染：
//   - user:      ❯ 提示符 + 轻度底色抬升条
//   - thinking:  ◌ 暗灰斜体
//   - tools:     ● Name(arg) + Update diff 的 │ 树线 + 失败的 └ 树叶
//   - assistant: ● 首行圆点 + 2 列悬挂缩进（不再每行画竖条）
//   - system:    · 次级系统标记
func TestQuoteBarVisual(t *testing.T) {
	cl := newChatLog(0)

	cl.Open(kindUser, "帮我重构一下 model.go，把工具调用归到独立段。")
	cl.Open(kindThinking, "先查看现有文件结构并梳理消息段边界。")
	cl.Open(kindAssistant, "好的，我先看一下当前结构。\n\n这个文件里现在 ToolCallStartMsg 直接 Append 到 assistant 段，需要切到独立的 tools 段。")
	cl.Open(kindTools, "Read (model.go)\nGrep (refreshViewport)\nUpdate (model.go)\n\n~~~diff\n 42 - oldLine()\n 42 + newLine()\n~~~\n  ✗ Bash 失败: exit status 1\n")
	cl.Open(kindAssistant, "重构已完成。主要做了三件事：\n- 拆出 messageGroup 类型\n- Update 走 dispatch 表\n- 渲染按 segment 缓存")
	cl.Open(kindSystem, "_(已恢复完整会话)_")

	m := &model{}
	const viewportW = 68
	rendered := cl.Render(viewportW, func(raw, kind string, width int) string {
		return renderChatSegment(raw, kind, width, m.renderMarkdown)
	})

	t.Logf("\n=== Claude Code 风格聊天区渲染 (width=%d) ===\n%s\n=== 结束 ===\n", viewportW, rendered)

	stripped := ansi.Strip(rendered)
	for _, want := range []string{"❯ ", "◌ ", "● ", "· ", "Read(model.go)", "Update(model.go)", "  │ ", "  └ "} {
		if !strings.Contains(stripped, want) {
			t.Errorf("missing expected visual marker %q in:\n%s", want, stripped)
		}
	}
	if strings.Contains(stripped, "┃") {
		t.Errorf("legacy ┃ bar should no longer appear in chat transcript:\n%s", stripped)
	}
}
