package tui

import (
	"axoncode/agent"
	"axoncode/config"
	"axoncode/tools"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// 自定义表单的字段下标。顺序必须与 setupCustomFieldDefs 一致 —— buildCustomConfig 按下标取值,
// 用常量而不是裸数字,免得以后往表里插字段时漏改某处。
const (
	fCustomName = iota // 供应商名:存进 provider.yaml 的 key,/provider <名字> 按它切换
	fCustomFlashBaseURL
	fCustomFlashModel
	fCustomFlashAPIKey
	fCustomFlashMaxTokens
	fCustomFlashCtxWindow
	fCustomProBaseURL
	fCustomProModel
	fCustomProAPIKey
	fCustomProMaxTokens
	fCustomProCtxWindow
)

// setupCustomFieldDefs 定义「其它」自定义表单的字段顺序与元信息。
// group 是分组标题:与上一字段的 group 不同时,渲染时插一行组头(Provider / Flash / Pro)。
var setupCustomFieldDefs = []struct {
	group       string
	label       string
	placeholder string
	isInt       bool
}{
	{"Provider", "name", "openrouter", false},
	{"Flash", "base_url", "https://api.openai.com/v1", false},
	{"Flash", "model", "gpt-4o-mini", false},
	{"Flash", "api_key", "sk-...", false},
	{"Flash", "max_tokens", "8192", true},
	{"Flash", "context_window", "128K", true},
	{"Pro", "base_url", "https://api.openai.com/v1", false},
	{"Pro", "model", "gpt-4o", false},
	{"Pro", "api_key", "sk-...", false},
	{"Pro", "max_tokens", "8192", true},
	{"Pro", "context_window", "128K", true},
}

// newSetupCustomFields 按 setupCustomFieldDefs 创建一组空的自定义字段输入框(只留 placeholder 提示,
// 不预填当前配置 —— 预填后用户改的时候还得先删,反而麻烦)。焦点放第 0 个。
func newSetupCustomFields() []textinput.Model {
	fields := make([]textinput.Model, len(setupCustomFieldDefs))
	for i, def := range setupCustomFieldDefs {
		ti := textinput.New()
		ti.Prompt = "" // 去掉默认 "> ",避免和外层 [ ] 重复、并节省列宽
		ti.Placeholder = def.placeholder
		ti.CharLimit = 256
		if isCustomModelField(i) {
			ti.SetWidth(26) // 右侧预留「获取模型」按钮空间，使整行右缘与其它 40 列输入框齐平
		} else {
			ti.SetWidth(40)
		}
		fields[i] = ti
	}
	if len(fields) > 0 {
		fields[0].Focus()
	}
	return fields
}

// atoiOr 把字符串解析为正整数;空 / 非法 / 非正 → 回退 def。
func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
		return n
	}
	return def
}

// overlayCentered 把 fg(modal)叠在 bg(主 UI)上居中显示。
// 实现:
//  1. 拆 bg 和 fg 成行;算出 fg 的最大显示宽度(以 ansi.StringWidth 测,跟终端实际渲染一致)
//  2. 居中位置:startY = (height - fgHeight)/2, startX = (width - fgWidth)/2
//  3. 对每一行 fg,用 ansi.Cut 把对应 bg 行的 [startX, startX+fgW) 区间挖掉换成 fg 内容
//  4. 重新 join 输出
//
// bg 太短(行数少于 startY+fgH)时,缺失行不补,modal 会被截断。这种情况下终端高度不够,
// 不在 modal 区也没什么意义。
func overlayCentered(bg, fg string, width, height int) string {
	fgLines := strings.Split(strings.TrimRight(fg, "\n"), "\n")
	fgH := len(fgLines)
	fgW := 0
	for _, ln := range fgLines {
		if w := ansi.StringWidth(ln); w > fgW {
			fgW = w
		}
	}

	startY := (height - fgH) / 2
	startX := (width - fgW) / 2
	if startY < 0 {
		startY = 0
	}
	if startX < 0 {
		startX = 0
	}

	bgLines := strings.Split(bg, "\n")
	for i, fgLine := range fgLines {
		y := startY + i
		if y < 0 || y >= len(bgLines) {
			continue
		}
		bgLines[y] = spliceLineCells(bgLines[y], fgLine, startX, fgW)
	}
	return strings.Join(bgLines, "\n")
}

// spliceLineCells 把 fg 的所有 cell 拼到 bg 的 [atCol, atCol+fgW) 区间,
// 保留 bg 在该区间前后的内容(连同 ANSI 转义)。
// 用 ansi.Cut 处理 ANSI 边界,避免 bg 的 SGR 状态污染 fg 或 fg 之后内容。
func spliceLineCells(bg, fg string, atCol, fgW int) string {
	pre := ansi.Cut(bg, 0, atCol)
	// bg 在 atCol 之前太短 → 补空格到 atCol 列,保证 fg 起始位置对齐
	if preW := ansi.StringWidth(pre); preW < atCol {
		pre += strings.Repeat(" ", atCol-preW)
	}
	post := ""
	if bgW := ansi.StringWidth(bg); atCol+fgW < bgW {
		post = ansi.Cut(bg, atCol+fgW, bgW)
	}
	return pre + fg + post
}

// providerDisplay 把供应商 id 映射成展示名(custom → 其它/Other)。
func providerDisplay(p string) string {
	if p == config.ProviderCustom {
		return T("setup.provider.custom")
	}
	return p
}

// refreshSetupProviders 重建第一步的候选列表:
//
//	config.ProviderOptions(deepseek / mimo / kimi / qwen / 其它(自定义)=新建)
//	++ provider.yaml 里已存的自定义名(按 ProviderNames 的顺序,custom 垫底)
//
// 后半段就是「二次配置」的入口:选中已存的名字 → 第二步表单预填它当前的值,改完 Enter 覆盖同名槽。
// setupSavedStart 记下分界线,给渲染插分隔标题、给 Enter 判断该不该预填。
func (m *model) refreshSetupProviders() {
	list := append([]string(nil), config.ProviderOptions...)
	m.setupSavedStart = len(list)
	if names, err := config.ProviderNames(); err == nil {
		for _, n := range names {
			// 预设名走上面那段(选中只填 api_key),这里只收自定义存档。
			if !config.IsPresetProvider(n) {
				list = append(list, n)
			}
		}
	}
	m.setupProviders = list
	// 列表变短(删了一项)时把光标贴到末尾,而不是弹回顶部。
	if m.setupProviderIdx >= len(list) {
		m.setupProviderIdx = len(list) - 1
	}
	if m.setupProviderIdx < 0 {
		m.setupProviderIdx = 0
	}
}

