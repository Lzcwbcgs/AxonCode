package tui

import (
	"os"
	"strings"
	"testing"

	"axoncode/agent"
	"axoncode/session"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func buildBannerSampleModel(w, h int) model {
	m := initModel()
	m.mode = agent.AgentMode_Auto
	m.workingMode = agent.WorkingModeDefault
	m.activeModelID = "deepseek/deepseek-chat"
	m.modelPin = "auto"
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
	for _, want := range []string{"AxonCode v0.4.2", "█████╗", "快速开始", "当前会话", "deepseek-chat [auto]"} {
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

// TestCleanStartupNoHistoryOrModeSpam 验证真实启动路径 initialModel：
// 即使磁盘上已存在旧 history.gob 与残留的 "当前模式: auto, 模型: pro" jsonl 记录，
// 启动时也不会把旧聊天记录或重复模式提示倾倒在顶部，同时保留旧会话可在 /sessions 恢复。
func TestCleanStartupNoHistoryOrModeSpam(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// 预先写入旧会话 history.gob 与 3 条历史残留的 "当前模式: auto, 模型: pro" jsonl
	sess, err := session.New(ws)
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
	m := initialModel(models, false, "0.4.2", nil, nil, "")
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
	convs := m.session.ListConversations()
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
