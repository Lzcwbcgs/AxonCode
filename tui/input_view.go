package tui

import (
	"image/color"
	"strconv"
	"strings"
	"time"

	"axoncode/agent"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	// inputTextRows 是输入框 textarea 的初始单行高度（随多行/折行自动增高至 inputMaxTextRows）。
	inputTextRows    = 1
	inputMinTextRows = 1
	inputMaxTextRows = 6
	// inputGutterWidth 是输入区左侧固定 gutter 列宽：首行 "❯ "，续行 "  "。
	inputGutterWidth = 2
	// scrollbarWidth 是最右侧滚动条列宽：1 列。
	scrollbarWidth = 1
	// queuedMaxRows 排队区最多显示条数，超出折叠成 "… +N"。
	queuedMaxRows = 5
)

// wrappedVisualRows 估算单条逻辑行在 width 列宽内软折行后的可见行数（对齐 textarea 折行逻辑）。
func wrappedVisualRows(line string, width int) int {
	if width <= 0 || line == "" {
		return 1
	}
	if ansi.StringWidth(line) <= width {
		return 1
	}
	rows := 1
	col := 0
	runes := []rune(line)
	for i := 0; i < len(runes); {
		// 按连续非空格段（词）或单个空格/宽字符推进，接近 textarea 词折行表现
		if runes[i] == ' ' {
			if col+1 > width {
				rows++
				col = 0
			}
			col++
			i++
			continue
		}
		// 检查是否为连续 ASCII 词（不含空格）
		if runes[i] < 0x80 {
			j := i
			wordW := 0
			for j < len(runes) && runes[j] != ' ' && runes[j] < 0x80 {
				wordW++
				j++
			}
			if col > 0 && col+wordW > width && wordW <= width {
				rows++
				col = wordW
			} else {
				for k := i; k < j; k++ {
					if col+1 > width {
						rows++
						col = 0
					}
					col++
				}
			}
			i = j
			continue
		}
		rw := ansi.StringWidth(string(runes[i]))
		if rw <= 0 {
			rw = 1
		}
		if col > 0 && col+rw > width {
			rows++
			col = rw
		} else {
			col += rw
		}
		i++
	}
	return rows
}

// desiredInputTextRows 根据输入框文本内容与可用列宽计算理想显示行数，夹在 [inputMinTextRows, maxRows]。
func desiredInputTextRows(val string, width, maxRows int) int {
	if maxRows < inputMinTextRows {
		maxRows = inputMinTextRows
	}
	if val == "" {
		return inputMinTextRows
	}
	lines := strings.Split(val, "\n")
	total := 0
	for _, ln := range lines {
		total += wrappedVisualRows(ln, width)
		if total >= maxRows {
			return maxRows
		}
	}
	if total < inputMinTextRows {
		return inputMinTextRows
	}
	return total
}

// syncInputHeight 按当前输入内容动态调整 textarea 高度（初始 1 行，超出一行自动增高至上限，
// 清空后自动回落 1 行），并同步调整 chatViewport 高度以防遮挡。
func (m *model) syncInputHeight() {
	taW := m.input.Width()
	if taW <= 0 && m.width > 0 {
		taW = m.width - scrollbarWidth - inputGutterWidth
	}
	maxRows := inputMaxTextRows
	if m.height > 0 {
		// 矮终端给聊天区与上下边留足空间
		nonInput := 1 + m.statusBarHeight()
		if m.height >= 8 {
			nonInput += 2
		}
		if m.height >= 12 {
			nonInput += 2 // 上下内部呼吸空行
		}
		if capH := m.height - nonInput - 2; capH < maxRows {
			if capH < inputMinTextRows {
				capH = inputMinTextRows
			}
			maxRows = capH
		}
	}
	target := desiredInputTextRows(m.input.Value(), taW, maxRows)
	prev := m.input.Height()
	m.input.SetHeight(target)
	if target != prev && m.width > 0 && m.height > 0 {
		atBottom := m.chatViewport.AtBottom()
		_, vpH := m.layout()
		m.chatViewport.SetHeight(vpH)
		if atBottom {
			m.chatViewport.GotoBottom()
		}
	}
}