// setupDeleteSelected 处理第一步的删除键:第一次按只记下待删的名字并要求再按一次确认,
// 第二次按才真正从 provider.yaml 移除 —— 存档里有 api key,误删的代价是重新去后台抄一遍。
//
// 只能删「已保存的自定义」那一段:预设供应商和「其它(自定义)」是固定入口而不是存档,删不掉。
// 删除只动 provider.yaml,当前生效的 model.yaml 原样不动(哪怕删的正是当前在用的那份配置)。
func (m *model) setupDeleteSelected() {
	if !m.setupEditingSaved() {
		m.setupErr = T("setup.error.delete_not_saved")
		m.setupDeleteConfirm = ""
		return
	}
	name := m.curProvider()
	if m.setupDeleteConfirm != name {
		m.setupDeleteConfirm = name // 第一次:亮确认提示,等第二下
		m.setupErr = ""
		return
	}
	m.setupDeleteConfirm = ""
	if err := config.DeleteProvider(name); err != nil {
		m.setupErr = fmt.Sprintf(T("setup.error.delete"), err)
		return
	}
	m.setupErr = ""
	m.refreshSetupProviders()
	m.appendChat("System", fmt.Sprintf(T("setup.deleted"), name))
}

// curProvider 返回当前选中的供应商名(预设 id、"custom",或已存的自定义名)。
func (m model) curProvider() string {
	if m.setupProviderIdx >= 0 && m.setupProviderIdx < len(m.setupProviders) {
		return m.setupProviders[m.setupProviderIdx]
	}
	return config.ProviderOptions[0]
}

// setupIsCustomForm 报告第二步该走哪套表单:预设供应商 → 单 api_key 输入框;
// 其余(新建自定义 / 编辑已存的自定义)→ 多字段表单。
func (m model) setupIsCustomForm() bool {
	return !config.IsPresetProvider(m.curProvider())
}

// setupEditingSaved 报告当前选中的是不是「已保存的自定义」分段里的项(即二次修改,而非新建)。
func (m model) setupEditingSaved() bool {
	return m.setupSavedStart > 0 && m.setupProviderIdx >= m.setupSavedStart &&
		m.setupProviderIdx < len(m.setupProviders)
}

// setupProviderRows 渲染第一步的候选列表:预设段用展示名(custom → 其它/Other),
// 已保存段用原始名(它就是 /provider 要敲的字符串),两段之间插一行标题。
func (m model) setupProviderRows() []string {
	rows := make([]string, 0, len(m.setupProviders)+1)
	for i, p := range m.setupProviders {
		if i == m.setupSavedStart {
			rows = append(rows, lipgloss.NewStyle().Foreground(dimColor).Render("  "+T("setup.saved_section")))
		}
		label := p
		if i < m.setupSavedStart {
			label = providerDisplay(p)
		}
		if i == m.setupProviderIdx {
			rows = append(rows, lipgloss.NewStyle().Foreground(highlightColor).Bold(true).Render("  ▸ "+label))
		} else {
			rows = append(rows, lipgloss.NewStyle().Foreground(subtleColor).Render("    "+label))
		}
	}
	return rows
}

// prefillCustomFields 把已存供应商的配置回填进自定义表单,供二次修改。
// name 字段一并填上原名:直接 Enter 就是覆盖同名槽,改掉它则是改名(见 submitSetup)。
// max_tokens / context_window 为 0(未设,走模型默认)时留空,免得把一个凭空的数字固化进配置。
func (m *model) prefillCustomFields(name string) {
	cfg, ok, err := config.LoadProvider(name)
	if err != nil || !ok {
		return
	}
	set := func(i int, v string) {
		if i >= 0 && i < len(m.setupCustomFields) {
			m.setupCustomFields[i].SetValue(v)
		}
	}
	num := func(n int) string {
		if n <= 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	set(fCustomName, name)
	set(fCustomFlashBaseURL, cfg.Flash.BaseURL)
	set(fCustomFlashModel, cfg.Flash.Model)
	set(fCustomFlashAPIKey, cfg.Flash.APIKey)
	set(fCustomFlashMaxTokens, num(cfg.Flash.MaxTokens))
	set(fCustomFlashCtxWindow, num(cfg.Flash.ContextWindow))
	set(fCustomProBaseURL, cfg.Pro.BaseURL)
	set(fCustomProModel, cfg.Pro.Model)
	set(fCustomProAPIKey, cfg.Pro.APIKey)
	set(fCustomProMaxTokens, num(cfg.Pro.MaxTokens))
	set(fCustomProCtxWindow, num(cfg.Pro.ContextWindow))
}

// isCustomCtxField 判断自定义表单字段是否为上下文窗口档位选择器。
func isCustomCtxField(idx int) bool {
	return idx == fCustomFlashCtxWindow || idx == fCustomProCtxWindow
}

// isCustomModelField 判断自定义表单字段是否为支持手动输入与自动拉取的模型名字段。
func isCustomModelField(idx int) bool {
	return idx == fCustomFlashModel || idx == fCustomProModel
}

// setupModelsFetchedMsg 是异步拉取 /models 完成后的回执消息。
type setupModelsFetchedMsg struct {
	gen      int
	fieldIdx int
	cacheKey string
	host     string
	models   []string
	err      error
}

const setupModelPickerMaxVisible = 10

// resolveSetupModelEndpoint 解析指定 model 字段对应的 base_url 与 api_key（Pro 留空自动继承 Flash）。
func (m model) resolveSetupModelEndpoint(fieldIdx int) (baseURL, apiKey, host string) {
	read := func(i int) string {
		if i >= 0 && i < len(m.setupCustomFields) {
			return strings.TrimSpace(m.setupCustomFields[i].Value())
		}
		return ""
	}
	if fieldIdx == fCustomProModel {
		baseURL = read(fCustomProBaseURL)
		apiKey = read(fCustomProAPIKey)
	}
	if baseURL == "" {
		baseURL = read(fCustomFlashBaseURL)
	}
	if apiKey == "" {
		apiKey = read(fCustomFlashAPIKey)
	}
	host = baseURL
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		host = u.Host
	}
	return baseURL, apiKey, host
}

