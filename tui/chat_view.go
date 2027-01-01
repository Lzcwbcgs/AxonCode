package tui

import (
	"math"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// renderChatSegment 按 Claude Code 风格渲染单段聊天记录：
//   - user:      轻度底色抬升条 + 陶土橙 ❯ 提示符 + 清晰正文
//   - assistant: 首行圆点 ● + 后续行 2 列悬挂缩进，去掉满屏左侧竖条
//   - tools:     ● ToolName(arg) 紧凑工具列表，Update diff / 失败输出用 │ / └ 树线挂接
//   - thinking:  首行空心圆 ◌ + 暗灰斜体思考内容
//   - system:    首行弱化点 · + 次级系统提示
func renderChatSegment(raw, kind string, width int, renderMD func(string, int) string) string {
	if width <= 0 || raw == "" {
		return ""
	}
	// 全角标点折半必须在一切折行/渲染之前（见 asciiparens.go）。
	raw = foldFullwidthPunct(raw)

	switch kind {
	case kindUser:
		cleaned := stripVS16(stripEmojiZWJ(strings.TrimRight(ensureEmojiSpacing(raw), "\n")))
		return renderUserBubble(cleaned, width)

	case kindTools:
		cleaned := stripVS16(stripEmojiZWJ(strings.TrimRight(ensureEmojiSpacing(raw), "\n")))
		return renderToolsSegment(cleaned, width)

	case kindThinking:
		inner := dimThinking(ensureEmojiSpacing(raw), barInnerWidth(width, kind))
		inner = stripVS16(stripEmojiZWJ(strings.TrimRight(inner, "\n")))
		return applySegmentMarker(inner, kindThinking)

	case kindSystem:
		inner := ensureEmojiSpacingANSI(renderMD(ensureEmojiSpacing(raw), barInnerWidth(width, kind)))
		inner = stripVS16(stripEmojiZWJ(strings.TrimRight(inner, "\n")))
		return applySegmentMarker(inner, kindSystem)

	default:
		inner := ensureEmojiSpacingANSI(renderMD(ensureEmojiSpacing(raw), barInnerWidth(width, kind)))
		inner = stripVS16(stripEmojiZWJ(strings.TrimRight(inner, "\n")))
		return applySegmentMarker(inner, kindAssistant)
	}
}

// renderUserBubble 把用户消息渲染成 Claude Code 风格的轻度底色条：
// 首行前缀 "❯ "（陶土橙加粗），续行 "  " 对齐，铺满 viewportW 列。
// 不走 glamour，保持路径/代码片段原样；由 lipgloss Width 一次性硬折行 + 补白，杜绝二次折行。
func renderUserBubble(text string, viewportW int) string {
	if viewportW <= 0 || text == "" {
		return text
	}
	if viewportW <= chatMarkerWidth {
		return lipgloss.NewStyle().
			Background(userBubbleBg).
			Foreground(userBubbleFg).
			Width(viewportW).
			Render(text)
	}
	boxW := viewportW - chatMarkerWidth
	rightPad := 1
	if boxW < 4 {
		rightPad = 0
	}
	box := lipgloss.NewStyle().
		Background(userBubbleBg).
		Foreground(userBubbleFg).
		Width(boxW).
		Padding(0, rightPad, 0, 0)

	firstPrefix := lipgloss.NewStyle().
		Background(userBubbleBg).
		Foreground(highlightColor).
		Bold(true).
		Render("❯ ")
	contPrefix := lipgloss.NewStyle().
		Background(userBubbleBg).
		Render("  ")

	lines := strings.Split(box.Render(text), "\n")
	for i, ln := range lines {
		if i == 0 {
			lines[i] = firstPrefix + ln
		} else {
			lines[i] = contPrefix + ln
		}
	}
	return strings.Join(lines, "\n")
}

// applySegmentMarker 给非用户消息加 Claude Code 风格的悬挂缩进标记：
// 首行显示 1 列符号 + 1 空格，其余所有行仅缩进 2 空格，彻底消除满屏竖线噪音。
func applySegmentMarker(content, kind string) string {
	if content == "" {
		return ""
	}
	var lead string
	switch kind {
	case kindThinking:
		lead = lipgloss.NewStyle().Foreground(thinkingColor).Render("◌ ")
	case kindSystem:
		lead = lipgloss.NewStyle().Foreground(systemColor).Render("· ")
	default:
		lead = lipgloss.NewStyle().Foreground(assistantDotColor).Render("● ")
	}
	cont := "  "
	lines := strings.Split(content, "\n")
	for i, ln := range lines {
		if i == 0 {
			lines[i] = lead + ln
		} else {
			lines[i] = cont + ln
		}
	}
	return strings.Join(lines, "\n")
}

// renderToolsSegment 将工具调用段渲染为紧凑树状结构：
//
//	● Read(tui/view.go)
//	● Update(tui/view.go)
//	  │  42 - old line
//	  │  42 + new line
//	  └ ✗ Bash 失败: exit status 1
func renderToolsSegment(raw string, width int) string {
	// 工具输出可能自带跨行颜色。先还原文本再识别工具头、失败标记和 diff，
	// 每一行的样式由下方的 lipgloss 统一添加。
	raw = ansi.Strip(raw)
	if raw == "" {
		return ""
	}
	dot := lipgloss.NewStyle().Foreground(toolDotColor).Render("● ")
	nameSt := lipgloss.NewStyle().Foreground(strongFgColor).Bold(true)
	parenSt := lipgloss.NewStyle().Foreground(dimColor)
	argSt := lipgloss.NewStyle().Foreground(softFgColor)
	rail := "  " + lipgloss.NewStyle().Foreground(toolRailColor).Render("│ ")
	leaf := "  " + lipgloss.NewStyle().Foreground(toolRailColor).Render("└ ")
	errSt := lipgloss.NewStyle().Foreground(errColor)
	addSt := lipgloss.NewStyle().Foreground(diffAddColor)
	delSt := lipgloss.NewStyle().Foreground(diffDelColor)
	lineNoSt := lipgloss.NewStyle().Foreground(subtleColor)
	hintSt := lipgloss.NewStyle().Foreground(dimColor).Italic(true)

	subW := width - chatSubIndentWidth
	if subW < 8 {
		subW = 8
	}

	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	inDiff := false

	for _, l := range lines {
		trim := strings.TrimSpace(l)
		if strings.HasPrefix(trim, "~~~") || strings.HasPrefix(trim, "```") {
			if inDiff {
				inDiff = false
			} else if strings.Contains(trim, "diff") {
				inDiff = true
			}
			continue
		}

		if inDiff {
			out = append(out, renderToolDiffLine(l, rail, subW, lineNoSt, addSt, delSt, hintSt)...)
			continue
		}

		if trim == "" {
			continue
		}

		// 工具失败行（由 ToolCallResultMsg 写入 "  ✗ Name 失败: ..."）
		if strings.HasPrefix(trim, "✗") {
			wrapped := wrapPlainLine(trim, subW)
			for i, wl := range wrapped {
				if i == 0 {
					out = append(out, leaf+errSt.Render(wl))
				} else {
					out = append(out, "    "+errSt.Render(wl))
				}
			}
			continue
		}

		// 常规工具调用行："Name (arg)" 或 "Name"
		out = append(out, renderToolHeaderLine(trim, width, dot, nameSt, parenSt, argSt)...)
	}
	return strings.Join(out, "\n")
}

// renderToolHeaderLine 渲染单条工具调用头 "● Name(arg)"，超宽时安全折行并悬挂缩进。
func renderToolHeaderLine(line string, width int, dot string, nameSt, parenSt, argSt lipgloss.Style) []string {
	name, arg, hasArg := splitToolCallHeader(line)
	bodyW := width - chatMarkerWidth
	if bodyW < 8 {
		bodyW = 8
	}
	if !hasArg {
		return []string{dot + nameSt.Render(ansi.Truncate(name, bodyW, "…"))}
	}

	// 单行能放得下：● Name(arg)
	plainFull := name + "(" + arg + ")"
	if ansi.StringWidth(plainFull) <= bodyW {
		return []string{dot + nameSt.Render(name) + parenSt.Render("(") + argSt.Render(arg) + parenSt.Render(")")}
	}

	// 超宽：第一行放 Name(arg前段)，后续行 4 列缩进续接
	firstArgBudget := bodyW - ansi.StringWidth(name) - 1 // -1 给 "("
	head := dot + nameSt.Render(name) + parenSt.Render("(")
	if firstArgBudget >= 8 {
		var first string
		first, arg = takePlainLine(arg, firstArgBudget)
		head += argSt.Render(first)
	}
	res := []string{head}
	// 右括号也占一列，末行放不下时换行，不能为它截掉参数。
	wrapped := wrapPlainLine(arg+")", max(8, width-chatSubIndentWidth))
	for i, wl := range wrapped {
		suffix := ""
		if i == len(wrapped)-1 {
			wl = strings.TrimSuffix(wl, ")")
			suffix = parenSt.Render(")")
		}
		res = append(res, "    "+argSt.Render(wl)+suffix)
	}
	return res
}

// splitToolCallHeader 把 "Read (tui/view.go)" 拆成 ("Read", "tui/view.go", true)。
func splitToolCallHeader(line string) (name, arg string, ok bool) {
	idx := strings.Index(line, " (")
	if idx > 0 && strings.HasSuffix(line, ")") {
		return line[:idx], line[idx+2 : len(line)-1], true
	}
	return line, "", false
}

// renderToolDiffLine 渲染 diff 块内的单行，保留右对齐行号（暗显）与 +/- 柔和着色，超宽时折行。
func renderToolDiffLine(line, rail string, maxW int, lineNoSt, addSt, delSt, hintSt lipgloss.Style) []string {
	trimmed := strings.TrimLeft(line, " ")
	if strings.HasPrefix(trimmed, "... (") {
		return []string{rail + hintSt.Render(ansi.Truncate(trimmed, maxW, "…"))}
	}

	sign := diffSignByte(line)
	if sign == 0 {
		wrapped := wrapPlainLine(line, maxW)
		out := make([]string, len(wrapped))
		for i, wl := range wrapped {
			out[i] = rail + lipgloss.NewStyle().Foreground(softFgColor).Render(wl)
		}
		return out
	}

	// 拆出行号前缀与 "+/- 内容" 以便分别着色（行号暗显，变更内容着绿/红）。
	signIdx := strings.IndexByte(line, sign)
	prefix := ""
	rest := line
	if signIdx > 0 {
		prefix = line[:signIdx]
		rest = line[signIdx:]
	}
	codeSt := addSt
	if sign == '-' {
		codeSt = delSt
	}

	prefixW := ansi.StringWidth(prefix)
	bodyW := maxW - prefixW
	if bodyW < 8 {
		bodyW = maxW
		prefix = ""
		rest = line
	}

	wrapped := wrapPlainLine(rest, bodyW)
	out := make([]string, len(wrapped))
	contPad := strings.Repeat(" ", ansi.StringWidth(prefix))
	for i, wl := range wrapped {
		if i == 0 {
			out[i] = rail + lineNoSt.Render(prefix) + codeSt.Render(wl)
		} else {
			out[i] = rail + contPad + codeSt.Render(wl)
		}
	}
	return out
}

// wrapPlainLine 按显示列硬折行。保留空行、空格和完整字素。
func wrapPlainLine(s string, maxW int) []string {
	if maxW <= 0 {
		return []string{s}
	}
	if strings.Contains(s, "\x1b") {
		s = ansi.Strip(s)
	}
	var lines []string
	for {
		part, rest := takePlainLine(s, maxW)
		lines = append(lines, part)
		if rest == "" {
			return lines
		}
		s = rest
	}
}

// takePlainLine 用同一个字节位置切出首行和余串。调用方必须先去除 ANSI
// 控制序列，否则转义序列中的可打印字符也会计入显示宽度。
// ansi.Cut 可能补入后面的颜色复位序列，不能用它的结果推算消耗量。
func takePlainLine(s string, limit int) (string, string) {
	cols := 0
	for pos := 0; pos < len(s); {
		cluster, w := ansi.FirstGraphemeCluster(s[pos:], ansi.GraphemeWidth)
		// 即使列宽只有 1，也要完整消耗首个双宽字素。
		if cols > 0 && w > 0 && cols+w > limit {
			return s[:pos], s[pos:]
		}
		cols += w
		pos += len(cluster)
	}
	return s, ""
}

// 绘制和鼠标命中共用一套滑块尺寸与舍入规则。
type scrollTrack struct {
	thumb, travel, maxOffset int
}

func (m *model) chatTrack(height int) scrollTrack {
	total, visible := m.chatViewport.TotalLineCount(), m.chatViewport.Height()
	if height < 2 || visible <= 0 || total <= visible {
		return scrollTrack{}
	}
	thumb := max(1, height*visible/total)
	return scrollTrack{thumb, height - thumb, total - visible}
}

// 滑块顶端以 1/8 字符行为单位，只有真实端点可占用首末位置。
func (s scrollTrack) positionEighths(offset float64) int {
	if s.maxOffset == 0 || offset <= 0 {
		return 0
	}
	if offset >= float64(s.maxOffset) {
		return s.travel * 8
	}
	return min(max(1, int(math.Round(offset*float64(s.travel*8)/float64(s.maxOffset)))), s.travel*8-1)
}

func (s scrollTrack) offsetForRow(pos float64) float64 {
	if s.travel == 0 {
		return 0
	}
	return min(max(pos, 0), float64(s.travel)) * float64(s.maxOffset) / float64(s.travel)
}

// 索引为滑块顶端在格内向下偏移的八分之一行数。
var thumbEdgeGlyph = [8]string{"", "▇", "▆", "▅", "▄", "▃", "▂", "▁"}

func (m *model) scrollbarDividers(height int) []string {
	out := make([]string, height)
	s := m.chatTrack(height)
	track := " "
	if s.thumb > 0 {
		track = scrollTrackStyle.Render(" ")
	}
	for i := range out {
		out[i] = track
	}
	if s.thumb == 0 {
		return out
	}
	offset := float64(m.chatViewport.YOffset())
	if a := m.chatScroll.motion; a.active() {
		offset = a.position
	}
	pos := s.positionEighths(offset)
	row, part := pos/8, pos%8
	full := scrollThumbStyle.Render("█")
	for i := row; i < row+s.thumb; i++ {
		out[i] = full
	}
	if part != 0 {
		// 上下缘共用轨道色与滑块色，下缘交换前景和背景，避免露出终端底色。
		glyph := thumbEdgeGlyph[part]
		out[row] = scrollThumbStyle.Render(glyph)
		out[row+s.thumb] = scrollThumbBottomStyle.Render(glyph)
	}
	return out
}
