package tui

import (
	"strings"
	"testing"
	"time"

	"axoncode/agent"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func buildRichSampleModel(w, h int) model {
	m := initModel()
	m.mode = agent.AgentMode_Auto
	m.workingMode = agent.WorkingModeDefault
	m.activeModelID = "deepseek/deepseek-chat"
	m.modelPin = "flash"
	m.models = agent.ModelConfig{
		Flash: agent.ModelEntry{
			BaseURL:       "https://api.deepseek.com/v1",
			Model:         "deepseek-chat",
			ContextWindow: 128000,
		},
		Pro: agent.ModelEntry{
			BaseURL:       "https://api.deepseek.com/v1",
			Model:         "deepseek-reasoner",
			ContextWindow: 128000,
		},
	}
	m.balance = "¥110.00"
	m.workspace = "/Users/dev/github/AxonCode"
	m.version = "0.4.2"
	m.lastUsage = &agent.UsageInfo{
		PromptTokens:         24500,
		CompletionTokens:     1420,
		PromptCacheHitTokens: 19600,
	}
	m.turnElapsed = 4200 * time.Millisecond
	m.turnToolCalls = 3

	wm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = wm.(model)

	m.chatContent.Open(kindBanner, "AxonCode")
	m.chatContent.Open(kindUser, "请帮我检查 view.go 的布局并优化底部状态栏显示")
	m.chatContent.Open(kindThinking, "需要检查 frameMetrics 与状态栏的响应式折算。")
	m.chatContent.Open(kindTools, "Read (tui/view.go)\nUpdate (tui/view.go)\n\n~~~diff\n 147 - rightW = rightPanelWidth\n 147 + statusH = m.statusBarHeight()\n~~~\n")
	m.chatContent.Open(kindAssistant, "已完成重构，改为单列全宽布局：\n\n- 聊天区使用 `●` 圆点与 2 列悬挂缩进\n- 输入框上下由细线包裹\n- 状态栏移至底部并移除 ASCII logo")
	m.refreshViewport()
	return m
}

// TestViewFrameDimensionsAndCleanliness 验证多档终端尺寸下整帧精确锁定 width × height，
// 无裸控制字符、无溢出，且不再渲染 AxonCode ASCII 块字 logo。
func TestViewFrameDimensionsAndCleanliness(t *testing.T) {
	sizes := []struct{ w, h int }{
		{120, 34},
		{100, 28},
		{80, 24},
		{50, 14},
		{36, 10},
		{30, 7},
	}
	for _, sz := range sizes {
		m := buildRichSampleModel(sz.w, sz.h)
		out := m.View().Content
		lines := strings.Split(out, "\n")
		if len(lines) != sz.h {
			t.Errorf("%dx%d: line count = %d, want %d", sz.w, sz.h, len(lines), sz.h)
		}
		for i, ln := range lines {
			if w := lineDisplayWidth(ln); w != sz.w {
				t.Errorf("%dx%d line %d: width = %d, want %d (%q)", sz.w, sz.h, i, w, sz.w, ansi.Strip(ln))
			}
			if r := firstCursorMover(ln); r != 0 {
				t.Errorf("%dx%d line %d: raw cursor mover 0x%02X", sz.w, sz.h, i, r)
			}
		}
		plain := ansi.Strip(out)
		// 确认旧版 3×3 block-art logo 已彻底移除
		for _, banned := range []string{"█▀▄", "▀▄▀", " -code"} {
			if strings.Contains(plain, banned) {
				t.Errorf("%dx%d: legacy ASCII logo fragment %q still rendered", sz.w, sz.h, banned)
			}
		}
	}
}

// TestViewVisualInspection 输出 100×28 完整渲染帧供目视检查整体排版与对齐。
func TestViewVisualInspection(t *testing.T) {
	m := buildRichSampleModel(100, 28)
	m.upgradeAvailable = true
	m.latestVersion = "0.5.0"
	m.plan = &planState{items: []agent.PlanItem{
		{ID: "1", Title: "Refactor styles", Status: agent.PlanStatusDone},
		{ID: "2", Title: "Redesign status bar", Status: agent.PlanStatusRunning},
	}}
	m.planKind = "todo"
	out := m.View().Content
	plain := ansi.Strip(out)
	t.Logf("\n=== 100x28 Full Frame (plain) ===\n%s\n=== End ===\n", plain)

	// 核心区域元素断言
	for _, want := range []string{
		"❯ ",
		"● ",
		"Read(tui/view.go)",
		"Update(tui/view.go)",
		strings.Repeat("─", 100),
		"▸ auto",
		"deepseek-chat",
		"ctx ",
		"19%",
		"api.deepseek.com",
		"¥110.00",
		"todo 1/2",
		"v0.4.2 ↑ 0.5.0",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("rendered frame missing expected element %q", want)
		}
	}
}

