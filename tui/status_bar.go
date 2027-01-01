package tui

import (
	"image/color"
	"strconv"
	"strings"

	"axoncode/agent"
	"axoncode/tools"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// codegraphColor 给代码图谱状态上色：加载=主强调、就绪=绿、更新/降级=琥珀、空闲/禁用=暗。
func codegraphColor(s string) color.Color {
	switch s {
	case "loading":
		return highlightColor
	case "ready":
		return okColor
	case "stale", "degraded":
		return warnColor
	}
	return subtleColor
}

// modeBadgeColor 返回权限模式对应的语义色（auto=绿 / plan=蓝 / review=琥珀）。
func modeBadgeColor(mode agent.AgentMode) color.Color {
	switch mode {
	case agent.AgentMode_Plan:
		return infoColor
	case agent.AgentMode_Review:
		return warnColor
	default:
		return okColor
	}
}

// renderStatusBar 渲染输入框底部的科学状态栏（0 / 1 / 2 行，无 ASCII logo）。
//   - Row 1：权限模式 · 当前模型[模型槽位] · 工作区(会话)  <--->  上下文进度条 · 占用/窗口 · 缓存命中 · 输出
//   - Row 2：供应商 · 余额 · 沙箱 · 工作模式 · 代码图谱 · 任务进度  <--->  版本(升级提示) · /help
//
// 所有字段均按终端宽度自适应渐进折叠，保证任意宽度下不换行、不溢出、视觉对齐。
func (m model) renderStatusBar(width, height int) []string {
	if height <= 0 || width <= 0 {
		return nil
	}
	rows := make([]string, 0, height)
	rows = append(rows, m.statusBarPrimaryRow(width))
	if height >= 2 {
		rows = append(rows, m.statusBarSecondaryRow(width))
	}
	return rows
}

// statusBarPrimaryRow 渲染第一行核心实时遥测。
func (m model) statusBarPrimaryRow(width int) string {
	const leftPad = "  "
	const rightPad = " "
	innerW := width - len(leftPad) - len(rightPad)
	if innerW <= 0 {
		return strings.Repeat(" ", width)
	}

	sep := lipgloss.NewStyle().Foreground(subtleColor).Render(" · ")
	modeBadge := lipgloss.NewStyle().Foreground(modeBadgeColor(m.mode)).Bold(true).Render("▸ " + string(m.mode))

	// 当前模型 + 模型槽位
	curModel := m.activeModelID
	if i := strings.LastIndexByte(curModel, '/'); i >= 0 {
		curModel = curModel[i+1:]
	}
	if curModel == "" {
		curModel = "—"
	}
	routing := m.modelPin
	if routing == "" {
		routing = "flash"
	}
	routingColor := dimColor
	if routing == "pro" {
		routingColor = accentColor
	} else if routing == "flash" {
		routingColor = okColor
	}
	modelSeg := lipgloss.NewStyle().Foreground(softFgColor).Render(curModel) +
		lipgloss.NewStyle().Foreground(routingColor).Render(" ["+routing+"]")
	modelCompact := lipgloss.NewStyle().Foreground(softFgColor).Render(curModel)

	// 右侧上下文指标按宽→窄多档候选，择最长能放下的档位。
	rightCandidates := m.contextTelemetryCandidates()

	// 工作区与会话 ID
	sidSeg := ""
	if len(m.sessionID) >= 8 {
		sidSeg = lipgloss.NewStyle().Foreground(subtleColor).Render(" (" + m.sessionID[:8] + ")")
	}

	// 尝试用最完整的右侧指标，为左侧工作区路径动态分配剩余列宽。
	baseLeft := modeBadge + sep + modelSeg
	baseLeftW := ansi.StringWidth(baseLeft)
	if baseLeftW+12 > innerW {
		baseLeft = modeBadge + sep + modelCompact
		baseLeftW = ansi.StringWidth(baseLeft)
	}

	var chosenRight string
	var chosenLeft string
	for _, rc := range rightCandidates {
		rw := ansi.StringWidth(rc)
		// 左侧总可用宽 = innerW - rw - 2（左右间距至少 2 空格）
		leftBudget := innerW - rw - 2
		if leftBudget < baseLeftW {
			continue
		}
		chosenRight = rc
		rem := leftBudget - baseLeftW
		chosenLeft = baseLeft
		// 若剩余空间够放工作区路径，追加 " · <cwd>[ (sid)]"
		if m.workspace != "" && rem >= 10 {
			pathBudget := rem - 3 // 扣掉 " · "
			withSid := false
			if sidSeg != "" && pathBudget-ansi.StringWidth(sidSeg) >= 12 {
				pathBudget -= ansi.StringWidth(sidSeg)
				withSid = true
			}
			cwd := abbreviatePath(m.workspace, pathBudget)
			cwdSeg := lipgloss.NewStyle().Foreground(dimColor).Render(cwd)
			if withSid {
				chosenLeft = baseLeft + sep + cwdSeg + sidSeg
			} else {
				chosenLeft = baseLeft + sep + cwdSeg
			}
		}
		break
	}

	// 极窄终端兜底：不放右侧或只留最简模式 + 最简右侧
	if chosenLeft == "" {
		chosenRight = rightCandidates[len(rightCandidates)-1]
		rw := ansi.StringWidth(chosenRight)
		if ansi.StringWidth(modeBadge)+2+rw <= innerW {
			chosenLeft = modeBadge
		} else {
			chosenLeft = modeBadge
			chosenRight = ""
		}
	}

	return leftPad + joinLeftRight(chosenLeft, chosenRight, innerW) + rightPad
}

// contextTelemetryCandidates 按信息密度从高到低返回右侧上下文遥测候选串。
func (m model) contextTelemetryCandidates() []string {
	dim := lipgloss.NewStyle().Foreground(dimColor).Render
	subtle := lipgloss.NewStyle().Foreground(subtleColor).Render
	soft := lipgloss.NewStyle().Foreground(softFgColor).Render

	u := m.lastUsage
	if u == nil {
		return []string{dim("ctx ") + subtle("—")}
	}
	ctxWin := m.compactCtxWin()

	// 无配置窗口上限：只报实测 prompt token + 缓存/输出
	if ctxWin <= 0 || u.PromptTokens <= 0 {
		base := dim("ctx ") + soft(formatTokenCount(u.PromptTokens))
		var out []string
		if u.CompletionTokens > 0 {
			out = append(out, base+subtle(" · ↑")+dim(formatTokenCount(u.CompletionTokens)))
		}
		out = append(out, base)
		return out
	}

	pct := u.PromptTokens * 100 / ctxWin
	if pct > 100 {
		pct = 100
	}
	gauge := renderContextGauge(pct, 6)
	pctColor := softFgColor
	if pct >= 80 {
		pctColor = errColor
	} else if pct >= 60 {
		pctColor = warnColor
	}
	pctStr := lipgloss.NewStyle().Foreground(pctColor).Bold(pct >= 80).Render(strconv.Itoa(pct) + "%")
	tokRatio := dim(formatTokenCount(u.PromptTokens) + "/" + formatTokenCount(ctxWin))
	cacheStr := dim(strconv.Itoa(u.PromptCacheHitTokens*100/u.PromptTokens) + "% hit")
	outTokStr := ""
	if u.CompletionTokens > 0 {
		outTokStr = dim("↑" + formatTokenCount(u.CompletionTokens))
	}

	sep := subtle(" · ")
	cands := make([]string, 0, 5)
	full := dim("ctx ") + gauge + " " + pctStr + " " + tokRatio + sep + cacheStr
	if outTokStr != "" {
		cands = append(cands, full+sep+outTokStr)
	}
	cands = append(cands,
		full,
		dim("ctx ")+gauge+" "+pctStr+" "+tokRatio,
		dim("ctx ")+gauge+" "+pctStr,
		dim("ctx ")+pctStr,
	)
	return cands
}

// renderContextGauge 渲染定宽 n 格的精密上下文进度条（▰ 已用 / ▱ 剩余，1 列等宽无 emoji）。
func renderContextGauge(pct, slots int) string {
	if slots <= 0 {
		return ""
	}
	filled := (pct*slots + 50) / 100
	if pct > 0 && filled == 0 {
		filled = 1
	}
	if filled > slots {
		filled = slots
	}
	fillColor := okColor
	if pct >= 80 {
		fillColor = errColor
	} else if pct >= 60 {
		fillColor = warnColor
	}
	filledPart := lipgloss.NewStyle().Foreground(fillColor).Render(strings.Repeat("▰", filled))
	emptyPart := lipgloss.NewStyle().Foreground(subtleColor).Render(strings.Repeat("▱", slots-filled))
	return filledPart + emptyPart
}

// statusBarSecondaryRow 渲染第二行环境与元信息（供应商 · 余额 · 沙箱 · 工作模式 · 代码图谱 · 任务  <--->  版本 · /help）。
func (m model) statusBarSecondaryRow(width int) string {
	const leftPad = "  "
	const rightPad = " "
	innerW := width - len(leftPad) - len(rightPad)
	if innerW <= 0 {
		return strings.Repeat(" ", width)
	}

	dim := lipgloss.NewStyle().Foreground(dimColor).Render
	subtle := lipgloss.NewStyle().Foreground(subtleColor).Render
	sep := subtle(" · ")

	// === 右侧：版本号（有新版本时醒目提示） + /help ===
	ver := m.version
	if ver == "" {
		ver = "dev"
	}
	verSeg := subtle("v" + ver)
	if m.upgradeAvailable && m.latestVersion != "" {
		verSeg = dim("v"+ver) + " " + lipgloss.NewStyle().Foreground(highlightColor).Bold(true).Render("↑ "+m.latestVersion)
	}
	helpSeg := subtle("/help")

	rightFull := verSeg + sep + helpSeg
	rightCompact := verSeg

	// === 左侧按优先级排列的原子指标 ===
	type item struct {
		text string
		prio int // 越小优先级越高（窄屏时先丢大 prio）
	}
	var items []item

	// 1) 沙箱边界（off 用暖琥珀警示，优先保留）
	sbMode := tools.CurrentSandboxMode()
	var sbSeg string
	switch sbMode {
	case tools.SandboxOff:
		sbSeg = lipgloss.NewStyle().Foreground(warnColor).Render("sandbox:off")
	case tools.SandboxDocker:
		sbSeg = lipgloss.NewStyle().Foreground(infoColor).Render("sandbox:docker")
	default:
		if tools.NativeIsolationActive() {
			sbSeg = dim("sandbox:native(OS)")
		} else if tools.NativeIsolationError() != nil {
			sbSeg = lipgloss.NewStyle().Foreground(warnColor).Render("sandbox:native(unavailable)")
		} else {
			sbSeg = dim("sandbox:native")
		}
	}
	items = append(items, item{text: sbSeg, prio: 1})

	// 2) 活跃 Todo / Plan 进度（仅存在活跃任务时显示，高信噪比）
	if m.plan != nil && len(m.plan.items) > 0 {
		summary := renderPlanSummary(m.plan, 0)[0]
		kindLabel := "todo"
		if m.planKind == "createplan" {
			kindLabel = "plan"
		}
		col := accentColor
		if m.plan.allFinished() {
			col = okColor
		}
		items = append(items, item{
			text: lipgloss.NewStyle().Foreground(col).Render(kindLabel + " " + summary),
			prio: 1,
		})
	}

	// 3) 余额（已知且非 "-" 时温润高亮）
	if m.balance != "" && m.balance != "-" {
		items = append(items, item{
			text: lipgloss.NewStyle().Foreground(highlightColor).Render(m.balance),
			prio: 2,
		})
	} else if m.balance == "" {
		// 尚未探到时不占额外噪声；若供应商有 endpoint 已够清晰
	}

	// 4) 供应商接口 host
	host := endpointHost(m.models)
	if host == "" {
		host = "(not set)"
	}
	items = append(items, item{text: subtle(host), prio: 3})

	// 5) 工作模式（kp / openspec / sp）
	if m.workingMode != "" {
		items = append(items, item{text: subtle(string(m.workingMode)), prio: 4})
	}

	// 6) 代码图谱状态（仅在非 idle 时显示，避免空闲态出现无意义的 "graph:—" 噪声）
	if cgState := tools.CodeGraphStatus(); cgState != "" && cgState != "idle" {
		cgVal := lipgloss.NewStyle().Foreground(codegraphColor(cgState)).Render(T("codegraph." + cgState))
		items = append(items, item{text: subtle("graph:") + cgVal, prio: 4})
	}

	// 按展示顺序拼装（供应商 · 余额 · 沙箱 · 工作模式 · 图谱 · 任务），超宽时按高 prio 逐个裁减。
	// 为保持稳定可读的从左到右阅读顺序，先定固定展示序，再按 maxPrio 阈值过滤。
	ordered := make([]item, 0, len(items))
	findByPrio := func(p int) {
		for _, it := range items {
			if it.prio == p {
				ordered = append(ordered, it)
			}
		}
	}
	// 展示顺序：供应商(3) · 余额(2) · 沙箱(1:sb) · 工作模式(4) · 图谱(5) · 任务(1:plan)
	findByPrio(3)
	findByPrio(2)
	for _, it := range items {
		if it.prio == 1 && strings.Contains(ansi.Strip(it.text), "sandbox:") {
			ordered = append(ordered, it)
		}
	}
	findByPrio(4)
	findByPrio(5)
	for _, it := range items {
		if it.prio == 1 && !strings.Contains(ansi.Strip(it.text), "sandbox:") {
			ordered = append(ordered, it)
		}
	}

	buildLeft := func(maxPrio int) string {
		parts := make([]string, 0, len(ordered))
		for _, it := range ordered {
			if it.prio <= maxPrio {
				parts = append(parts, it.text)
			}
		}
		return strings.Join(parts, sep)
	}

	chosenRight := rightFull
	if ansi.StringWidth(rightFull)+10 > innerW {
		chosenRight = rightCompact
	}
	if ansi.StringWidth(chosenRight) >= innerW {
		chosenRight = ""
	}
	leftBudget := innerW
	if chosenRight != "" {
		leftBudget = innerW - ansi.StringWidth(chosenRight) - 2
	}

	chosenLeft := ""
	for maxP := 5; maxP >= 1; maxP-- {
		cand := buildLeft(maxP)
		if ansi.StringWidth(cand) <= leftBudget {
			chosenLeft = cand
			break
		}
	}
	if chosenLeft == "" && leftBudget > 0 {
		chosenLeft = ansi.Truncate(buildLeft(1), leftBudget, "…")
	}

	return leftPad + joinLeftRight(chosenLeft, chosenRight, innerW) + rightPad
}

// joinLeftRight 在精确 width 列内把 left 靠左、right 靠右拼接，保证输出严格等于 width 列宽。
func joinLeftRight(left, right string, width int) string {
	if width <= 0 {
		return ""
	}
	lw := ansi.StringWidth(left)
	rw := ansi.StringWidth(right)
	if right == "" {
		if lw > width {
			return ansi.Cut(left, 0, width)
		}
		return left + strings.Repeat(" ", width-lw)
	}
	if lw+rw+1 <= width {
		return left + strings.Repeat(" ", width-lw-rw) + right
	}
	// 放不下时优先截断 left，保留 right
	maxL := width - rw - 1
	if maxL <= 0 {
		if rw > width {
			return ansi.Cut(right, 0, width)
		}
		return strings.Repeat(" ", width-rw) + right
	}
	left = ansi.Truncate(left, maxL, "…")
	lw = ansi.StringWidth(left)
	gap := width - lw - rw
	if gap < 0 {
		gap = 0
	}
	return left + strings.Repeat(" ", gap) + right
}
