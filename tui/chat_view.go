package tui

import (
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
	if firstArgBudget < 8 {
		// 名字本身就很长，直接把 arg 放到下一行
		res := []string{dot + nameSt.Render(name) + parenSt.Render("(")}
		contW := width - chatSubIndentWidth
		if contW < 8 {
			contW = 8
		}
		wrapped := wrapPlainLine(arg, contW)
		for i, wl := range wrapped {
			suffix := ""
			if i == len(wrapped)-1 {
				suffix = parenSt.Render(")")
			}
			res = append(res, "    "+argSt.Render(wl)+suffix)
		}
		return res
	}

	firstPart := ansi.Cut(arg, 0, firstArgBudget)
	rest := strings.TrimPrefix(arg, firstPart)
	res := []string{dot + nameSt.Render(name) + parenSt.Render("(") + argSt.Render(firstPart)}
	contW := width - chatSubIndentWidth
	if contW < 8 {
		contW = 8
	}
	wrapped := wrapPlainLine(rest, contW)
	for i, wl := range wrapped {
		if i == len(wrapped)-1 {
			// 最后一行拼 ")"
			if ansi.StringWidth(wl)+1 > contW && contW > 1 {
				wl = ansi.Truncate(wl, contW-1, "…")
			}
			res = append(res, "    "+argSt.Render(wl)+parenSt.Render(")"))
		} else {
			res = append(res, "    "+argSt.Render(wl))
		}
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

// wrapPlainLine 按显示宽度对无 ANSI 纯文本硬折行，保证单行绝不超宽。
func wrapPlainLine(s string, maxW int) []string {
	if maxW <= 0 || s == "" {
		return []string{s}
	}
	if ansi.StringWidth(s) <= maxW {
		return []string{s}
	}
	var lines []string
	rem := s
	for rem != "" {
		if ansi.StringWidth(rem) <= maxW {
			lines = append(lines, rem)
			break
		}
		part := ansi.Cut(rem, 0, maxW)
		if part == "" {
			// 极端情况：首字符宽度 > maxW，至少推进一个 rune 防止死循环
			r := []rune(rem)
			part = string(r[:1])
		}
		lines = append(lines, part)
		rem = strings.TrimPrefix(rem, part)
	}
	return lines
}

// scrollbarDividers 生成 chat 区最右侧 1 列的轻量滚动条：
//   - 内容未溢出时全为空白（零视觉干扰）
//   - 内容溢出时用极细暗轨 │ 与中性滑块 ┃ 标示当前视口位置，支持鼠标拖拽定位
func (m model) scrollbarDividers(height int) []string {
	out := make([]string, height)
	for i := range out {
		out[i] = " "
	}
	if height <= 0 {
		return out
	}
	total := m.chatViewport.TotalLineCount()
	visible := m.chatViewport.Height()
	if total <= visible || visible <= 0 {
		return out
	}
	track := scrollTrackStyle.Render("│")
	thumbStr := scrollThumbStyle.Render("┃")
	for i := range out {
		out[i] = track
	}
	thumb := height * visible / total
	if thumb < 1 {
		thumb = 1
	}
	if thumb > height {
		thumb = height
	}
	maxOff := total - visible
	yoff := m.chatViewport.YOffset()
	if yoff < 0 {
		yoff = 0
	}
	if yoff > maxOff {
		yoff = maxOff
	}
	pos := 0
	if maxOff > 0 {
		pos = yoff * (height - thumb) / maxOff
	}
	if pos > height-thumb {
		pos = height - thumb
	}
	for i := pos; i < pos+thumb && i < height; i++ {
		out[i] = thumbStr
	}
	return out
}

// scrollChatToTrackRow 把滚动条轨道上的第 row 行映射成 chat 的滚动偏移并应用。
func (m *model) scrollChatToTrackRow(row, trackH int) {
	total := m.chatViewport.TotalLineCount()
	visible := m.chatViewport.Height()
	if total <= visible || visible <= 0 || trackH <= 0 {
		return
	}
	thumb := trackH * visible / total
	if thumb < 1 {
		thumb = 1
	}
	if thumb > trackH {
		thumb = trackH
	}
	maxOff := total - visible
	target := maxOff
	if denom := trackH - thumb; denom > 0 {
		target = (row - thumb/2) * maxOff / denom
	}
	if target < 0 {
		target = 0
	}
	if target > maxOff {
		target = maxOff
	}
	m.chatViewport.SetYOffset(target)
}