// statusColor 返回运行状态对应的克制语义色。
func statusColor(s string) color.Color {
	switch s {
	case "idle":
		return okColor
	case "thinking":
		return highlightColor
	case "streaming":
		return accentColor
	case "tool":
		return highlightColor
	case "error":
		return errColor
	}
	return dimColor
}

// statusIcon 返回各状态对应的 1 列等宽无 emoji 符号。
func statusIcon(s string) string {
	switch s {
	case "idle":
		return "●"
	case "thinking":
		return "◌"
	case "streaming":
		return "●"
	case "tool":
		return "◆"
	case "error":
		return "✗"
	}
	return "·"
}

// inputBorderColor 返回输入区上下细线的颜色：默认克制中性灰，
// 切到 plan / review 等特殊权限模式时给予温和色温提示，降低误操作风险。
func (m model) inputBorderColor() color.Color {
	switch m.mode {
	case agent.AgentMode_Plan:
		return infoColor
	case agent.AgentMode_Review:
		return warnColor
	}
	return borderColor
}

// inputRuleLine 渲染输入区上/下整宽细分隔线（全宽 ─）。
func (m model) inputRuleLine(width int) string {
	if width <= 0 {
		return ""
	}
	return lipgloss.NewStyle().Foreground(m.inputBorderColor()).Render(strings.Repeat("─", width))
}

// renderInputRows 渲染输入框（含上下对称呼吸空行、左侧 ❯ 提示符与拖拽选区高亮），
// 返回 padRows + textRows + padRows 行，随输入内容动态伸缩。
func (m model) renderInputRows(chatW, textRows, padRows int) []string {
	if textRows < 1 {
		textRows = 1
	}
	taW := chatW - inputGutterWidth
	if taW < 1 {
		taW = 1
	}
	taView := m.input.View()
	if m.inputSelecting {
		taView = applySelectionHighlight(taView, m.inputSelAnchor, m.inputSelEnd, taW)
	}
	taLines := strings.Split(taView, "\n")

	prompt := inputPromptStyle.Render("❯ ")
	if m.streaming || m.compactingFG {
		prompt = lipgloss.NewStyle().Foreground(dimColor).Bold(true).Render("❯ ")
	}
	blankGutter := strings.Repeat(" ", inputGutterWidth)
	fullBlank := strings.Repeat(" ", chatW+scrollbarWidth)

	rows := make([]string, 0, textRows+padRows*2)
	for i := 0; i < padRows; i++ {
		rows = append(rows, fullBlank)
	}
	for i := 0; i < textRows; i++ {
		tl := ""
		if i < len(taLines) {
			tl = taLines[i]
		}
		if i == 0 {
			rows = append(rows, prompt+tl)
		} else {
			rows = append(rows, blankGutter+tl)
		}
	}
	for i := 0; i < padRows; i++ {
		rows = append(rows, fullBlank)
	}
	return rows
}

// queuedDisplayLines 把流式期间排队的待发送消息渲染成输入框上方的紧凑预览列表。
func (m model) queuedDisplayLines(width int) []string {
	if len(m.queuedInput) == 0 {
		return nil
	}
	arrow := lipgloss.NewStyle().Foreground(highlightColor).Render("↳ ")
	textSt := lipgloss.NewStyle().Foreground(dimColor).Render
	gutter := strings.Repeat(" ", inputGutterWidth)
	avail := width - inputGutterWidth - 2 // 2 = "↳ " 宽
	if avail < 8 {
		avail = 8
	}
	shown := m.queuedInput
	overflow := 0
	if len(shown) > queuedMaxRows {
		overflow = len(shown) - (queuedMaxRows - 1)
		shown = shown[:queuedMaxRows-1]
	}
	lines := make([]string, 0, len(shown)+1)
	for _, q := range shown {
		oneLine := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(q)
		oneLine = ansi.Truncate(oneLine, avail, "…")
		lines = append(lines, gutter+arrow+textSt(oneLine))
	}
	if overflow > 0 {
		lines = append(lines, gutter+textSt("… +"+strconv.Itoa(overflow)))
	}
	return lines
}