// triggerSetupModelFetch 触发自定义表单 model 字段的模型列表拉取：
// 命中 modal 会话级缓存且非强制刷新时立即展开选择器；否则发起异步 HTTP /models 请求。
func (m *model) triggerSetupModelFetch(fieldIdx int, forceRefresh bool) tea.Cmd {
	baseURL, apiKey, host := m.resolveSetupModelEndpoint(fieldIdx)
	if baseURL == "" {
		m.setupErr = T("setup.models.need_url")
		return nil
	}
	cacheKey := baseURL + "\x00" + apiKey
	if !forceRefresh && m.setupModelCache != nil {
		if cached, ok := m.setupModelCache[cacheKey]; ok && len(cached) > 0 {
			m.setupErr = ""
			m.openSetupModelPicker(fieldIdx, host, cached)
			return nil
		}
	}
	m.setupErr = ""
	m.setupModelFetching = true
	m.setupModelPickerHost = host
	m.setupModelFetchGen++
	gen := m.setupModelFetchGen
	return func() tea.Msg {
		models, err := config.FetchModels(context.Background(), baseURL, apiKey)
		return setupModelsFetchedMsg{
			gen:      gen,
			fieldIdx: fieldIdx,
			cacheKey: cacheKey,
			host:     host,
			models:   models,
			err:      err,
		}
	}
}

// handleSetupModelsFetched 处理异步拉取结果：校验代数后写缓存并打开选择器，失败则展示清晰提示。
func (m *model) handleSetupModelsFetched(msg setupModelsFetchedMsg) {
	if msg.gen != m.setupModelFetchGen || !m.showSetup || m.setupStep != 1 {
		return
	}
	m.setupModelFetching = false
	if msg.err != nil {
		if errors.Is(msg.err, config.ErrModelsAuthRequired) {
			m.setupErr = T("setup.models.err_auth")
		} else {
			m.setupErr = fmt.Sprintf(T("setup.models.err_fetch"), msg.err)
		}
		return
	}
	if m.setupModelCache == nil {
		m.setupModelCache = make(map[string][]string)
	}
	m.setupModelCache[msg.cacheKey] = msg.models
	m.setupErr = ""
	m.openSetupModelPicker(msg.fieldIdx, msg.host, msg.models)
}

// openSetupModelPicker 打开可筛选的模型选择子视图，若当前输入框已有值则自动定位到同名项。
func (m *model) openSetupModelPicker(fieldIdx int, host string, models []string) {
	m.setupModelPickerOpen = true
	m.setupModelPickerField = fieldIdx
	m.setupModelPickerHost = host
	m.setupModelPickerList = models
	m.setupModelPickerIdx = 0

	f := textinput.New()
	f.Prompt = ""
	f.Placeholder = T("setup.models.filter_placeholder")
	f.CharLimit = 128
	f.SetWidth(34)
	f.Focus()
	m.setupModelFilter = f

	for i := range m.setupCustomFields {
		m.setupCustomFields[i].Blur()
	}

	if fieldIdx >= 0 && fieldIdx < len(m.setupCustomFields) {
		cur := strings.TrimSpace(m.setupCustomFields[fieldIdx].Value())
		for i, id := range models {
			if id == cur {
				m.setupModelPickerIdx = i
				break
			}
		}
	}
}

// closeSetupModelPicker 关闭模型选择器并把焦点还原到原 model 输入框。
func (m *model) closeSetupModelPicker() {
	m.setupModelPickerOpen = false
	m.setupModelFilter.Blur()
	m.setupModelFetchFocus = false
	m.focusCustomField(m.setupModelPickerField)
}

// resetSetupModelFetchState 清理拉取与选择器瞬态（退回上一步、关闭或提交时调用）。
func (m *model) resetSetupModelFetchState() {
	m.setupModelFetchFocus = false
	m.setupModelPickerOpen = false
	m.setupModelFetching = false
	m.setupModelFetchGen++
	m.setupModelFilter.Blur()
}

// filteredSetupModels 按筛选输入框中的空格分词（大小写不敏感）过滤拉取到的模型列表。
func (m model) filteredSetupModels() []string {
	q := strings.TrimSpace(strings.ToLower(m.setupModelFilter.Value()))
	if q == "" {
		return m.setupModelPickerList
	}
	tokens := strings.Fields(q)
	out := make([]string, 0, len(m.setupModelPickerList))
	for _, id := range m.setupModelPickerList {
		low := strings.ToLower(id)
		matched := true
		for _, tok := range tokens {
			if !strings.Contains(low, tok) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, id)
		}
	}
	return out
}

// applySelectedSetupModel 将当前高亮模型写入对应自定义字段并关闭选择器。
func (m *model) applySelectedSetupModel() {
	filtered := m.filteredSetupModels()
	if len(filtered) == 0 {
		return
	}
	idx := m.setupModelPickerIdx
	if idx < 0 {
		idx = 0
	}
	if idx >= len(filtered) {
		idx = len(filtered) - 1
	}
	chosen := filtered[idx]
	if m.setupModelPickerField >= 0 && m.setupModelPickerField < len(m.setupCustomFields) {
		m.setupCustomFields[m.setupModelPickerField].SetValue(chosen)
		m.setupCustomFields[m.setupModelPickerField].CursorEnd()
	}
	m.setupErr = ""
	m.closeSetupModelPicker()
}

