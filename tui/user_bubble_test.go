package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestRenderUserBubbleNoOverflow 验证用户消息里的超长无空格单行（日志/JSON/minified 代码）
// 会被硬折行、且每行都补白到统一宽度铺满 chat 区，首行带 "❯ " 前缀、续行 2 空格悬挂缩进，
// 不横向溢出且不出现二次折行导致的交替空行。
func TestRenderUserBubbleNoOverflow(t *testing.T) {
	const viewportW = 40
	longNoSpace := strings.Repeat("x", 200)
	out := renderUserBubble(longNoSpace, viewportW)

	lines := strings.Split(out, "\n")
	if len(lines) == 0 {
		t.Fatal("empty output")
	}
	for i, line := range lines {
		plain := ansi.Strip(line)
		w := ansi.StringWidth(plain)
		if w != viewportW {
			t.Fatalf("line %d width %d != viewportW %d (overflow or broken padding): %q", i, w, viewportW, plain)
		}
		if i == 0 && !strings.HasPrefix(plain, "❯ ") {
			t.Fatalf("line 0 should start with ❯ , got %q", plain)
		}
		if i > 0 && !strings.HasPrefix(plain, "  ") {
			t.Fatalf("line %d should have 2-space hanging indent, got %q", i, plain)
		}
		if strings.Trim(plain, "❯ ") == "" {
			t.Fatalf("line %d is a blank/padding-only row (double-wrap regression): %q", i, plain)
		}
	}
}

// TestRenderUserBubbleNormalText 验证普通带空格与多行文本仍正常渲染。
func TestRenderUserBubbleNormalText(t *testing.T) {
	out := renderUserBubble("hello world\nsecond line", 40)
	plain := ansi.Strip(out)
	if !strings.Contains(plain, "❯ hello world") || !strings.Contains(plain, "  second line") {
		t.Fatalf("normal text lost or misaligned:\n%s", plain)
	}
}
