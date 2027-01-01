package tui

import (
	"image/color"
	"strings"

	"axoncode/tools"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	// bannerMaxWidth 限制超宽终端下卡片最大列宽，保持视觉重心紧凑（对标 Claude Code / Kimi Code）。
	bannerMaxWidth = 104
	// bannerWideMinWidth 双栏旗舰布局（左像素+ASCII艺术字 / 右快速开始+当前会话）的最小可用视口宽度。
	bannerWideMinWidth = 95
	// bannerMediumMinWidth 单栏居中完整布局（像素 logo + AXON ASCII 艺术字同排）的最小可用视口宽度。
	bannerMediumMinWidth = 61
	// bannerNarrowMinWidth 窄屏 ASCII 艺术字卡片的最小可用视口宽度。
	bannerNarrowMinWidth = 45
)

// axonPixelSprite 定义 14×12 像素风 Axon 神经伴侣徽标（经半块字符 ▀/▄/█ 压成 6 终端行 × 14 列，
// 每个终端格上下两半构成严格 1:1 方形像素，透明格不设背景色，暗/亮终端自动融合）。
//
// 像素色键：
//
//	. 透明（透出终端底色）
//	S 冰青高光（突触触角尖端 / 眼睛上半）
//	C 石板青（突触天线 / 眼睛下半 / 胸口核心）
//	H 蜜桃珊瑚高光（顶冠受光 / 手臂上沿）
//	B 品牌陶土主体
//	D 深赭石阴影（下身与双足）
//	V 深曜石面罩底色
var axonPixelSprite = []string{
	"...S......S...",
	"....C....C....",
	"...HHHHHHHH...",
	"..HBBBBBBBBH..",
	"..BBVVVVVVBB..",
	"HBBVSSVVSSVBBH",
	"BBBVCCVVCCVBBB",
	"..BBVVVVVVBB..",
	"..BDDDCCDDDB..",
	"...DDDDDDDD...",
	"....BB..BB....",
	"...DDD..DDD...",
}

// axonWordmarkLines 是 6 行 × 38 列 ANSI Shadow 风格 "AXON" ASCII 艺术字。
// 渲染时方块本体（█）走 6 阶品牌纵向渐变，立体投影线条（╔╗╚╝═║）走低对比阴影色，呈现立体霓虹质感。
var axonWordmarkLines = [6]string{
	" █████╗  ██╗  ██╗  ██████╗  ███╗   ██╗",
	"██╔══██╗ ╚██╗██╔╝ ██╔═══██╗ ████╗  ██║",
	"███████║  ╚███╔╝  ██║   ██║ ██╔██╗ ██║",
	"██╔══██║  ██╔██╗  ██║   ██║ ██║╚██╗██║",
	"██║  ██║ ██╔╝ ██╗ ╚██████╔╝ ██║ ╚████║",
	"╚═╝  ╚═╝ ╚═╝  ╚═╝  ╚═════╝  ╚═╝  ╚═══╝",
}

// bannerSpritePalette 返回当前主题（暗/亮）下的像素精灵色表。
func bannerSpritePalette() map[byte]color.Color {
	return map[byte]color.Color{
		'S': bannerSpriteSpark,
		'C': bannerSpriteCyan,
		'H': bannerSpriteLight,
		'B': bannerSpriteBody,
		'D': bannerSpriteDark,
		'V': bannerSpriteVisor,
	}
}