// handleSetupModelPickerKey 处理模型选择器内的导航、筛选、刷新与选中按键。
func (m *model) handleSetupModelPickerKey(msg tea.KeyPressMsg) tea.Cmd {
	filtered := m.filteredSetupModels()
	n := len(filtered)
	switch msg.String() {
	case "up", "ctrl+p":
		if n > 0 && m.setupModelPickerIdx > 0 {
			m.setupModelPickerIdx--
		}
		return nil
	case "down", "ctrl+n":
		if n > 0 && m.setupModelPickerIdx < n-1 {
			m.setupModelPickerIdx++
		}
		return nil
	case "pgup", "pageup":
		if n > 0 {
			m.setupModelPickerIdx -= setupModelPickerMaxVisible
			if m.setupModelPickerIdx < 0 {
				m.setupModelPickerIdx = 0
			}
		}
		return nil
	case "pgdown", "pagedown":
		if n > 0 {
			m.setupModelPickerIdx += setupModelPickerMaxVisible
			if m.setupModelPickerIdx >= n {
				m.setupModelPickerIdx = n - 1
			}
		}
		return nil
	case "enter":
		m.applySelectedSetupModel()
		return nil
	case "ctrl+r", "f5":
		m.setupModelPickerOpen = false
		return m.triggerSetupModelFetch(m.setupModelPickerField, true)
	}
	prev := m.setupModelFilter.Value()
	var c tea.Cmd
	m.setupModelFilter, c = m.setupModelFilter.Update(msg)
	if m.setupModelFilter.Value() != prev {
		m.setupModelPickerIdx = 0
	}
	return c
}

// setupModelPickerBlock 渲染可筛选的端点模型列表子视图。
func (m model) setupModelPickerBlock() string {
	roleLabel := "Flash"
	if m.setupModelPickerField == fCustomProModel {
		roleLabel = "Pro"
	}
	title := lipgloss.NewStyle().Bold(true).Foreground(strongFgColor).Render(
		fmt.Sprintf(T("setup.models.picker_title"), roleLabel)) +
		lipgloss.NewStyle().Foreground(dimColor).Render(
			"  ("+fmt.Sprintf(T("setup.models.picker_count"), m.setupModelPickerHost, len(m.setupModelPickerList))+")")

	filtered := m.filteredSetupModels()
	filterView := m.setupModelFilter.View()
	if w := lineDisplayWidth(filterView); w > 34 {
		filterView = ansi.Cut(filterView, 0, 34)
	} else if w < 34 {
		filterView += strings.Repeat(" ", 34-w)
	}
	filterLine := lipgloss.NewStyle().Foreground(dimColor).Render(T("setup.models.filter_label")) + " " +
		lipgloss.NewStyle().Foreground(highlightColor).Render("[ ") +
		filterView +
		lipgloss.NewStyle().Foreground(highlightColor).Render(" ]") +
		lipgloss.NewStyle().Foreground(dimColor).Render("  "+fmt.Sprintf(T("setup.models.match_count"), len(filtered), len(m.setupModelPickerList)))

	var rows []string
	if len(filtered) == 0 {
		rows = append(rows, lipgloss.NewStyle().Foreground(dimColor).Render("  "+T("setup.models.no_match")))
	} else {
		idx := m.setupModelPickerIdx
		if idx < 0 {
			idx = 0
		}
		if idx >= len(filtered) {
			idx = len(filtered) - 1
		}
		start := 0
		if len(filtered) > setupModelPickerMaxVisible {
			start = idx - setupModelPickerMaxVisible/2
			if start < 0 {
				start = 0
			}
			if maxStart := len(filtered) - setupModelPickerMaxVisible; start > maxStart {
				start = maxStart
			}
		}
		end := start + setupModelPickerMaxVisible
		if end > len(filtered) {
			end = len(filtered)
		}
		const rowW = 62
		for i := start; i < end; i++ {
			marker := "  "
			if i == idx {
				marker = "▸ "
			}
			line := marker + filtered[i]
			if cur := ansi.StringWidth(line); cur > rowW {
				line = ansi.Truncate(line, rowW, "…")
			} else if cur < rowW {
				line += strings.Repeat(" ", rowW-cur)
			}
			rows = append(rows, modalOptionStyle(i == idx, false).Render(line))
		}
		if len(filtered) > setupModelPickerMaxVisible {
			scrollHint := fmt.Sprintf("  %d/%d", idx+1, len(filtered))
			rows = append(rows, lipgloss.NewStyle().Foreground(subtleColor).Render(scrollHint))
		}
	}

	parts := []string{
		title,
		"",
		filterLine,
		"",
		strings.Join(rows, "\n"),
		"",
		lipgloss.NewStyle().Foreground(dimColor).Render(T("setup.models.picker_footer")),
	}
	return wrapModal(lipgloss.JoinVertical(lipgloss.Left, parts...), 72, m.width)
}

// effectiveCustomCtxTokens 返回自定义表单指定上下文窗口字段当前的生效 token 数
// （Pro 留空时继承 Flash，Flash 留空时取默认 128K）。
func (m model) effectiveCustomCtxTokens(idx int) int {
	read := func(i int) string {
		if i >= 0 && i < len(m.setupCustomFields) {
			return strings.TrimSpace(m.setupCustomFields[i].Value())
		}
		return ""
	}
	flashTok := config.ParseContextWindow(read(fCustomFlashCtxWindow), config.CustomDefaultContextWindow)
	if idx == fCustomFlashCtxWindow {
		return flashTok
	}
	return config.ParseContextWindow(read(fCustomProCtxWindow), flashTok)
}

// setCustomCtxPreset 将自定义表单的上下文窗口字段设为指定档位（0..len-1 对应 128K..1M）。
func (m *model) setCustomCtxPreset(fieldIdx, presetIdx int) {
	if !isCustomCtxField(fieldIdx) || fieldIdx >= len(m.setupCustomFields) {
		return
	}
	if presetIdx < 0 {
		presetIdx = 0
	}
	if presetIdx >= len(config.ContextWindowPresets) {
		presetIdx = len(config.ContextWindowPresets) - 1
	}
	m.setupCustomFields[fieldIdx].SetValue(strconv.Itoa(config.ContextWindowPresets[presetIdx].Tokens))
}