// TestToggleStatusPanelExpandsChatHeight 验证 Ctrl+B / /status 显隐底部状态栏时，
// 状态栏行数在 2 ↔ 0 之间切换，聊天视口高度相应增减。
func TestToggleStatusPanelExpandsChatHeight(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	m := buildRichSampleModel(100, 28)
	if m.hideStatusPanel {
		t.Fatal("expected status bar visible initially")
	}
	w1, h1 := m.layout()
	if w1 != 99 {
		t.Fatalf("chatW = %d, want 99 (full width minus 1 scrollbar col)", w1)
	}

	m.toggleStatusPanel()
	if !m.hideStatusPanel {
		t.Fatal("expected hideStatusPanel=true after toggle")
	}
	w2, h2 := m.layout()
	if w2 != w1 {
		t.Errorf("chatW should stay full-width (%d), got %d", w1, w2)
	}
	if h2 != h1+2 {
		t.Errorf("hiding 2-row bottom status bar should expand vpH by 2: before=%d after=%d", h1, h2)
	}
	plain := ansi.Strip(m.View().Content)
	if strings.Contains(plain, "api.deepseek.com") {
		t.Error("status bar content should not render when hidden")
	}
}

// TestCommandPaletteWindowedFit 验证在 20 行终端里输入 "/" 打开全部 37 条命令时，
// palette 通过窗口滚动严格停在输入框上细线之上，不越界且选中项始终可见。
func TestCommandPaletteWindowedFit(t *testing.T) {
	m := buildRichSampleModel(90, 20)
	m.input.SetValue("/")
	m.commandPaletteIdx = 25

	out := m.View().Content
	lines := strings.Split(out, "\n")
	if len(lines) != 20 {
		t.Fatalf("frame height = %d, want 20", len(lines))
	}
	plain := ansi.Strip(out)
	if !strings.Contains(plain, "26/") {
		t.Errorf("expected windowed palette counter '26/N' in frame:\n%s", plain)
	}
	// 输入框的 "❯ /" 必须完好保留在 inputTextY 行，没被 palette 覆盖
	mtr := m.metrics()
	inputLine := ansi.Strip(lines[mtr.inputTextY])
	if !strings.Contains(inputLine, "❯ /") {
		t.Errorf("input row at Y=%d should still show '❯ /', got %q", mtr.inputTextY, inputLine)
	}
}

