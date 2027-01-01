package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// wrapView 把字符串 mainUI 包成 v2 tea.View，并声明式设置 alt-screen / mouse mode。
func (m model) wrapView(content string) tea.View {
	v := tea.NewView(content)
	v.AltScreen = true
	v.ReportFocus = true
	v.MouseMode = tea.MouseModeCellMotion
	// 鼠标穿透模式：关掉鼠标捕获，让终端原生处理右键粘贴与文字选择（F2 切换）。
	if m.mousePassthrough || m.showSetup || m.showMcpAdd || m.showSkillAdd || m.showWebConfig {
		v.MouseMode = tea.MouseModeNone
	}
	return v
}

// frameMetrics 是整帧单列全宽布局的唯一几何真相源（View / layout / 光标 / 鼠标命中 / palette 共用）。
//
// 纵向结构（Claude Code 风格动态流式定位：启动/内容少时输入框紧贴内容下方，随对话增长自然下推并停靠底边）：
//
//	[0, bodyH)                       聊天视口可见内容（chatW 列）+ 右侧轻量滚动条（1 列）
//	[activityY, activityY+activityH) 活动状态区（空闲时 1 行呼吸空行；活跃时上下各留 1 行呼吸空隙包夹 spinner/摘要）
//	[queuedY, queuedY+queuedH)       排队待发送消息（仅 len(queuedInput)>0 时占行）
//	inputTopBarY                     输入框上细线 ─（高终端时 1 行；─ 居中天然形成柔和上边距）
//	[inputTextY, inputTextY+inRows)  输入框 textarea（初始 1 行，随内容自动增高至 6 行，左 ❯ gutter 2 列）
//	inputBotBarY                     输入框下细线 ─（高终端时 1 行；─ 居中天然形成柔和下边距）
//	[statusBarY, statusBarY+statusH) 状态栏（0 / 1 / 2 行，跟随输入框下方，Ctrl+B 或 /status 显隐）
//	[statusBarY+statusH, m.height)   未占满时的底部留白（随对话增长自动收缩至 0）
type frameMetrics struct {
	chatW          int
	maxBodyH       int // 扣掉排队区后聊天区最大允许高度
	bodyH          int // 本帧聊天区实际占用行数（内容少时紧贴内容，满屏后等于 maxBodyH）
	activityLine   string
	activityTopGap int
	activityBotGap int
	activityH      int
	queuedH        int
	queuedLines    []string
	showRules      bool
	inputTextRows  int
	activityY      int
	queuedY        int
	inputTopBarY   int
	inputTextY     int
	inputBotBarY   int
	statusBarY     int
	statusBarH     int
}

// statusBarHeight 根据 hideStatusPanel 与终端高度计算底部状态栏行数（0 / 1 / 2）。
func (m model) statusBarHeight() int {
	if m.hideStatusPanel || m.height < 10 {
		return 0
	}
	if m.height < 14 {
		return 1
	}
	return 2
}