// handleCustomCtxKey 处理自定义表单上下文窗口选择器上的按键（←/→ 调节、Space 循环、1-4 直选）。
func (m *model) handleCustomCtxKey(fieldIdx int, key string) {
	curIdx := config.NearestContextWindowPresetIdx(m.effectiveCustomCtxTokens(fieldIdx))
	n := len(config.ContextWindowPresets)
	switch key {
	case "left", "h":
		if curIdx > 0 {
			m.setCustomCtxPreset(fieldIdx, curIdx-1)
		} else {
			m.setCustomCtxPreset(fieldIdx, 0)
		}
	case "right", "l":
		if curIdx < n-1 {
			m.setCustomCtxPreset(fieldIdx, curIdx+1)
		} else {
			m.setCustomCtxPreset(fieldIdx, n-1)
		}
	case " ", "space":
		m.setCustomCtxPreset(fieldIdx, (curIdx+1)%n)
	case "1", "2", "3", "4":
		idx := int(key[0] - '1')
		if idx >= 0 && idx < n {
			m.setCustomCtxPreset(fieldIdx, idx)
		}
	}
}

// focusPresetField 在预设供应商第二步的 API key (0) 与 context_window (1) 间切换焦点。
func (m *model) focusPresetField(idx int) {
	idx = (idx%2 + 2) % 2
	m.setupPresetFieldIdx = idx
	if idx == 0 {
		m.setupInput.Focus()
	} else {
		m.setupInput.Blur()
	}
}

// handlePresetCtxKey 处理预设供应商上下文窗口选择器上的按键（←/→ 调节、Space 循环、1-4 直选）。
func (m *model) handlePresetCtxKey(key string) {
	n := len(config.ContextWindowPresets)
	if m.setupPresetCtxIdx < 0 || m.setupPresetCtxIdx >= n {
		m.setupPresetCtxIdx = n - 1
	}
	switch key {
	case "left", "h":
		if m.setupPresetCtxIdx > 0 {
			m.setupPresetCtxIdx--
		}
	case "right", "l":
		if m.setupPresetCtxIdx < n-1 {
			m.setupPresetCtxIdx++
		}
	case " ", "space":
		m.setupPresetCtxIdx = (m.setupPresetCtxIdx + 1) % n
	case "1", "2", "3", "4":
		idx := int(key[0] - '1')
		if idx >= 0 && idx < n {
			m.setupPresetCtxIdx = idx
		}
	}
}

// renderCtxWindowSelector 渲染 128K | 256K | 512K | 1M 分段档位选择条。
// 若历史配置中存在非标准档位（例如老配置 64K），在用户未手动调档前温和展示当前值。
func renderCtxWindowSelector(tokens int, focused bool) string {
	activeIdx := -1
	for i, p := range config.ContextWindowPresets {
		if tokens == p.Tokens {
			activeIdx = i
			break
		}
	}

	bracketSt := lipgloss.NewStyle().Foreground(dimColor)
	if focused {
		bracketSt = lipgloss.NewStyle().Foreground(highlightColor)
	}
	sep := lipgloss.NewStyle().Foreground(borderColor).Render("│")

	pills := make([]string, len(config.ContextWindowPresets))
	for i, p := range config.ContextWindowPresets {
		selected := i == activeIdx
		switch {
		case selected && focused:
			pills[i] = lipgloss.NewStyle().Foreground(highlightColor).Background(selBgColor).Bold(true).
				Render(" ▸" + p.Label + " ")
		case selected:
			pills[i] = lipgloss.NewStyle().Foreground(strongFgColor).Bold(true).
				Render("  " + p.Label + " ")
		default:
			pills[i] = lipgloss.NewStyle().Foreground(dimColor).
				Render("  " + p.Label + " ")
		}
	}

	bar := bracketSt.Render("[") + strings.Join(pills, sep) + bracketSt.Render("]")
	if activeIdx < 0 && tokens > 0 {
		bar += lipgloss.NewStyle().Foreground(dimColor).Render(" (" + config.FormatContextWindowLabel(tokens) + ")")
	} else if focused {
		bar += lipgloss.NewStyle().Foreground(dimColor).Render(" ←/→")
	}
	return bar
}

// enterSetupStep2 从第一步进入第二步:按选中项准备对应的输入控件。
// 选中「已保存的自定义」→ 预填该存档;选中「其它(自定义)」→ 空表单新建;预设 → 清空的 api_key 输入框。
func (m *model) enterSetupStep2() {
	m.setupStep = 1
	m.setupErr = ""
	m.resetSetupModelFetchState()
	if m.setupIsCustomForm() {
		m.setupCustomFields = newSetupCustomFields()
		m.setupFieldIdx = 0
		if m.setupEditingSaved() {
			m.prefillCustomFields(m.curProvider())
		}
		return
	}
	m.setupInput.SetValue("")
	m.setupInput.Focus()
	m.setupPresetFieldIdx = 0
	defCfg := config.DefaultFor(m.curProvider(), "")
	m.setupPresetCtxIdx = config.NearestContextWindowPresetIdx(defCfg.Flash.ContextWindow)
}

