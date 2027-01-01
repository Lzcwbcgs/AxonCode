package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
)

// === Claude Code 风格设计令牌（暗色 / 亮色双档自适应）===
//
// 视觉原则：
//   - 克制、科学、低噪声：以中性灰建立层次，仅对语义信号（模式、工具、错误、进度）着彩
//   - 品牌主色采用温润陶土橙（#D7875F / ANSI 173，亮底深陶土 166），冷静辅助色用石板蓝
//   - 所有 256-color 令牌均由 applyTheme 在 dark / light 两档间成套切换，保证白底/黑底高可读
var (
	// 层级文本与线条
	strongFgColor color.Color = lipgloss.Color("255") // 主文本（正文、标题、用户消息）
	softFgColor   color.Color = lipgloss.Color("250") // 次文本（参数、选项、路径）
	dimColor      color.Color = lipgloss.Color("244") // 弱化文本（标签、快捷键、耗时）
	subtleColor   color.Color = lipgloss.Color("240") // 极弱辅助（次级提示、空闲占位）
	borderColor   color.Color = lipgloss.Color("239") // 输入框上下细线、弹窗柔和边框

	// 语义强调色
	highlightColor color.Color = lipgloss.Color("173") // 温润陶土橙：提示符 ❯、活跃态、主强调
	accentColor    color.Color = lipgloss.Color("110") // 石板蓝：次强调（plan 模式、pro 标签、弹窗标题）
	okColor        color.Color = lipgloss.Color("108") // 鼠尾草绿：完成、auto 模式、就绪
	warnColor      color.Color = lipgloss.Color("179") // 暖琥珀：review 模式、警告、高占用
	errColor       color.Color = lipgloss.Color("167") // 克制绯红：错误、失败、临界占用
	infoColor      color.Color = lipgloss.Color("110") // 信息蓝：plan 模式、docker 沙箱

	// 聊天区表面与标记色
	userBubbleBg      color.Color = lipgloss.Color("236") // 用户消息轻度抬升底色（暗灰 / 亮灰）
	userBubbleFg      color.Color = lipgloss.Color("255") // 用户消息文本
	assistantDotColor color.Color = lipgloss.Color("252") // 助手回复圆点 ●
	toolDotColor      color.Color = lipgloss.Color("173") // 工具调用圆点 ●
	toolRailColor     color.Color = lipgloss.Color("240") // 工具子块树线 │ / └
	thinkingColor     color.Color = lipgloss.Color("242") // 思考过程暗灰斜体
	systemColor       color.Color = lipgloss.Color("244") // 系统提示次级灰

	// Diff 染色
	diffAddColor color.Color = lipgloss.Color("114") // 柔和新增绿
	diffDelColor color.Color = lipgloss.Color("210") // 柔和删除红

	// 交互表面（palette / modal 选中行、滚动条、提示条）
	selBgColor       color.Color = lipgloss.Color("237")
	selFgColor       color.Color = lipgloss.Color("255")
	scrollTrackColor color.Color = lipgloss.Color("238")
	scrollThumbColor color.Color = lipgloss.Color("245")
	copyBadgeBg      color.Color = lipgloss.Color("108")
	copyBadgeFg      color.Color = lipgloss.Color("234")

	// 动态控件色（spinner / 真实终端光标）
	spinnerColor color.Color = lipgloss.Color("173")
	cursorColor  color.Color = lipgloss.Color("173")

	// 顶部欢迎横幅色板（像素风 Axon 徽标 + AXON ASCII 艺术字 + 圆角外框，暗/亮双档自适应）
	bannerBorderColor color.Color = lipgloss.Color("173") // 暖陶土外框
	bannerSpriteSpark color.Color = lipgloss.Color("159") // 冰青高光（突触触角尖端 / 眼睛上沿）
	bannerSpriteCyan  color.Color = lipgloss.Color("110") // 石板青（突触天线 / 眼睛下沿 / 胸口核心）
	bannerSpriteLight color.Color = lipgloss.Color("216") // 蜜桃珊瑚高光（像素顶面 / 手臂受光）
	bannerSpriteBody  color.Color = lipgloss.Color("173") // 品牌陶土主体
	bannerSpriteDark  color.Color = lipgloss.Color("131") // 深赭石阴影（下身与双足）
	bannerSpriteVisor color.Color = lipgloss.Color("234") // 深曜石面罩底色
	bannerArtShadow   color.Color = lipgloss.Color("240") // ASCII 艺术字立体描边阴影
	bannerArtGradient             = [6]color.Color{
		lipgloss.Color("216"),
		lipgloss.Color("209"),
		lipgloss.Color("173"),
		lipgloss.Color("173"),
		lipgloss.Color("167"),
		lipgloss.Color("131"),
	}

	// 预构造复用的基础样式（由 rebuildStyles 随主题刷新）
	dividerStyle           = lipgloss.NewStyle().Foreground(borderColor)
	inputPromptStyle       = lipgloss.NewStyle().Foreground(highlightColor).Bold(true)
	scrollTrackStyle       = lipgloss.NewStyle().Background(scrollTrackColor)
	scrollThumbStyle       = scrollTrackStyle.Foreground(scrollThumbColor)
	scrollThumbBottomStyle = lipgloss.NewStyle().Foreground(scrollTrackColor).Background(scrollThumbColor)
)