// metrics 计算当前帧的全部区域尺寸与起止行号。
func (m model) metrics() frameMetrics {
	chatW := m.width - scrollbarWidth
	if chatW < 1 {
		chatW = 1
	}
	statusH := m.statusBarHeight()
	showRules := m.height >= 8
	ruleRows := 0
	if showRules {
		ruleRows = 2 // 上细线 1 + 下细线 1
	}

	queuedLines := m.queuedDisplayLines(m.width)
	activityLine := m.statusFooterLine(m.width)
	activityTopGap, activityBotGap := 0, 0
	if activityLine != "" && m.height >= 14 {
		// 发送后思考中/工具运行/完成态：与上方消息留 1 行呼吸空隙，避免紧贴显得拥挤；
		// 无排队消息时下方也留 1 行空隙与输入框上细线拉开层次。
		activityTopGap = 1
		if len(queuedLines) == 0 {
			activityBotGap = 1
		}
	}
	activityH := activityTopGap + 1 + activityBotGap

	inRows := m.input.Height()
	if inRows < inputMinTextRows {
		inRows = inputMinTextRows
	}
	if inRows > inputMaxTextRows {
		inRows = inputMaxTextRows
	}
	baseChrome := activityH + ruleRows + statusH
	if maxIn := m.height - baseChrome - 1; maxIn < inRows {
		if maxIn < 1 {
			maxIn = 1
		}
		inRows = maxIn
	}
	chromeH := baseChrome + inRows

	vpH := m.height - chromeH
	if vpH < 1 {
		vpH = 1
	}

	if maxQ := vpH - 1; len(queuedLines) > maxQ {
		if maxQ < 0 {
			maxQ = 0
		}
		queuedLines = queuedLines[:maxQ]
	}
	queuedH := len(queuedLines)

	maxBodyH := vpH - queuedH
	if maxBodyH < 1 {
		maxBodyH = 1
	}

	// 动态流式定位（Claude Code 风格）：内容不足一屏时，输入框与状态栏紧跟内容下方；
	// 内容增长到 maxBodyH 及以上时，自然停靠到底部并由 chatViewport 接管滚动。
	// 当 TotalLineCount()==0（尚未渲染内容）时维持 maxBodyH 作为兜底高度。
	bodyH := maxBodyH
	if contentLines := m.chatViewport.TotalLineCount(); contentLines > 0 && contentLines < maxBodyH {
		bodyH = contentLines
	}

	activityY := bodyH
	queuedY := activityY + activityH
	inputTopBarY := queuedY + queuedH
	inputTextY := inputTopBarY
	if showRules {
		inputTextY++
	}
	inputBotBarY := inputTextY + inRows - 1
	if showRules {
		inputBotBarY++
	}
	statusBarY := inputBotBarY + 1

	return frameMetrics{
		chatW:          chatW,
		maxBodyH:       maxBodyH,
		bodyH:          bodyH,
		activityLine:   activityLine,
		activityTopGap: activityTopGap,
		activityBotGap: activityBotGap,
		activityH:      activityH,
		queuedH:        queuedH,
		queuedLines:    queuedLines,
		showRules:      showRules,
		inputTextRows:  inRows,
		activityY:      activityY,
		queuedY:        queuedY,
		inputTopBarY:   inputTopBarY,
		inputTextY:     inputTextY,
		inputBotBarY:   inputBotBarY,
		statusBarY:     statusBarY,
		statusBarH:     statusH,
	}
}

// layout 返回 chat viewport 的可用宽度与基础高度（保留原有签名，供 resize / toggleStatusPanel / 鼠标命中调用）。
func (m model) layout() (leftW, vpH int) {
	mtr := m.metrics()
	return mtr.chatW, mtr.maxBodyH
}

// 聊天内容已在 refreshViewport 里换行并清理控制字符。
// 只复制可见行的字符串头，避免每帧让 viewport 和 Lip Gloss 重排再拆行。
// 返回的切片独立于历史，选区反色不会修改缓存。
func (m *model) visibleChatLines(layout frameMetrics) []string {
	v := &m.chatViewport
	rows := make([]string, layout.bodyH)
	if v.XOffset() != 0 || v.TotalLineCount() != len(m.chatLines) {
		copy(rows, strings.Split(v.View(), "\n"))
	} else {
		copy(rows, m.chatLines[min(v.YOffset(), len(m.chatLines)):])
	}
	padding := strings.Repeat(" ", layout.chatW)
	for i, line := range rows {
		w := lineDisplayWidth(line)
		if w < layout.chatW {
			rows[i] = line + padding[:layout.chatW-w]
		} else if w > layout.chatW {
			rows[i] = ansi.Cut(line, 0, layout.chatW)
		}
	}
	return rows
}