// setupModalBlock 只渲染 modal 本身(不放置),供 overlay 使用。
// 两步:setupStep==0 选供应商;==1 填配置(预设供应商单填 api_key,custom 填 10 字段表单)。
func (m model) setupModalBlock() string {
	if m.setupModelPickerOpen {
		return m.setupModelPickerBlock()
	}
	// 标题 + 括号写明保存路径(去掉所有说明性提示文字)。
	savePath := "~/.axoncode/model.yaml"
	if p, err := config.Path(); err == nil {
		savePath = abbreviatePath(p, 48)
	}
	title := lipgloss.NewStyle().Bold(true).Foreground(strongFgColor).Render(T("setup.title")) +
		lipgloss.NewStyle().Foreground(dimColor).Render("  ("+fmt.Sprintf(T("setup.save_path_hint"), savePath)+")")

	var body, footer string
	if m.setupStep == 0 {
		// 供应商竖排,选中项行首高亮标记。
		providerLabel := lipgloss.NewStyle().Foreground(dimColor).Render(T("setup.provider_label"))
		body = providerLabel + "\n" + strings.Join(m.setupProviderRows(), "\n")
		footer = T("setup.footer.step_provider")
		if m.setupEditingSaved() {
			footer += T("setup.footer.delete_hint") // 只有停在已保存的自定义上才提删除
		}
	} else {
		provName := lipgloss.NewStyle().Foreground(subtleColor).Render(T("setup.cur_provider") + " " + providerDisplay(m.curProvider()))
		if m.setupEditingSaved() {
			provName += lipgloss.NewStyle().Foreground(dimColor).Render("  " + T("setup.editing_hint"))
		}
		if m.setupIsCustomForm() {
			body = provName + "\n\n" + m.setupCustomFormBlock()
			switch {
			case isCustomModelField(m.setupFieldIdx):
				footer = T("setup.footer.step_custom_model")
			case isCustomCtxField(m.setupFieldIdx):
				footer = T("setup.footer.step_custom_ctx")
			default:
				footer = T("setup.footer.step_custom")
			}
		} else {
			keyFocus := m.setupPresetFieldIdx == 0
			ctxFocus := m.setupPresetFieldIdx == 1
			keyMark, ctxMark := "  ", "  "
			keyLblSt := lipgloss.NewStyle().Foreground(dimColor)
			ctxLblSt := lipgloss.NewStyle().Foreground(dimColor)
			if keyFocus {
				keyMark = lipgloss.NewStyle().Foreground(highlightColor).Render("▸ ")
				keyLblSt = lipgloss.NewStyle().Foreground(highlightColor).Bold(true)
			} else if ctxFocus {
				ctxMark = lipgloss.NewStyle().Foreground(highlightColor).Render("▸ ")
				ctxLblSt = lipgloss.NewStyle().Foreground(highlightColor).Bold(true)
			}
			presetTok := config.ContextWindowPresets[len(config.ContextWindowPresets)-1].Tokens
			if m.setupPresetCtxIdx >= 0 && m.setupPresetCtxIdx < len(config.ContextWindowPresets) {
				presetTok = config.ContextWindowPresets[m.setupPresetCtxIdx].Tokens
			}
			body = provName + "\n\n" +
				keyMark + keyLblSt.Render(T("setup.input_label")) + "\n  " + m.setupInput.View() + "\n\n" +
				ctxMark + ctxLblSt.Render(T("setup.ctx_window_label")) + "  " + renderCtxWindowSelector(presetTok, ctxFocus)
			footer = T("setup.footer.step_preset")
		}
	}

	parts := []string{title, "", body}
	if m.setupModelFetching {
		parts = append(parts, "", lipgloss.NewStyle().Foreground(accentColor).Render(
			fmt.Sprintf(T("setup.models.fetching"), m.setupModelPickerHost)))
	}
	if m.setupErr != "" {
		parts = append(parts, "", lipgloss.NewStyle().Foreground(errColor).Render("✗ "+m.setupErr))
	}
	if m.setupDeleteConfirm != "" {
		parts = append(parts, "", lipgloss.NewStyle().Foreground(warnColor).
			Render(fmt.Sprintf(T("setup.delete_confirm"), m.setupDeleteConfirm)))
	}
	parts = append(parts, "", lipgloss.NewStyle().Foreground(dimColor).Render(footer))

	content := lipgloss.JoinVertical(lipgloss.Left, parts...)

	// 整框 72(含边框+内边距);内容区 = 72-2-4 = 66,容得下自定义表单每行(标签+方括号输入框)不换行。
	return wrapModal(content, 72, m.width)
}

// setupCustomFormBlock 渲染「其它」自定义的 10 字段表单:标签右对齐 + 方括号输入框,
// 焦点字段行首 ▸ 并高亮括号,flash/pro 分组。常规表单观感。
func (m model) setupCustomFormBlock() string {
	const labelW = 14
	var b strings.Builder
	lastGroup := ""
	for i, def := range setupCustomFieldDefs {
		if def.group != lastGroup {
			if lastGroup != "" {
				b.WriteString("\n") // 组间空一行
			}
			b.WriteString(lipgloss.NewStyle().Foreground(dimColor).Bold(true).Render(def.group) + "\n")
			lastGroup = def.group
		}
		focused := i == m.setupFieldIdx

		marker := "  "
		labelStyle := lipgloss.NewStyle().Foreground(subtleColor).Width(labelW).Align(lipgloss.Right)
		bracketStyle := lipgloss.NewStyle().Foreground(dimColor)
		if focused {
			marker = lipgloss.NewStyle().Foreground(highlightColor).Render("▸ ")
			labelStyle = labelStyle.Foreground(highlightColor)
			bracketStyle = lipgloss.NewStyle().Foreground(highlightColor)
		}

		if isCustomCtxField(i) {
			field := renderCtxWindowSelector(m.effectiveCustomCtxTokens(i), focused)
			b.WriteString(marker + labelStyle.Render(def.label) + "  " + field + "\n")
			continue
		}

		view := ""
		if i < len(m.setupCustomFields) {
			view = m.setupCustomFields[i].View()
		}
		if isCustomModelField(i) {
			inputFocused := focused && !m.setupModelFetchFocus
			btnFocused := focused && m.setupModelFetchFocus
			inBracketSt := lipgloss.NewStyle().Foreground(dimColor)
			if inputFocused {
				inBracketSt = lipgloss.NewStyle().Foreground(highlightColor)
			}
			btnLabel := T("setup.models.fetch_btn")
			var btn string
			if btnFocused {
				btn = lipgloss.NewStyle().Foreground(highlightColor).Background(selBgColor).Bold(true).
					Render("[▸ " + btnLabel + " ]")
			} else if focused {
				btn = lipgloss.NewStyle().Foreground(accentColor).Bold(true).Render("[ " + btnLabel + " ]")
			} else {
				btn = lipgloss.NewStyle().Foreground(dimColor).Render("[ " + btnLabel + " ]")
			}
			field := inBracketSt.Render("[ ") + view + inBracketSt.Render(" ]") + "  " + btn
			b.WriteString(marker + labelStyle.Render(def.label) + "  " + field + "\n")
			continue
		}
		field := bracketStyle.Render("[ ") + view + bracketStyle.Render(" ]")
		b.WriteString(marker + labelStyle.Render(def.label) + "  " + field + "\n")
	}
	return b.String()
}