// renderPixelSprite 用 Unicode 半块字符（▀ / ▄ / █ / 空格）将偶数行像素矩阵渲染成终端行。
// 连续同色单元合并渲染以减少 ANSI 转义序列体积。
func renderPixelSprite(grid []string, palette map[byte]color.Color) []string {
	if len(grid) == 0 {
		return nil
	}
	rows := (len(grid) + 1) / 2
	out := make([]string, 0, rows)
	for r := 0; r < len(grid); r += 2 {
		top := grid[r]
		bot := ""
		if r+1 < len(grid) {
			bot = grid[r+1]
		}
		w := len(top)
		if len(bot) > w {
			w = len(bot)
		}

		type cellStyle struct {
			hasFG bool
			fgKey byte
			hasBG bool
			bgKey byte
		}
		var sb strings.Builder
		var run strings.Builder
		var cur cellStyle
		hasCur := false

		flush := func() {
			if run.Len() == 0 {
				return
			}
			if !cur.hasFG && !cur.hasBG {
				sb.WriteString(run.String())
			} else {
				st := lipgloss.NewStyle()
				if cur.hasFG {
					st = st.Foreground(palette[cur.fgKey])
				}
				if cur.hasBG {
					st = st.Background(palette[cur.bgKey])
				}
				sb.WriteString(st.Render(run.String()))
			}
			run.Reset()
		}

		for x := 0; x < w; x++ {
			var tk, bk byte = '.', '.'
			if x < len(top) {
				tk = top[x]
			}
			if x < len(bot) {
				bk = bot[x]
			}
			_, hasTop := palette[tk]
			_, hasBot := palette[bk]

			var ch rune
			var cs cellStyle
			switch {
			case !hasTop && !hasBot:
				ch = ' '
			case hasTop && !hasBot:
				ch = '▀'
				cs = cellStyle{hasFG: true, fgKey: tk}
			case !hasTop && hasBot:
				ch = '▄'
				cs = cellStyle{hasFG: true, fgKey: bk}
			case tk == bk:
				ch = '█'
				cs = cellStyle{hasFG: true, fgKey: tk}
			default:
				ch = '▀'
				cs = cellStyle{hasFG: true, fgKey: tk, hasBG: true, bgKey: bk}
			}

			if hasCur && cs != cur {
				flush()
			}
			cur = cs
			hasCur = true
			run.WriteRune(ch)
		}
		flush()
		out = append(out, sb.String())
	}
	return out
}

// renderAxonWordmark 渲染 6 行双色渐变 + 立体描边阴影的 "AXON" ASCII 艺术字。
func renderAxonWordmark() []string {
	shadowSt := lipgloss.NewStyle().Foreground(bannerArtShadow)
	out := make([]string, len(axonWordmarkLines))
	for i, line := range axonWordmarkLines {
		faceSt := lipgloss.NewStyle().Foreground(bannerArtGradient[i])
		var sb strings.Builder
		var run strings.Builder
		// mode: 0=space, 1=face(█), 2=shadow(╔╗╚╝═║)
		curMode := -1
		flush := func() {
			if run.Len() == 0 {
				return
			}
			switch curMode {
			case 1:
				sb.WriteString(faceSt.Render(run.String()))
			case 2:
				sb.WriteString(shadowSt.Render(run.String()))
			default:
				sb.WriteString(run.String())
			}
			run.Reset()
		}
		for _, r := range line {
			mode := 2
			switch r {
			case ' ':
				mode = 0
			case '█':
				mode = 1
			}
			if curMode != -1 && mode != curMode {
				flush()
			}
			curMode = mode
			run.WriteRune(r)
		}
		flush()
		out[i] = sb.String()
	}
	return out
}

// bannerVersionLabel 归一化顶部横幅显示的版本号（"0.4.2" -> "v0.4.2"，"dev"/空 -> "dev"）。
func (m model) bannerVersionLabel() string {
	v := strings.TrimSpace(m.version)
	if v == "" || v == "dev" {
		return "dev"
	}
	if strings.HasPrefix(v, "v") || strings.HasPrefix(v, "V") {
		return v
	}
	return "v" + v
}

// bannerShortModel 返回适合横幅展示的精简模型名与模型槽位标签。
func (m model) bannerShortModel() (name, pin string, pinCol color.Color) {
	name = m.activeModelID
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		name = "—"
	}
	pin = m.modelPin
	if pin == "" {
		pin = "flash"
	}
	pinCol = dimColor
	switch pin {
	case "pro":
		pinCol = accentColor
	case "flash":
		pinCol = okColor
	}
	return name, pin, pinCol
}