func (m model) View() tea.View {
	if m.width < 30 || m.height < 7 {
		return m.wrapView(T("misc.terminal_too_small"))
	}

	mtr := m.metrics()

	// === 1. 聊天区（全宽 chatW × bodyH）+ 右侧轻量 1 列滚动条 ===
	chatLines := m.visibleChatLines(mtr)
	if m.selecting && m.selAnchor != m.selEnd {
		highlightLines(chatLines, m.chatViewport.YOffset(), m.selAnchor, m.selEnd, mtr.chatW)
	}
	sbDivs := m.scrollbarDividers(mtr.bodyH)

	rows := make([]string, 0, m.height)
	for i := 0; i < mtr.bodyH; i++ {
		sb := " "
		if i < len(sbDivs) {
			sb = sbDivs[i]
		}
		rows = append(rows, chatLines[i]+sb)
	}

	// === 2. 活动状态区（空闲 1 行留白；活跃时上下呼吸留白包夹 spinner / 耗时 / 完成摘要）===
	blankFull := strings.Repeat(" ", m.width)
	for i := 0; i < mtr.activityTopGap; i++ {
		rows = append(rows, blankFull)
	}
	rows = append(rows, mtr.activityLine)
	for i := 0; i < mtr.activityBotGap; i++ {
		rows = append(rows, blankFull)
	}

	// === 3. 排队待发送消息区（流式期间有排队才占行）===
	if mtr.queuedH > 0 {
		rows = append(rows, mtr.queuedLines...)
	}

	// === 4. 输入框（Claude Code 风格：上细线 + 紧凑动态 1..6 行编辑区 + 下细线）===
	if mtr.showRules {
		rows = append(rows, m.inputRuleLine(m.width))
	}
	inputRows := m.renderInputRows(mtr.chatW, mtr.inputTextRows)
	for _, r := range inputRows {
		rows = append(rows, r)
	}
	if mtr.showRules {
		rows = append(rows, m.inputRuleLine(m.width))
	}

	// === 5. 科学状态栏（0 / 1 / 2 行，紧随输入框下方）===
	if mtr.statusBarH > 0 {
		rows = append(rows, m.renderStatusBar(m.width, mtr.statusBarH)...)
	}

	// 动态布局未占满整屏时补齐底部留白，使整帧在进 normalizeFrame 前即精确等于 width × height。
	if len(rows) < m.height {
		blankRow := strings.Repeat(" ", m.width)
		for len(rows) < m.height {
			rows = append(rows, blankRow)
		}
	}

	mainUI := normalizeFrame(strings.Join(rows, "\n"), m.width, m.height)

	// === 6. 复制成功浮标 ===
	if m.copyHint != "" {
		hint := lipgloss.NewStyle().
			Foreground(copyBadgeFg).
			Background(copyBadgeBg).
			Bold(true).
			Render(" " + m.copyHint + " ")
		hw := ansi.StringWidth(hint)
		x := m.copyHintX + 1
		if x+hw > m.width {
			x = m.width - hw
		}
		if x < 0 {
			x = 0
		}
		y := m.copyHintY
		if y < 0 {
			y = 0
		}
		if y >= m.height {
			y = m.height - 1
		}
		mainUI = overlayAt(mainUI, hint, x, y)
	}

	// === 7. 命令 palette / @ 文件提及选择器（随输入框位置自适应展开方向）===
	// 当输入框悬浮在上半屏（状态栏下方有 >= 4 行空闲留白）时，菜单向输入框下方展开，不遮挡顶部横幅与消息；
	// 当输入框接近或停靠在底部时，菜单向输入框上细线正上方展开。
	placePalette := func(maxVis int, renderFn func(maxRows int) string) {
		belowStart := mtr.statusBarY + mtr.statusBarH
		availBelow := m.height - belowStart
		if availBelow >= 4 {
			maxRows := min(maxVis+1, availBelow)
			palette := renderFn(maxRows)
			mainUI = overlayAt(mainUI, palette, 0, belowStart)
			return
		}
		availAbove := mtr.inputTopBarY
		if availAbove <= 0 {
			return
		}
		maxRows := min(maxVis+1, availAbove)
		palette := renderFn(maxRows)
		palH := strings.Count(palette, "\n") + 1
		startY := mtr.inputTopBarY - palH
		if startY < 0 {
			startY = 0
		}
		mainUI = overlayAt(mainUI, palette, 0, startY)
	}
	if matches := filterSlashCommands(m.input.Value()); len(matches) > 0 && !m.showSetup {
		idx := m.commandPaletteIdx
		if idx >= len(matches) {
			idx = len(matches) - 1
		}
		if idx < 0 {
			idx = 0
		}
		placePalette(commandPaletteMaxVisible, func(maxRows int) string {
			return renderCommandPaletteMax(matches, idx, m.width, maxRows)
		})
	} else if _, _, query, active := fileMentionContext(m.input.Value(), m.input.Line(), m.input.Column()); active && len(m.fileMentionCache) > 0 && !m.showSetup {
		if matches := filterWorkspaceFiles(query, m.fileMentionCache, fileMentionMaxRows); len(matches) > 0 {
			idx := m.fileMentionIdx
			if idx >= len(matches) {
				idx = len(matches) - 1
			}
			if idx < 0 {
				idx = 0
			}
			placePalette(fileMentionMaxRows, func(maxRows int) string {
				return renderFileMentionPaletteMax(matches, idx, m.width, maxRows)
			})
		}
	}

	// === 8. 居中弹窗浮层 ===
	if m.showSetup {
		mainUI = overlayCentered(mainUI, m.setupModalBlock(), m.width, m.height)
	}
	if m.reviewPending {
		mainUI = overlayCentered(mainUI, m.reviewBlock(), m.width, m.height)
	}
	if m.showLangModal {
		mainUI = overlayCentered(mainUI, m.langModalBlock(), m.width, m.height)
	}
	if m.showWorkingModeModal {
		mainUI = overlayCentered(mainUI, m.workingModeModalBlock(), m.width, m.height)
	}
	if m.lspMenu != nil {
		mainUI = overlayCentered(mainUI, m.lspBlock(), m.width, m.height)
	}
	if m.showModelModal {
		mainUI = overlayCentered(mainUI, m.modelModalBlock(), m.width, m.height)
	}
	if m.showSandboxModal {
		mainUI = overlayCentered(mainUI, m.sandboxModalBlock(), m.width, m.height)
	}
	if m.showProviderModal {
		mainUI = overlayCentered(mainUI, m.providerModalBlock(), m.width, m.height)
	}
	if m.showReasoningModal {
		mainUI = overlayCentered(mainUI, m.reasoningModalBlock(), m.width, m.height)
	}
	if m.showMcpAdd {
		mainUI = overlayCentered(mainUI, m.mcpAddModalBlock(), m.width, m.height)
	}
	if m.showWebConfig {
		mainUI = overlayCentered(mainUI, m.webConfigModalBlock(), m.width, m.height)
	}
	if m.showMcpDelete {
		mainUI = overlayCentered(mainUI, m.mcpDeleteModalBlock(), m.width, m.height)
	}
	if m.showSkillAdd {
		mainUI = overlayCentered(mainUI, m.skillAddModalBlock(), m.width, m.height)
	}
	if m.showSkillDelete {
		mainUI = overlayCentered(mainUI, m.skillDeleteModalBlock(), m.width, m.height)
	}
	if m.showSessionList {
		mainUI = overlayCentered(mainUI, m.sessionListModalBlock(), m.width, m.height)
	}

	v := m.wrapView(normalizeFrame(mainUI, m.width, m.height))

	// === 9. 真实终端光标定位 ===
	modalOpen := m.lspMenu != nil || m.showSetup || m.showLangModal || m.showWorkingModeModal ||
		m.showModelModal || m.showSandboxModal || m.showProviderModal ||
		m.showReasoningModal || m.showMcpAdd || m.showWebConfig ||
		m.showMcpDelete || m.showSkillAdd || m.showSkillDelete ||
		m.showSessionList || m.reviewPending || m.askPending
	if !modalOpen && !m.cursorBlinkOff {
		if c := m.input.Cursor(); c != nil {
			c.Position.X += inputGutterWidth
			c.Position.Y += mtr.inputTextY
			v.Cursor = c
		}
	}
	return v
}