const (
	// 聊天区正文缩进列宽（一级标记 "● " / "❯ " / "◌ " / "· " 统一占 2 列）。
	chatMarkerWidth = 2
	// 工具子块树线缩进宽（"  │ " 占 4 列）。
	chatSubIndentWidth = 4
)

// darkBackground 记录当前终端是否暗色背景（由 tea.BackgroundColorMsg 探测）。默认 true。
var darkBackground = true

// themeApplied 记录 applyTheme 是否已跑过至少一次（首次即使 dark==默认也要落地 rebuildStyles）。
var themeApplied = false

// applyTheme 按背景明暗把全部语义色切到对应档，并重建依赖它们的 style 变量。
// 背景探测后在 Update 里调用一次；bubbletea 单 goroutine 内重赋包级变量安全。
// 返回是否发生了切换（用于决定要不要清 markdown renderer 缓存 + 重绘）。
func applyTheme(dark bool) bool {
	if dark == darkBackground && themeApplied {
		return false
	}
	darkBackground = dark
	themeApplied = true
	if dark {
		strongFgColor = lipgloss.Color("255")
		softFgColor = lipgloss.Color("250")
		dimColor = lipgloss.Color("244")
		subtleColor = lipgloss.Color("240")
		borderColor = lipgloss.Color("239")

		highlightColor = lipgloss.Color("173")
		accentColor = lipgloss.Color("110")
		okColor = lipgloss.Color("108")
		warnColor = lipgloss.Color("179")
		errColor = lipgloss.Color("167")
		infoColor = lipgloss.Color("110")

		userBubbleBg = lipgloss.Color("236")
		userBubbleFg = lipgloss.Color("255")
		assistantDotColor = lipgloss.Color("252")
		toolDotColor = lipgloss.Color("173")
		toolRailColor = lipgloss.Color("240")
		thinkingColor = lipgloss.Color("242")
		systemColor = lipgloss.Color("244")

		diffAddColor = lipgloss.Color("114")
		diffDelColor = lipgloss.Color("210")

		selBgColor = lipgloss.Color("237")
		selFgColor = lipgloss.Color("255")
		scrollTrackColor = lipgloss.Color("238")
		scrollThumbColor = lipgloss.Color("245")
		copyBadgeBg = lipgloss.Color("108")
		copyBadgeFg = lipgloss.Color("234")

		spinnerColor = lipgloss.Color("173")
		cursorColor = lipgloss.Color("173")

		bannerBorderColor = lipgloss.Color("173")
		bannerSpriteSpark = lipgloss.Color("159")
		bannerSpriteCyan = lipgloss.Color("110")
		bannerSpriteLight = lipgloss.Color("216")
		bannerSpriteBody = lipgloss.Color("173")
		bannerSpriteDark = lipgloss.Color("131")
		bannerSpriteVisor = lipgloss.Color("234")
		bannerArtShadow = lipgloss.Color("240")
		bannerArtGradient = [6]color.Color{
			lipgloss.Color("216"),
			lipgloss.Color("209"),
			lipgloss.Color("173"),
			lipgloss.Color("173"),
			lipgloss.Color("167"),
			lipgloss.Color("131"),
		}
	} else {
		// 亮色档：整体前景压深、表面用浅灰、语义色切换高对比深调，确保白底清晰舒适。
		strongFgColor = lipgloss.Color("234")
		softFgColor = lipgloss.Color("238")
		dimColor = lipgloss.Color("244")
		subtleColor = lipgloss.Color("247")
		borderColor = lipgloss.Color("250")

		highlightColor = lipgloss.Color("166")
		accentColor = lipgloss.Color("25")
		okColor = lipgloss.Color("29")
		warnColor = lipgloss.Color("136")
		errColor = lipgloss.Color("160")
		infoColor = lipgloss.Color("25")

		userBubbleBg = lipgloss.Color("254")
		userBubbleFg = lipgloss.Color("235")
		assistantDotColor = lipgloss.Color("236")
		toolDotColor = lipgloss.Color("166")
		toolRailColor = lipgloss.Color("248")
		thinkingColor = lipgloss.Color("244")
		systemColor = lipgloss.Color("243")

		diffAddColor = lipgloss.Color("28")
		diffDelColor = lipgloss.Color("160")

		selBgColor = lipgloss.Color("253")
		selFgColor = lipgloss.Color("234")
		scrollTrackColor = lipgloss.Color("252")
		scrollThumbColor = lipgloss.Color("244")
		copyBadgeBg = lipgloss.Color("29")
		copyBadgeFg = lipgloss.Color("255")

		spinnerColor = lipgloss.Color("166")
		cursorColor = lipgloss.Color("166")

		bannerBorderColor = lipgloss.Color("166")
		bannerSpriteSpark = lipgloss.Color("39")
		bannerSpriteCyan = lipgloss.Color("25")
		bannerSpriteLight = lipgloss.Color("208")
		bannerSpriteBody = lipgloss.Color("166")
		bannerSpriteDark = lipgloss.Color("130")
		bannerSpriteVisor = lipgloss.Color("236")
		bannerArtShadow = lipgloss.Color("249")
		bannerArtGradient = [6]color.Color{
			lipgloss.Color("208"),
			lipgloss.Color("172"),
			lipgloss.Color("166"),
			lipgloss.Color("166"),
			lipgloss.Color("130"),
			lipgloss.Color("130"),
		}
	}
	rebuildStyles()
	return true
}