// bannerSandboxText 返回横幅用的精简沙箱标签及语义色。
func bannerSandboxText() (string, color.Color) {
	switch tools.CurrentSandboxMode() {
	case tools.SandboxOff:
		return "sandbox:off", warnColor
	case tools.SandboxDocker:
		return "sandbox:docker", infoColor
	default:
		if tools.NativeIsolationActive() {
			return "sandbox:native(OS)", dimColor
		}
		if tools.NativeIsolationError() != nil {
			return "sandbox:native(unavailable)", warnColor
		}
		return "sandbox:native", dimColor
	}
}

// bannerCardWidth 计算当前视口宽度下卡片实际绘制列宽：
// 非极窄终端右侧预留 1 列呼吸缝（避免滚动条出现时紧贴成 ││），超宽终端限制到 bannerMaxWidth。
func bannerCardWidth(width int) int {
	if width < bannerNarrowMinWidth {
		return width
	}
	cardW := width - 1
	if cardW > bannerMaxWidth {
		cardW = bannerMaxWidth
	}
	return cardW
}

// renderWelcomeBanner 根据当前聊天视口宽度自适应渲染 4 档顶部欢迎卡片：
//   - width >= 95 : 双栏旗舰卡片（左：像素风 Axon 徽标 + AXON ASCII 艺术字 + 副标题；右：快速开始 + 当前会话）
//   - width >= 61 : 单栏居中英雄卡片（像素徽标 + AXON ASCII 艺术字 + 会话与提示条）
//   - width >= 45 : 窄屏卡片（居中 AXON ASCII 艺术字 + 精简状态提示）
//   - width <  45 : 极窄终端紧凑 3 行边框卡片
func (m model) renderWelcomeBanner(width int) string {
	if width <= 0 {
		return ""
	}
	if width < 16 {
		return lipgloss.NewStyle().Foreground(highlightColor).Bold(true).Render(ansi.Truncate("AxonCode", width, "…"))
	}

	cardW := bannerCardWidth(width)
	switch {
	case width >= bannerWideMinWidth:
		return m.renderWideBanner(cardW)
	case width >= bannerMediumMinWidth:
		return m.renderMediumBanner(cardW)
	case width >= bannerNarrowMinWidth:
		return m.renderNarrowBanner(cardW)
	default:
		return m.renderUltraCompactBanner(cardW)
	}
}