// normalizeFrame 把整帧锁到精确 width × height：行数不足补空行 / 过多截尾，
// 每行宽度不足补空格 / 过宽用 ansi.Cut 切到精确 width。
func normalizeFrame(s string, width, height int) string {
	checkFrame(s, width, height)
	if strings.ContainsRune(s, '\r') {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "")
	}
	s = sanitizeCursorMovers(s)
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	for i, ln := range lines {
		w := lineDisplayWidth(ln)
		switch {
		case w < width:
			lines[i] = ln + strings.Repeat(" ", width-w)
		case w > width:
			lines[i] = ansi.Cut(ln, 0, width)
		}
	}
	return strings.Join(lines, "\n")
}

// === 通用单选弹窗渲染（统一 Claude Code 克制卡片风格）===

func (m model) renderSelectModal(title string, options []string, selIdx int, footer string, preferredW int) string {
	titleLine := lipgloss.NewStyle().Bold(true).Foreground(strongFgColor).Render(title)
	w := preferredW
	if maxW := m.width - 4; maxW > 0 && w > maxW {
		w = maxW
	}
	innerW := w - 6
	if innerW < 12 {
		innerW = 12
	}

	rows := make([]string, 0, len(options))
	for i, opt := range options {
		marker := "  "
		if i == selIdx {
			marker = "▸ "
		}
		line := marker + opt
		if cur := ansi.StringWidth(line); cur < innerW {
			line += strings.Repeat(" ", innerW-cur)
		} else if cur > innerW {
			line = ansi.Truncate(line, innerW, "…")
		}
		rows = append(rows, modalOptionStyle(i == selIdx, false).Render(line))
	}

	parts := []string{titleLine, ""}
	parts = append(parts, rows...)
	parts = append(parts, "", lipgloss.NewStyle().Foreground(dimColor).Render(footer))
	content := lipgloss.JoinVertical(lipgloss.Left, parts...)
	return modalBoxStyle(w, borderColor).Render(content)
}