// buildCustomConfig 从自定义表单构造 Config,并解出这份配置要存进 provider.yaml 的供应商名。
//
// name 留空 → 回退 "custom"(老行为:不起名字就还是占那一个槽);起了名字则该名字成为
// provider.yaml 的 key,之后 `/provider <名字>` 就能切回来 —— 多份自定义配置各占各的槽,互不覆盖。
// flash 必须填全 base_url/model/api_key;pro 的 base_url/api_key 留空则继承 flash、model 留空则同 flash。
// max_tokens / context_window 留空用通用默认。返回 (cfg, name, "") 成功,(nil, "", errMsg) 失败。
func (m *model) buildCustomConfig() (*config.Config, string, string) {
	v := func(i int) string {
		if i < len(m.setupCustomFields) {
			return strings.TrimSpace(m.setupCustomFields[i].Value())
		}
		return ""
	}
	name := config.NormalizeProviderName(v(fCustomName))
	if !config.ValidProviderName(name) {
		return nil, "", T("setup.error.custom_name")
	}
	if config.IsPresetProvider(name) {
		return nil, "", fmt.Sprintf(T("setup.error.custom_name_reserved"), name)
	}
	flash := config.ModelEntry{
		BaseURL:       v(fCustomFlashBaseURL),
		Model:         v(fCustomFlashModel),
		APIKey:        v(fCustomFlashAPIKey),
		MaxTokens:     atoiOr(v(fCustomFlashMaxTokens), config.CustomDefaultMaxTokens),
		ContextWindow: config.ParseContextWindow(v(fCustomFlashCtxWindow), config.CustomDefaultContextWindow),
	}
	if flash.BaseURL == "" || flash.Model == "" || flash.APIKey == "" {
		return nil, "", T("setup.error.custom_flash")
	}
	pro := config.ModelEntry{
		BaseURL:       v(fCustomProBaseURL),
		Model:         v(fCustomProModel),
		APIKey:        v(fCustomProAPIKey),
		MaxTokens:     atoiOr(v(fCustomProMaxTokens), config.CustomDefaultMaxTokens),
		ContextWindow: config.ParseContextWindow(v(fCustomProCtxWindow), flash.ContextWindow),
	}
	if pro.BaseURL == "" {
		pro.BaseURL = flash.BaseURL
	}
	if pro.APIKey == "" {
		pro.APIKey = flash.APIKey
	}
	if pro.Model == "" {
		pro.Model = flash.Model
	}
	return &config.Config{Flash: flash, Pro: pro}, name, ""
}

// focusCustomField 把焦点移到第 idx 个自定义字段(环绕越界),其余 Blur。
func (m *model) focusCustomField(idx int) {
	n := len(m.setupCustomFields)
	if n == 0 {
		return
	}
	idx = (idx%n + n) % n
	m.setupModelFetchFocus = false
	for i := range m.setupCustomFields {
		m.setupCustomFields[i].Blur()
	}
	if !isCustomCtxField(idx) {
		m.setupCustomFields[idx].Focus()
	}
	m.setupFieldIdx = idx
}