// renderWideBanner 渲染宽屏双栏卡片（总高 11 行：上框 + 9 内容行 + 下框）。
func (m model) renderWideBanner(cardW int) string {
	const leftW = 58 // 2 pad + 14 sprite + 2 gap + 38 AXON + 2 pad
	innerW := cardW - 2
	rightW := innerW - leftW - 1 // -1 给中缝竖线 │

	borderSt := lipgloss.NewStyle().Foreground(bannerBorderColor)
	midRail := lipgloss.NewStyle().Foreground(borderColor).Render("│")
	vBar := borderSt.Render("│")

	sprite := renderPixelSprite(axonPixelSprite, bannerSpritePalette())
	wordmark := renderAxonWordmark()

	// === 左栏 9 行：留白 + 6 行像素徽标/AXON 艺术字 + 留白 + 副标题 ===
	leftRows := make([]string, 9)
	leftRows[0] = strings.Repeat(" ", leftW)
	for i := 0; i < 6; i++ {
		hero := "  " + sprite[i] + "  " + wordmark[i] + "  "
		leftRows[1+i] = fitBoxCell(hero, leftW)
	}
	leftRows[7] = strings.Repeat(" ", leftW)
	sub := renderBannerSubtitle()
	leftRows[8] = centerBoxCell(sub, leftW)

	// === 右栏 9 行：快速开始(4) + 分割线(1) + 当前会话(4) ===
	rightRows := m.renderBannerRightPanel(rightW)

	lines := make([]string, 0, 11)
	lines = append(lines, m.renderBannerTopBorder(cardW, true))
	for i := 0; i < 9; i++ {
		lines = append(lines, vBar+leftRows[i]+midRail+rightRows[i]+vBar)
	}
	lines = append(lines, borderSt.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	return strings.Join(lines, "\n")
}

// renderBannerRightPanel 渲染宽屏双栏右侧的「快速开始」与「当前会话」共 9 行。
func (m model) renderBannerRightPanel(w int) []string {
	const padL = "  "
	const padR = "  "
	contentW := w - len(padL) - len(padR)
	if contentW < 8 {
		contentW = 8
	}

	secSt := lipgloss.NewStyle().Foreground(strongFgColor).Bold(true)
	cmdSt := lipgloss.NewStyle().Foreground(accentColor).Bold(true)
	dimSt := lipgloss.NewStyle().Foreground(dimColor)
	softSt := lipgloss.NewStyle().Foreground(softFgColor)
	subtleSt := lipgloss.NewStyle().Foreground(subtleColor)

	tipRow := func(cmd, desc string) string {
		const cmdCol = 8
		c := cmdSt.Render(cmd)
		gap := cmdCol - ansi.StringWidth(cmd)
		if gap < 1 {
			gap = 1
		}
		descBudget := contentW - ansi.StringWidth(cmd) - gap
		if descBudget < 0 {
			descBudget = 0
		}
		d := dimSt.Render(ansi.Truncate(desc, descBudget, "…"))
		return fitBoxCell(padL+c+strings.Repeat(" ", gap)+d, w)
	}

	kvRow := func(label, styledVal string) string {
		const lblCol = 7
		l := dimSt.Render(label)
		gap := lblCol - ansi.StringWidth(label)
		if gap < 1 {
			gap = 1
		}
		return fitBoxCell(padL+l+strings.Repeat(" ", gap)+styledVal, w)
	}

	// 模型值
	const lblCol = 7
	valBudget := contentW - lblCol
	if valBudget < 6 {
		valBudget = 6
	}
	modName, pin, pinCol := m.bannerShortModel()
	pinTag := " [" + pin + "]"
	modBudget := valBudget - ansi.StringWidth(pinTag)
	var modelVal string
	if modBudget >= 6 {
		modelVal = softSt.Render(ansi.Truncate(modName, modBudget, "…")) +
			lipgloss.NewStyle().Foreground(pinCol).Render(pinTag)
	} else {
		modelVal = softSt.Render(ansi.Truncate(modName, valBudget, "…"))
	}

	// 目录值
	dir := "—"
	if m.workspace != "" {
		dir = abbreviatePath(m.workspace, valBudget)
	}
	dirVal := softSt.Render(dir)

	// 模式 + 沙箱值
	modeText := "▸ " + string(m.mode)
	modeSeg := lipgloss.NewStyle().Foreground(modeBadgeColor(m.mode)).Bold(true).Render(modeText)
	sbText, sbCol := bannerSandboxText()
	modeVal := modeSeg
	if ansi.StringWidth(modeText)+3+ansi.StringWidth(sbText) <= valBudget {
		modeVal = modeSeg + subtleSt.Render(" · ") + lipgloss.NewStyle().Foreground(sbCol).Render(sbText)
	}

	rule := padL + lipgloss.NewStyle().Foreground(borderColor).Render(strings.Repeat("─", contentW))

	return []string{
		fitBoxCell(padL+secSt.Render(T("banner.section.tips")), w),
		tipRow("/help", T("banner.tip.help")),
		tipRow("/model", T("banner.tip.model")),
		tipRow("@file", T("banner.tip.mention")),
		fitBoxCell(rule, w),
		fitBoxCell(padL+secSt.Render(T("banner.section.session")), w),
		kvRow(T("banner.label.model"), modelVal),
		kvRow(T("banner.label.dir"), dirVal),
		kvRow(T("banner.label.mode"), modeVal),
	}
}

// renderMediumBanner 渲染中屏（60..93 列）单栏居中卡片：像素徽标 + AXON 艺术字 + 摘要与快捷提示。
func (m model) renderMediumBanner(cardW int) string {
	innerW := cardW - 2
	borderSt := lipgloss.NewStyle().Foreground(bannerBorderColor)
	vBar := borderSt.Render("│")

	sprite := renderPixelSprite(axonPixelSprite, bannerSpritePalette())
	wordmark := renderAxonWordmark()

	lines := make([]string, 0, 12)
	lines = append(lines, m.renderBannerTopBorder(cardW, true))
	lines = append(lines, vBar+strings.Repeat(" ", innerW)+vBar)
	for i := 0; i < 6; i++ {
		hero := sprite[i] + "  " + wordmark[i]
		lines = append(lines, vBar+centerBoxCell(hero, innerW)+vBar)
	}
	ruleW := innerW - 4
	if ruleW < 4 {
		ruleW = innerW
	}
	rule := "  " + lipgloss.NewStyle().Foreground(borderColor).Render(strings.Repeat("─", ruleW))
	lines = append(lines, vBar+fitBoxCell(rule, innerW)+vBar)
	lines = append(lines, vBar+fitBoxCell("  "+m.renderCompactSessionLine(innerW-4), innerW)+vBar)
	hint := lipgloss.NewStyle().Foreground(dimColor).Render(ansi.Truncate(T("banner.hint.compact"), innerW-4, "…"))
	lines = append(lines, vBar+fitBoxCell("  "+hint, innerW)+vBar)
	lines = append(lines, borderSt.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	return strings.Join(lines, "\n")
}

// renderNarrowBanner 渲染窄屏（45..60 列）卡片：居中 AXON ASCII 艺术字 + 细分割线 + 单行状态提示。
func (m model) renderNarrowBanner(cardW int) string {
	innerW := cardW - 2
	borderSt := lipgloss.NewStyle().Foreground(bannerBorderColor)
	vBar := borderSt.Render("│")
	wordmark := renderAxonWordmark()

	lines := make([]string, 0, 10)
	lines = append(lines, m.renderBannerTopBorder(cardW, true))
	for i := 0; i < 6; i++ {
		lines = append(lines, vBar+centerBoxCell(wordmark[i], innerW)+vBar)
	}
	ruleW := innerW - 4
	if ruleW < 4 {
		ruleW = innerW
	}
	rule := "  " + lipgloss.NewStyle().Foreground(borderColor).Render(strings.Repeat("─", ruleW))
	lines = append(lines, vBar+fitBoxCell(rule, innerW)+vBar)
	lines = append(lines, vBar+fitBoxCell("  "+m.renderCompactSessionLine(innerW-4), innerW)+vBar)
	lines = append(lines, borderSt.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	return strings.Join(lines, "\n")
}

// renderUltraCompactBanner 渲染极窄终端（<44 列）3 行精致卡片，保证不溢出不断行。
func (m model) renderUltraCompactBanner(cardW int) string {
	innerW := cardW - 2
	borderSt := lipgloss.NewStyle().Foreground(bannerBorderColor)
	vBar := borderSt.Render("│")

	spark := lipgloss.NewStyle().Foreground(bannerSpriteSpark).Bold(true).Render("◆")
	brand := lipgloss.NewStyle().Foreground(highlightColor).Bold(true).Render(" AXON")
	modName, _, _ := m.bannerShortModel()
	meta := lipgloss.NewStyle().Foreground(dimColor).Render(" · " + modName + " · /help")
	body := " " + spark + brand + meta

	return strings.Join([]string{
		m.renderBannerTopBorder(cardW, false),
		vBar + fitBoxCell(body, innerW) + vBar,
		borderSt.Render("╰" + strings.Repeat("─", innerW) + "╯"),
	}, "\n")
}

// renderBannerTopBorder 渲染带嵌入标题的圆角顶边框：`╭─── AxonCode v0.4.2 ───...───╮`。
func (m model) renderBannerTopBorder(cardW int, wideLead bool) string {
	borderSt := lipgloss.NewStyle().Foreground(bannerBorderColor)
	lead := "───"
	if !wideLead {
		lead = "─"
	}
	ver := m.bannerVersionLabel()
	titlePlain := " AxonCode " + ver + " "
	titleStyled := " " +
		lipgloss.NewStyle().Foreground(strongFgColor).Bold(true).Render("AxonCode") +
		" " +
		lipgloss.NewStyle().Foreground(dimColor).Render(ver) +
		" "

	// 两侧 ╭ / ╮ 各占 1 列
	innerW := cardW - 2
	leadW := ansi.StringWidth(lead)
	titleW := ansi.StringWidth(titlePlain)
	if leadW+titleW+1 > innerW {
		// 极窄终端只放 " AxonCode " 或纯横线
		shortPlain := " AxonCode "
		shortW := ansi.StringWidth(shortPlain)
		if leadW+shortW+1 <= innerW {
			titleStyled = " " + lipgloss.NewStyle().Foreground(strongFgColor).Bold(true).Render("AxonCode") + " "
			titleW = shortW
		} else {
			return borderSt.Render("╭" + strings.Repeat("─", innerW) + "╮")
		}
	}
	trailCount := innerW - leadW - titleW
	if trailCount < 0 {
		trailCount = 0
	}
	return borderSt.Render("╭"+lead) + titleStyled + borderSt.Render(strings.Repeat("─", trailCount)+"╮")
}

// renderBannerSubtitle 渲染左栏底部带柔和分隔点的副标题。
func renderBannerSubtitle() string {
	parts := strings.Split(T("banner.subtitle"), " · ")
	textSt := lipgloss.NewStyle().Foreground(dimColor)
	dotSt := lipgloss.NewStyle().Foreground(highlightColor)
	if len(parts) <= 1 {
		return textSt.Render(T("banner.subtitle"))
	}
	styled := make([]string, len(parts))
	for i, p := range parts {
		styled[i] = textSt.Render(p)
	}
	return strings.Join(styled, dotSt.Render(" · "))
}

// renderCompactSessionLine 渲染中/窄屏单行会话摘要（模式 · 模型[模型槽位] · 路径或 /help）。
func (m model) renderCompactSessionLine(budget int) string {
	if budget <= 0 {
		return ""
	}
	sep := lipgloss.NewStyle().Foreground(subtleColor).Render(" · ")
	modeText := "▸ " + string(m.mode)
	modeSeg := lipgloss.NewStyle().Foreground(modeBadgeColor(m.mode)).Bold(true).Render(modeText)

	modName, pin, pinCol := m.bannerShortModel()
	modSeg := lipgloss.NewStyle().Foreground(softFgColor).Render(modName) +
		lipgloss.NewStyle().Foreground(pinCol).Render(" ["+pin+"]")

	line := modeSeg + sep + modSeg
	used := lineDisplayWidth(line)
	if m.workspace != "" && used+3+10 <= budget {
		dir := abbreviatePath(m.workspace, budget-used-3)
		line += sep + lipgloss.NewStyle().Foreground(dimColor).Render(dir)
	} else if used+3+5 <= budget {
		line += sep + lipgloss.NewStyle().Foreground(dimColor).Render("/help")
	}
	if lineDisplayWidth(line) > budget {
		return ansi.Truncate(line, budget, "…")
	}
	return line
}

// fitBoxCell 把单元格字符串精确锁定为 width 列：过宽安全截断，过窄右侧补空格。
func fitBoxCell(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := lineDisplayWidth(s)
	if w > width {
		s = ansi.Truncate(s, width, "…")
		w = lineDisplayWidth(s)
	}
	if w < width {
		s += strings.Repeat(" ", width-w)
	}
	return s
}

// centerBoxCell 将内容在精确 width 列内水平居中，超宽回落 fitBoxCell 截断。
func centerBoxCell(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := lineDisplayWidth(s)
	if w >= width {
		return fitBoxCell(s, width)
	}
	leftPad := (width - w) / 2
	rightPad := width - w - leftPad
	return strings.Repeat(" ", leftPad) + s + strings.Repeat(" ", rightPad)
}