// reviewBlock 渲染审核确认弹窗。
func (m model) reviewBlock() string {
	title := lipgloss.NewStyle().Bold(true).Foreground(warnColor).Render(T("review.title"))
	desc := lipgloss.NewStyle().Foreground(softFgColor).Render(
		T("review.desc_prefix") + m.reviewToolName + " " + truncateReviewArgs(m.reviewToolArgs, 40))

	yesStyle := modalOptionStyle(m.reviewYesNo, false)
	if m.reviewYesNo {
		yesStyle = lipgloss.NewStyle().Bold(true).Foreground(okColor).Background(selBgColor)
	}
	noStyle := modalOptionStyle(!m.reviewYesNo, true)

	content := lipgloss.JoinVertical(lipgloss.Left,
		title,
		"",
		desc,
		"",
		yesStyle.Render(T("review.yes")),
		noStyle.Render(T("review.no")),
		"",
		lipgloss.NewStyle().Foreground(dimColor).Render(T("review.footer")),
	)
	w := 48
	if maxW := m.width - 4; maxW > 0 && w > maxW {
		w = maxW
	}
	return modalBoxStyle(w, warnColor).Render(content)
}

func (m model) langModalBlock() string {
	return m.renderSelectModal(
		T("lang.title"),
		[]string{T("lang.option.zh"), T("lang.option.en")},
		m.langModalIdx,
		T("lang.footer"),
		44,
	)
}

func (m model) providerModalBlock() string {
	return m.renderSelectModal(
		T("provider.title"),
		m.providerNames,
		m.providerModalIdx,
		T("lang.footer"),
		44,
	)
}

func (m model) workingModeModalBlock() string {
	return m.renderSelectModal(
		T("workingmode.title"),
		[]string{
			T("workingmode.opt.karpathy"),
			T("workingmode.opt.openspec"),
			T("workingmode.opt.superpowers"),
		},
		m.workingModeModalIdx,
		T("lang.footer"),
		46,
	)
}

func (m model) sandboxModalBlock() string {
	return m.renderSelectModal(
		T("sandbox.title"),
		[]string{
			T("sandbox.opt.native"),
			T("sandbox.opt.off"),
			T("sandbox.opt.docker"),
		},
		m.sandboxModalIdx,
		T("lang.footer"),
		46,
	)
}

func (m model) modelModalBlock() string {
	opts := m.modelOptions()
	for i, role := range opts {
		_, entry := m.models.Selected(role)
		opts[i] = fmt.Sprintf("%-5s  — %s", role, entry.Model)
	}
	return m.renderSelectModal(
		T("model.modal.title"),
		opts,
		m.modelModalIdx,
		T("model.footer"),
		52,
	)
}

// truncateReviewArgs 截断审核时显示的参数。
func truncateReviewArgs(args string, max int) string {
	if len(args) <= max {
		return args
	}
	return args[:max] + "…"
}