// statusFooterLine 渲染输入框正上方的单行活动状态条（Claude Code 风格）：
//   - 压缩中：spinner + 压缩中… + 排队提示
//   - 运行中：spinner/圆点 + 状态词 + 实时耗时 + 当前工具 + 重试计数，右侧弱化显示 Esc×2 中断提示
//   - 已完成：✓ 完成 · 耗时 · N 次工具调用
//   - 出错：  ✗ 出错
//   - 初始空闲：留白（开启鼠标穿透时显示穿透徽标）
func (m model) statusFooterLine(width int) string {
	dim := lipgloss.NewStyle().Foreground(dimColor).Render
	faint := lipgloss.NewStyle().Foreground(subtleColor).Render
	const leadPad = "  "

	if m.compactingFG || m.compactingInTurn {
		head := m.spinner.View()
		word := lipgloss.NewStyle().Foreground(highlightColor).Bold(true).Render("压缩中…")
		hint := " · 消息将在压缩后自动发出"
		if len(m.queuedInput) > 0 {
			hint = " · 已排队 " + strconv.Itoa(len(m.queuedInput)) + " 条，压缩后自动发出"
		}
		return leadPad + head + " " + word + dim(hint)
	}

	if !m.streaming {
		if m.status == "error" {
			s := leadPad + lipgloss.NewStyle().Foreground(errColor).Render("✗ "+T("footer.error"))
			if m.mousePassthrough {
				s += dim(" · " + T("mouse.passthrough.badge"))
			}
			return s
		}
		if m.turnElapsed > 0 {
			done := lipgloss.NewStyle().Foreground(okColor).Render("✓ " + T("done.done"))
			s := leadPad + done + dim(" · "+formatElapsed(m.turnElapsed))
			if m.turnToolCalls > 0 {
				s += dim(" · " + strconv.Itoa(m.turnToolCalls) + " " + T("done.tools"))
			}
			if m.mousePassthrough {
				s += dim(" · " + T("mouse.passthrough.badge"))
			}
			return s
		}
		if m.mousePassthrough {
			return leadPad + dim(T("mouse.passthrough.badge"))
		}
		return ""
	}

	head := lipgloss.NewStyle().Foreground(statusColor(m.status)).Render(statusIcon(m.status))
	if m.thinking {
		head = m.spinner.View()
	}
	statusWord := lipgloss.NewStyle().Foreground(statusColor(m.status)).Bold(true).Render(T("footer." + m.status))
	left := leadPad + head + " " + statusWord + dim(" · "+formatElapsed(time.Since(m.turnStartedAt)))
	if m.activeTool != "" {
		left += dim(" · ") + lipgloss.NewStyle().Foreground(softFgColor).Render(m.activeTool)
	}
	if m.retryNotice != "" {
		left += dim(" · ") + lipgloss.NewStyle().Foreground(warnColor).Bold(true).Render("⟳ "+m.retryNotice)
	}
	if m.mousePassthrough {
		left += dim(" · " + T("mouse.passthrough.badge"))
	}

	// 宽屏下在右侧弱化展示中断提示（对标 Claude Code 的 "(esc to interrupt)"），不拥挤。
	right := faint(T("footer.interrupt")) + " "
	if width > 0 && ansi.StringWidth(left)+2+ansi.StringWidth(right) <= width {
		gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
		return left + strings.Repeat(" ", gap) + right
	}
	return left
}
