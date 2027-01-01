package tui

import (
	"strings"
	"testing"

	"axoncode/agent"
	"axoncode/app"
	"axoncode/session"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func buildBannerSampleModel(w, h int) model {
	m := initModel()
	m.mode = agent.AgentMode_Auto
	m.workingMode = agent.WorkingModeDefault
	m.activeModelID = "deepseek/deepseek-chat"
	m.modelPin = "flash"
	m.workspace = "/Users/dev/github/AxonCode"
	m.version = "0.4.2"

	wm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = wm.(model)
	m.openWelcomeBanner()
	return m
}

// TestPixelSpriteAndWordmarkGeometry 验证像素风 Axon 徽标（14×6）与 AXON ASCII 艺术字（38×6）
// 的精确行列尺寸与等宽对齐，确保暗/亮双主题下都不会出现偏移或锯齿。
func TestPixelSpriteAndWordmarkGeometry(t *testing.T) {
	if len(axonPixelSprite) != 12 {
		t.Fatalf("axonPixelSprite row count = %d, want 12 (6 terminal rows)", len(axonPixelSprite))
	}
	for i, row := range axonPixelSprite {
		if len(row) != 14 {
			t.Errorf("axonPixelSprite[%d] width = %d, want 14 (%q)", i, len(row), row)
		}
	}

	sprite := renderPixelSprite(axonPixelSprite, bannerSpritePalette())
	if len(sprite) != 6 {
		t.Fatalf("rendered sprite lines = %d, want 6", len(sprite))
	}
	for i, ln := range sprite {
		if w := lineDisplayWidth(ln); w != 14 {
			t.Errorf("sprite line %d display width = %d, want 14 (%q)", i, w, ansi.Strip(ln))
		}
		if w := ansi.StringWidthWc(ln); w != 14 {
			t.Errorf("sprite line %d wcwidth = %d, want 14 (%q)", i, w, ansi.Strip(ln))
		}
	}

	wordmark := renderAxonWordmark()
	if len(wordmark) != 6 {
		t.Fatalf("wordmark lines = %d, want 6", len(wordmark))
	}
	for i, ln := range wordmark {
		if w := lineDisplayWidth(ln); w != 38 {
			t.Errorf("wordmark line %d display width = %d, want 38 (%q)", i, w, ansi.Strip(ln))
		}
		if w := ansi.StringWidthWc(ln); w != 38 {
			t.Errorf("wordmark line %d wcwidth = %d, want 38 (%q)", i, w, ansi.Strip(ln))
		}
	}
}

// TestWelcomeBannerResponsiveTiers 验证 4 档响应式宽度及边界宽度下：
// 每行等宽对齐、圆角边框完整闭合、无溢出、无裸控制字符。
func TestWelcomeBannerResponsiveTiers(t *testing.T) {
	widths := []int{140, 120, 105, 104, 99, 95, 94, 79, 61, 60, 49, 45, 44, 35, 29, 16, 10}
	m := buildBannerSampleModel(100, 28)

	for _, w := range widths {
		out := m.renderWelcomeBanner(w)
		if out == "" {
			t.Fatalf("width=%d: empty banner", w)
		}
		if r := firstCursorMover(out); r != 0 {
			t.Errorf("width=%d: contains raw cursor mover 0x%02X", w, r)
		}
		lines := strings.Split(out, "\n")
		firstW := lineDisplayWidth(lines[0])
		if firstW > w {
			t.Errorf("width=%d: line 0 overflows (%d > %d)", w, firstW, w)
		}
		if w >= 16 {
			wantW := bannerCardWidth(w)
			for i, ln := range lines {
				if lw := lineDisplayWidth(ln); lw != wantW {
					t.Errorf("width=%d line %d: width = %d, want %d (%q)", w, i, lw, wantW, ansi.Strip(ln))
				}
			}
			topPlain := ansi.Strip(lines[0])
			botPlain := ansi.Strip(lines[len(lines)-1])
			if !strings.HasPrefix(topPlain, "╭") || !strings.HasSuffix(topPlain, "╮") {
				t.Errorf("width=%d: malformed top border %q", w, topPlain)
			}
			if !strings.HasPrefix(botPlain, "╰") || !strings.HasSuffix(botPlain, "╯") {
				t.Errorf("width=%d: malformed bottom border %q", w, botPlain)
			}
		}
	}
}

// TestWelcomeBannerBilingualAndTheme 验证中/英语言切换与暗/亮主题切换后横幅内容与色板同步刷新。
func TestWelcomeBannerBilingualAndTheme(t *testing.T) {
	savedLang := CurrentLang()
	savedDark, savedApplied := darkBackground, themeApplied
	t.Cleanup(func() {
		currentLang.Store(savedLang)
		darkBackground, themeApplied = savedDark, savedApplied
		applyThemeForce()
	})

	currentLang.Store(LangZH)
	m := buildBannerSampleModel(104, 28)
	zhPlain := ansi.Strip(m.View().Content)
	for _, want := range []string{"AxonCode v0.4.2", "█████╗", "快速开始", "当前会话", "deepseek-chat [flash]"} {
		if !strings.Contains(zhPlain, want) {
			t.Errorf("ZH banner missing %q:\n%s", want, zhPlain)
		}
	}

	// 切换英文并仅刷新横幅缓存
	currentLang.Store(LangEN)
	m.invalidateBanner()
	m.refreshViewport()
	enPlain := ansi.Strip(m.View().Content)
	for _, want := range []string{"AxonCode v0.4.2", "Quick start", "Session", "Terminal Coding Agent"} {
		if !strings.Contains(enPlain, want) {
			t.Errorf("EN banner missing %q:\n%s", want, enPlain)
		}
	}

	// 切换亮色主题并验证全帧严格对齐
	applyTheme(false)
	m.chatContent.InvalidateRender()
	m.refreshViewport()
	lightFrame := m.View().Content
	for i, ln := range strings.Split(lightFrame, "\n") {
		if w := lineDisplayWidth(ln); w != 104 {
			t.Fatalf("light frame line %d width = %d, want 104", i, w)
		}
	}
}

// TestWelcomeBannerVisualGallery 输出宽/中/窄三档完整启动屏供人工目视验收。
func TestWelcomeBannerVisualGallery(t *testing.T) {
	savedLang := CurrentLang()
	t.Cleanup(func() { currentLang.Store(savedLang) })

	for _, tc := range []struct {
		name string
		lang Lang
		w, h int
	}{
		{"Wide-100x26-ZH", LangZH, 100, 26},
		{"Wide-108x26-EN", LangEN, 108, 26},
		{"Medium-80x24-ZH", LangZH, 80, 24},
		{"Narrow-50x18-ZH", LangZH, 50, 18},
		{"Compact-36x12-ZH", LangZH, 36, 12},
	} {
		currentLang.Store(tc.lang)
		m := buildBannerSampleModel(tc.w, tc.h)
		plain := ansi.Strip(m.View().Content)
		t.Logf("\n=== %s ===\n%s\n=== End %s ===\n", tc.name, plain, tc.name)
	}
}

// TestDynamicInputPositionFlow 验证 Claude Code 风格动态流式输入框定位：
//   - 刚启动时紧贴欢迎横幅下方（上方区域），输入 "/" 时菜单顺势向下展开不遮挡横幅
//   - 对话增长时输入框与光标同步下移
//   - 内容超过一屏后自然停靠在底部并显示滚动条，输入 "/" 时菜单向上展开
func TestDynamicInputPositionFlow(t *testing.T) {
	m := buildBannerSampleModel(100, 30)

	// 1. 刚启动：仅 11 行横幅，输入框应紧贴横幅下方（而非锁死在最底端）
	m0 := m.metrics()
	if m0.bodyH >= m0.maxBodyH {
		t.Fatalf("startup should float input below banner: bodyH=%d maxBodyH=%d", m0.bodyH, m0.maxBodyH)
	}
	if m0.inputTopBarY != m0.bodyH+1 {
		t.Fatalf("inputTopBarY = %d, want %d (bodyH+1)", m0.inputTopBarY, m0.bodyH+1)
	}
	v0 := m.View()
	if v0.Cursor == nil || v0.Cursor.Position.Y != m0.inputTextY {
		t.Fatalf("cursor Y should track floating inputTextY=%d, got %+v", m0.inputTextY, v0.Cursor)
	}

	// 悬浮态输入 "/"：命令面板应向下展开，不覆盖顶部横幅
	m.input.SetValue("/")
	palView := ansi.Strip(m.View().Content)
	palLines := strings.Split(palView, "\n")
	if len(palLines) != 30 {
		t.Fatalf("frame height = %d, want 30", len(palLines))
	}
	if !strings.Contains(palLines[0], "AxonCode v0.4.2") {
		t.Errorf("floating palette should not cover top banner line 0: %q", palLines[0])
	}
	if !strings.Contains(palLines[m0.inputTextY], "❯ /") {
		t.Errorf("input line at Y=%d should stay intact: %q", m0.inputTextY, palLines[m0.inputTextY])
	}
	belowBlock := strings.Join(palLines[m0.inputBotBarY+1:], "\n")
	if !strings.Contains(belowBlock, "/plan") && !strings.Contains(belowBlock, "/auto") && !strings.Contains(belowBlock, "/help") {
		t.Errorf("floating palette should open below input box:\n%s", belowBlock)
	}
	m.input.SetValue("")

	// 2. 对话增长（仍未满屏）：输入框随内容自然向下移动
	m.chatContent.Open(kindUser, "帮我看看项目结构")
	m.chatContent.Open(kindAssistant, "好的，项目包含 agent / tui / tools 等模块。")
	m.refreshViewport()
	m1 := m.metrics()
	if m1.bodyH <= m0.bodyH || m1.bodyH >= m1.maxBodyH {
		t.Fatalf("mid-chat should slide input down between startup and docked: start=%d mid=%d max=%d",
			m0.bodyH, m1.bodyH, m1.maxBodyH)
	}
	if m1.inputTopBarY <= m0.inputTopBarY {
		t.Fatalf("inputTopBarY should advance downward: before=%d after=%d", m0.inputTopBarY, m1.inputTopBarY)
	}

	// 3. 对话超过一屏：输入框停靠到底部，状态栏紧贴屏幕底边
	for i := 0; i < 30; i++ {
		m.chatContent.Open(kindAssistant, "更多回复内容行")
	}
	m.refreshViewport()
	m2 := m.metrics()
	if m2.bodyH != m2.maxBodyH {
		t.Fatalf("overflow chat should dock input at bottom: bodyH=%d maxBodyH=%d", m2.bodyH, m2.maxBodyH)
	}
	if m2.statusBarY+m2.statusBarH != 30 {
		t.Fatalf("docked status bar should reach bottom row 30: statusBarY=%d statusBarH=%d",
			m2.statusBarY, m2.statusBarH)
	}
}

// TestCleanStartupNoHistoryOrModeSpam 验证真实启动路径 initialModel：
// 即使磁盘上已存在旧 history.gob 与残留的 "当前模式: auto, 模型: pro" jsonl 记录，
// 启动时也不会把旧聊天记录或重复模式提示倾倒在顶部，同时保留旧会话可在 /sessions 恢复。
func TestCleanStartupNoHistoryOrModeSpam(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(t.TempDir())

	// 预先写入旧会话 history.gob 与 3 条历史残留的 "当前模式: auto, 模型: pro" jsonl
	// 和 app.Open 一样按当前目录定位，避免 macOS 上 /var 和 /private/var 产生两个会话 ID。
	sess, err := session.New(".")
	if err != nil {
		t.Fatalf("session.New: %v", err)
	}
	oldHist := []agent.ChatMessage{
		{Role: "user", Content: "昨天的旧问题"},
		{Role: "assistant", Content: "昨天的旧回答"},
	}
	if err := sess.SaveGob("history.gob", oldHist); err != nil {
		t.Fatalf("SaveGob: %v", err)
	}
	for i := 0; i < 3; i++ {
		_ = sess.Append("assistant", "当前模式: auto, 模型: pro")
	}

	models := agent.ModelConfig{
		Flash: agent.ModelEntry{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"},
		Pro:   agent.ModelEntry{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-reasoner"},
	}
	runtime, openErr := app.Open(models)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer runtime.Close()
	if runtime.Session.SessionID() != sess.SessionID() {
		t.Fatalf("startup opened %q, seeded %q", runtime.Session.RootDir(), sess.RootDir())
	}
	m := initialModel(models, false, "0.4.2", runtime, "")
	wm, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 28})
	m = wm.(model)

	plain := ansi.Strip(m.View().Content)
	lines := strings.Split(plain, "\n")

	// 1. 第 0 行必须是顶部欢迎横幅，绝不能被旧消息或重复模式提示挤下去
	if !strings.Contains(lines[0], "AxonCode v0.4.2") {
		t.Errorf("line 0 should start with welcome banner, got:\n%s", plain)
	}
	for _, unwanted := range []string{"昨天的旧问题", "昨天的旧回答", "当前模式: auto", "以上为历史对话"} {
		if strings.Contains(plain, unwanted) {
			t.Errorf("clean startup should not render %q:\n%s", unwanted, plain)
		}
	}

	// 2. 启动未发消息前不新建空会话目录，但标记 pendingNewConv=true 保护旧会话
	if !m.pendingNewConv {
		t.Fatal("expected pendingNewConv=true when prior history.gob exists")
	}
	convs := m.service.Sessions()
	if len(convs) != 1 {
		t.Fatalf("startup should not create extra empty convs before first message: got %d", len(convs))
	}
	if convs[0].Title != "昨天的旧问题" {
		t.Errorf("prior default conv title should be backfilled, got %q", convs[0].Title)
	}

	// 3. 通过 /sessions 仍能完整切回旧会话
	m.openSessionListModal()
	m.submitSessionSwitch()
	if m.pendingNewConv {
		t.Fatal("pendingNewConv should clear after switching to a prior conversation")
	}
	restored := ansi.Strip(m.View().Content)
	if !strings.Contains(restored, "昨天的旧问题") || !strings.Contains(restored, "昨天的旧回答") {
		t.Errorf("switching via /sessions should restore prior history:\n%s", restored)
	}
}

// TestActivityBreathingSpacing 验证发送消息进入思考/流式状态后，
// 思考状态行上下均留出 1 行呼吸空隙，不再紧贴上方消息或下方输入框细线。
func TestActivityBreathingSpacing(t *testing.T) {
	m := buildBannerSampleModel(100, 30)
	m.chatContent.Open(kindUser, "帮我检查一下登录流程")
	m.streaming = true
	m.thinking = true
	m.status = "thinking"
	m.refreshViewport()

	mtr := m.metrics()
	if mtr.activityTopGap != 1 || mtr.activityBotGap != 1 {
		t.Fatalf("streaming activity should have 1-row top & bottom breathing gaps: top=%d bot=%d",
			mtr.activityTopGap, mtr.activityBotGap)
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if strings.TrimSpace(lines[mtr.activityY]) != "" {
		t.Errorf("expected blank breathing line above thinking at Y=%d, got %q", mtr.activityY, lines[mtr.activityY])
	}
	if !strings.Contains(lines[mtr.activityY+1], T("footer.thinking")) {
		t.Errorf("expected thinking line at Y=%d, got %q", mtr.activityY+1, lines[mtr.activityY+1])
	}
	if strings.TrimSpace(lines[mtr.activityY+2]) != "" {
		t.Errorf("expected blank breathing line below thinking at Y=%d, got %q", mtr.activityY+2, lines[mtr.activityY+2])
	}
	if !strings.HasPrefix(lines[mtr.inputTopBarY], "────") {
		t.Errorf("expected top input rule at Y=%d, got %q", mtr.inputTopBarY, lines[mtr.inputTopBarY])
	}
}

// TestAutoExpandingInputBox 验证输入框初始为紧凑单行（上细线 + 1 行正文 + 下细线），
// 输入多行或超宽软换行时自动增高至上限，清空后自动回落为单行。
func TestAutoExpandingInputBox(t *testing.T) {
	m := buildBannerSampleModel(80, 30)

	// 1. 初始空态：紧凑单行（上下 ─ 细线直接包裹单行输入，无多余空行）
	m0 := m.metrics()
	if m0.inputTextRows != 1 {
		t.Fatalf("initial input should be 1 row: rows=%d", m0.inputTextRows)
	}
	if m0.inputTextY != m0.inputTopBarY+1 {
		t.Fatalf("inputTextY = %d, want inputTopBarY+1 (%d)", m0.inputTextY, m0.inputTopBarY+1)
	}
	if m0.inputBotBarY != m0.inputTextY+1 {
		t.Fatalf("inputBotBarY = %d, want inputTextY+1 (%d)", m0.inputBotBarY, m0.inputTextY+1)
	}

	// 2. 通过 Ctrl+J 插入两处换行 → 自动增高到 3 行
	for i := 0; i < 2; i++ {
		mm, _ := m.Update(tea.KeyPressMsg(tea.Key{Code: 'j', Mod: tea.ModCtrl}))
		m = mm.(model)
	}
	m1 := m.metrics()
	if m1.inputTextRows != 3 {
		t.Fatalf("after 2 newlines inputTextRows = %d, want 3", m1.inputTextRows)
	}
	if m1.inputBotBarY-m1.inputTopBarY != 3+1 {
		t.Fatalf("expanded box span = %d, want 4", m1.inputBotBarY-m1.inputTopBarY)
	}

	// 3. 插入超出上限的多行 → 夹在 inputMaxTextRows
	m.input.SetValue("1\n2\n3\n4\n5\n6\n7\n8\n9")
	m.syncInputHeight()
	if got := m.metrics().inputTextRows; got != inputMaxTextRows {
		t.Fatalf("overflow multiline inputTextRows = %d, want %d", got, inputMaxTextRows)
	}

	// 4. 超宽单行软折行 → 自动增高
	m.input.SetValue(strings.Repeat("测试", 60))
	m.syncInputHeight()
	if got := m.metrics().inputTextRows; got < 2 {
		t.Fatalf("wrapped long single line should expand inputTextRows >= 2, got %d", got)
	}

	// 5. Ctrl+C 清空 → 自动回落 1 行
	mm, _ := m.Update(tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl}))
	m = mm.(model)
	if got := m.metrics().inputTextRows; got != 1 {
		t.Fatalf("cleared input should shrink back to 1 row, got %d", got)
	}
}