// rebuildStyles 重建那些在包级 var 里 bake 了颜色的 style，使其跟上当前主题色。
func rebuildStyles() {
	dividerStyle = lipgloss.NewStyle().Foreground(borderColor)
	inputPromptStyle = lipgloss.NewStyle().Foreground(highlightColor).Bold(true)
	scrollTrackStyle = lipgloss.NewStyle().Background(scrollTrackColor)
	scrollThumbStyle = scrollTrackStyle.Foreground(scrollThumbColor)
	scrollThumbBottomStyle = lipgloss.NewStyle().Foreground(scrollTrackColor).Background(scrollThumbColor)
	paletteSelStyle = lipgloss.NewStyle().Foreground(selFgColor).Background(selBgColor).Bold(true)
	paletteNameStyle = lipgloss.NewStyle().Foreground(strongFgColor).Bold(true)
	paletteDescStyle = lipgloss.NewStyle().Foreground(dimColor)
}

// barInnerWidth 计算聊天正文区可用宽度（扣掉左侧标记占用的列）。
func barInnerWidth(viewportW int, kind string) int {
	indent := chatMarkerWidth
	if kind == kindTools {
		indent = chatMarkerWidth
	}
	w := viewportW - indent
	if w < 1 {
		w = 1
	}
	return w
}

// dimThinking 把思考内容渲染成次级暗显（暗灰 + 斜体），并按 width 软换行。
func dimThinking(s string, width int) string {
	if s == "" {
		return ""
	}
	st := lipgloss.NewStyle().Foreground(thinkingColor).Italic(true)
	if width > 0 {
		st = st.Width(width)
	}
	return st.Render(s)
}

// indentBlock 给多行内容的每一行前面加 prefix（典型用法：缩进 2 个空格）。
func indentBlock(content, prefix string) string {
	if content == "" {
		return content
	}
	lines := strings.Split(content, "\n")
	for i, ln := range lines {
		lines[i] = prefix + ln
	}
	return strings.Join(lines, "\n")
}

// modalOptionStyle 返回弹窗选项行的主题自适应样式。
func modalOptionStyle(selected, danger bool) lipgloss.Style {
	if !selected {
		return lipgloss.NewStyle().Foreground(softFgColor)
	}
	fg := highlightColor
	if danger {
		fg = errColor
	}
	return lipgloss.NewStyle().Bold(true).Foreground(fg).Background(selBgColor)
}

// modalBoxStyle 返回风格统一的弹窗圆角边框样式（克制的中性/主强调边，不刺眼）。
func modalBoxStyle(width int, borderCol color.Color) lipgloss.Style {
	if borderCol == nil {
		borderCol = borderColor
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderCol).
		Padding(1, 2).
		Width(width)
}