// TestSelectionStripsClaudeCodePrefixes 验证选区复制会干净剥离新的 ● / ❯ / ◌ / · / │ / └ 前缀。
func TestSelectionStripsClaudeCodePrefixes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"● hello assistant", "hello assistant"},
		{"❯ hello user", "hello user"},
		{"◌ thinking...", "thinking..."},
		{"· system notice", "system notice"},
		{"  │  42 + added", " 42 + added"},
		{"  └ ✗ Bash 失败", "✗ Bash 失败"},
		{"┃ legacy bar", "legacy bar"},
	}
	for _, tc := range cases {
		if got := stripQuoteBarPrefix(tc.in); got != tc.want {
			t.Errorf("stripQuoteBarPrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestStreamingAndQueuedLayout 验证流式运行 + 排队消息 + 右对齐中断提示 + 滚动条显隐。
func TestStreamingAndQueuedLayout(t *testing.T) {
	m := buildRichSampleModel(100, 24)
	m.streaming = true
	m.thinking = true
	m.status = "tool"
	m.activeTool = "Grep"
	m.turnStartedAt = time.Now().Add(-3 * time.Second)
	m.queuedInput = []string{"顺便检查一下单元测试", "还有文档注释"}

	out := m.View().Content
	lines := strings.Split(out, "\n")
	if len(lines) != 24 {
		t.Fatalf("frame height = %d, want 24", len(lines))
	}
	plain := ansi.Strip(out)
	for _, want := range []string{"Grep", T("footer.interrupt"), "↳ 顺便检查一下单元测试", "↳ 还有文档注释"} {
		if !strings.Contains(plain, want) {
			t.Errorf("streaming frame missing %q:\n%s", want, plain)
		}
	}

	// 内容未溢出时，最右侧滚动条列应为空白（零干扰）
	mtr := m.metrics()
	if m.chatViewport.TotalLineCount() <= m.chatViewport.Height() {
		for y := 0; y < mtr.bodyH; y++ {
			if !strings.HasSuffix(ansi.Strip(lines[y]), " ") {
				t.Fatalf("non-overflow chat should not draw scrollbar thumb on line %d", y)
			}
		}
	}

	// 塞入超多行触发溢出后，最右侧滚动条滑块应出现
	for i := 0; i < 40; i++ {
		m.chatContent.Open(kindAssistant, "overflow line test content")
	}
	m.refreshViewport()
	overflowLines := strings.Split(ansi.Strip(m.View().Content), "\n")
	hasThumb := false
	for y := 0; y < m.metrics().bodyH; y++ {
		if !strings.HasSuffix(overflowLines[y], " ") {
			hasThumb = true
			break
		}
	}
	if !hasThumb {
		t.Error("overflow chat should display right-edge scrollbar thumb")
	}
}

func TestQueuedInputKeepsFirstChatLineReachable(t *testing.T) {
	m := buildRichSampleModel(100, 24)
	m.chatContent.Reset()
	m.chatContent.Open(kindSystem, "first chat line")
	for i := 0; i < 40; i++ {
		m.chatContent.Open(kindSystem, "later chat line")
	}
	m.queuedInput = []string{"queued request"}
	m.refreshViewport()
	m.chatViewport.GotoTop()
	if !strings.Contains(ansi.Strip(m.View().Content), "first chat line") {
		t.Fatal("the first chat line was clipped even at the top of the viewport")
	}
	if got, want := m.chatViewport.Height(), m.metrics().bodyH; got != want {
		t.Fatalf("viewport height = %d, visible chat height = %d", got, want)
	}
}

func TestFloatingPalettePreservesStatusBar(t *testing.T) {
	m := buildBannerSampleModel(100, 40)
	m.hideStatusPanel = false
	m.refreshViewport()
	metrics := m.metrics()
	if metrics.statusBarH == 0 || m.height-metrics.statusBarY-metrics.statusBarH < 4 {
		t.Fatal("test requires a visible status bar above a downward-opening palette")
	}
	before := strings.Split(ansi.Strip(m.View().Content), "\n")
	m.input.SetValue("/")
	m.syncInputHeight()
	after := strings.Split(ansi.Strip(m.View().Content), "\n")
	for y := metrics.statusBarY; y < metrics.statusBarY+metrics.statusBarH; y++ {
		if before[y] != after[y] {
			t.Fatalf("palette overwrote status at row %d: %q, want %q", y, after[y], before[y])
		}
	}
	if row := metrics.statusBarY + metrics.statusBarH; before[row] == after[row] {
		t.Fatal("expected the palette to open below the status bar")
	}
}

// TestLightThemeFullFrame 验证亮色主题切换后整帧可正常渲染、不崩溃、宽度严格对齐。
func TestLightThemeFullFrame(t *testing.T) {
	savedDark, savedApplied := darkBackground, themeApplied
	t.Cleanup(func() {
		darkBackground, themeApplied = savedDark, savedApplied
		applyThemeForce()
	})
	applyTheme(false)

	m := buildRichSampleModel(96, 26)
	m.mode = agent.AgentMode_Plan
	out := m.View().Content
	lines := strings.Split(out, "\n")
	if len(lines) != 26 {
		t.Fatalf("light frame height = %d, want 26", len(lines))
	}
	for i, ln := range lines {
		if w := lineDisplayWidth(ln); w != 96 {
			t.Fatalf("light frame line %d width = %d, want 96", i, w)
		}
	}
	if !strings.Contains(ansi.Strip(out), "▸ plan") {
		t.Error("expected '▸ plan' mode badge in status bar")
	}
}