// submitSetup 处理 modal 内 Enter 的提交逻辑:
//   - 校验输入非空
//   - 按选中的供应商用 config.DefaultFor 构造 yaml
//   - 落盘
//   - 重新 Load(保证内存版本和磁盘一致)
//   - 把 model 内的 m.models 替换为新配置
//   - 关闭 modal,把焦点交回主输入框
//
// 失败时设置 setupErr,modal 留着等用户重试。
func (m *model) submitSetup() tea.Cmd {
	provider := m.curProvider()
	// 是否在二次修改某个已存的自定义供应商(决定改名时要不要清掉旧槽)。
	editing := m.setupEditingSaved()

	// 存进 provider.yaml 的名字:预设供应商就是它自己的 id;自定义则取表单里用户起的名字。
	archiveName := provider

	var cfg *config.Config
	if m.setupIsCustomForm() {
		built, name, errMsg := m.buildCustomConfig()
		if errMsg != "" {
			m.setupErr = errMsg
			return nil
		}
		cfg = built
		archiveName = name
	} else {
		val := strings.TrimSpace(m.setupInput.Value())
		if val == "" {
			m.setupErr = T("setup.error.empty")
			return nil
		}
		cfg = config.DefaultFor(provider, val) // 预设供应商:套 modelConfig 默认 + 该 key
		if m.setupPresetCtxIdx >= 0 && m.setupPresetCtxIdx < len(config.ContextWindowPresets) {
			cw := config.ContextWindowPresets[m.setupPresetCtxIdx].Tokens
			cfg.Flash.ContextWindow = cw
			cfg.Pro.ContextWindow = cw
		}
	}
	if err := config.Save(cfg); err != nil {
		m.setupErr = fmt.Sprintf(T("setup.error.save"), err)
		return nil
	}
	// 同步存档到 provider.yaml(按供应商名),供 /provider 快捷切换。存档失败不致命,不挡 /config。
	_ = config.SaveProvider(archiveName, cfg)
	// 二次修改时把 name 改成了别的 → 当改名处理,清掉旧槽,免得留一份同内容的孤儿存档。
	renamedFrom := ""
	if editing && provider != archiveName {
		_ = config.DeleteProvider(provider)
		renamedFrom = provider
	}
	loaded, err := config.Load()
	if err != nil {
		m.setupErr = fmt.Sprintf(T("setup.error.reload"), err)
		return nil
	}
	m.models = agent.ModelConfig{
		Flash: agent.ModelEntry(loaded.Flash),
		Pro:   agent.ModelEntry(loaded.Pro),
	}
	m.activeModelRole = "flash"
	m.activeModelID = m.models.Flash.Model
	if m.activeModelID == "" {
		m.activeModelRole = "pro"
		m.activeModelID = m.models.Pro.Model
	}
	// 模型换了:视觉能力可能变,重置 —— 先用新模型的缓存值垫初值,下面返回探测命令立刻重探。
	m.visionByModel = loadVisionCaps(m.models)
	// 窗口也可能变了:单次 Write 上限随窗口自适应,重算注入(见 agent.WriteContentLimitFor)。
	tools.SetWriteContentLimit(agent.WriteContentLimitFor(m.models))
	// 重置 modal 状态
	m.showSetup = false
	m.setupRequired = false
	m.setupErr = ""
	m.setupStep = 0
	m.resetSetupModelFetchState()
	m.setupModelCache = nil
	m.setupCustomFields = nil
	m.setupFieldIdx = 0
	m.setupInput.Reset()
	m.setupInput.Blur()
	m.input.Focus()
	m.refreshSetupProviders() // 新建/改名的槽下次打开 /config 就在列表里
	m.invalidateBanner()

	path, _ := config.Path()
	// 反斜杠转义已在 renderMarkdown 渲染层统一处理(见 backslashSentinel),这里不必再包反引号。
	m.appendChat("System", T("setup.saved_to")+path)
	// 告诉用户这份配置存成了哪个供应商名 —— 否则自定义命名后没人知道 /provider 该敲什么。
	m.appendChat("System", fmt.Sprintf(T("setup.archived_as"), archiveName, archiveName))
	if renamedFrom != "" {
		m.appendChat("System", fmt.Sprintf(T("setup.renamed_from"), renamedFrom, archiveName))
	}
	// 对新配置的模型重探视觉能力(结果经 visionCapMsg 回灌当前会话 + 覆盖缓存)。
	// 余额也重探:换了供应商/Key,旧值已无意义,先清空待新值回灌。
	m.balance = ""
	cmds := visionProbeCmds(m.models)
	if cmd := balanceProbeCmd(m.models); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

// openSetupModal 给 /config 命令用:把当前面板切到 modal(从选供应商那步开始),允许 Esc 取消。
func (m *model) openSetupModal() {
	m.refreshSetupProviders() // 每次打开都重读 provider.yaml,已存的自定义名才是最新的
	m.showSetup = true
	m.setupRequired = false
	m.setupErr = ""
	m.setupDeleteConfirm = ""
	m.setupStep = 0
	m.setupFieldIdx = 0
	m.resetSetupModelFetchState()
	m.setupModelCache = nil
	m.setupCustomFields = nil
	m.setupInput.SetValue("")
	m.setupInput.Blur()
	m.input.Blur()
}

// handleProviderCommand 分发 /provider(弹选择器)与 /provider <名字>(直切)。
// 供应商名来自 provider.yaml(已 /config 过的才在);没有任何存档则提示先 /config。
func (m *model) handleProviderCommand(input string) tea.Cmd {
	names, err := config.ProviderNames()
	if err != nil {
		m.appendChat("System", fmt.Sprintf(T("provider.error.load"), err))
		return nil
	}
	if len(names) == 0 {
		m.appendChat("System", T("provider.empty"))
		return nil
	}
	// /provider <名字> → 直切。走和存档时同一套规范化(去空白 + 转小写),免得大小写敲错就查无此名。
	if fields := strings.Fields(strings.TrimSpace(input)); len(fields) >= 2 {
		return m.applyProvider(config.NormalizeProviderName(fields[1]))
	}
	// 裸 /provider → 弹选择器,光标默认停在与当前 model.yaml 匹配的供应商上(匹配不到停 0)。
	m.providerNames = names
	m.providerModalIdx = 0
	for i, n := range names {
		if cfg, ok, _ := config.LoadProvider(n); ok &&
			cfg.Flash.Model == m.models.Flash.Model && cfg.Pro.Model == m.models.Pro.Model {
			m.providerModalIdx = i
			break
		}
	}
	m.showProviderModal = true
	return nil
}

// applyProvider 把 provider.yaml 中指定供应商的 flash/pro 写回 model.yaml 并热切换:
// 重载、刷新 m.models、重探视觉。返回视觉探测命令。逻辑与 submitSetup 的模型更新段一致。
func (m *model) applyProvider(name string) tea.Cmd {
	cfg, ok, err := config.LoadProvider(name)
	if err != nil {
		m.appendChat("System", fmt.Sprintf(T("provider.error.load"), err))
		return nil
	}
	if !ok {
		m.appendChat("System", fmt.Sprintf(T("provider.unknown"), name))
		return nil
	}
	if err := config.Save(cfg); err != nil {
		m.appendChat("System", fmt.Sprintf(T("provider.error.save"), err))
		return nil
	}
	loaded, err := config.Load()
	if err != nil {
		m.appendChat("System", fmt.Sprintf(T("provider.error.save"), err))
		return nil
	}
	m.models = agent.ModelConfig{
		Flash: agent.ModelEntry(loaded.Flash),
		Pro:   agent.ModelEntry(loaded.Pro),
	}
	m.activeModelRole = "flash"
	m.activeModelID = m.models.Flash.Model
	if m.activeModelID == "" {
		m.activeModelRole = "pro"
		m.activeModelID = m.models.Pro.Model
	}
	// 换了供应商 → 视觉能力可能变,先用缓存垫初值,再返回探测命令重探。
	m.visionByModel = loadVisionCaps(m.models)
	// 窗口也可能变了:单次 Write 上限随窗口自适应,重算注入(见 agent.WriteContentLimitFor)。
	tools.SetWriteContentLimit(agent.WriteContentLimitFor(m.models))
	m.invalidateBanner()
	m.appendChat("System", fmt.Sprintf(T("provider.switched"), name, m.models.Flash.Model, m.models.Pro.Model))
	m.refreshViewport()
	// /provider 切供应商后同步 Web 面板模型名(Hub 快照的 Models 只在启动时设过一次,
	// 不广播的话浏览器右栏仍显示旧模型)。
	if m.hub != nil {
		m.hub.SetModels(m.models.Flash.Model, m.models.Pro.Model, m.activeModelRole)
	}
	// 换供应商 → 余额变了,先清空待重探回灌。
	m.balance = ""
	cmds := visionProbeCmds(m.models)
	if cmd := balanceProbeCmd(m.models); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}
