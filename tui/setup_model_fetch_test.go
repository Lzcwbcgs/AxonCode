package tui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"axoncode/config"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func openCustomSetupForTest(w, h int) model {
	m := initModel()
	wm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = wm.(model)
	m.refreshSetupProviders()
	for i, p := range m.setupProviders {
		if p == config.ProviderCustom && i < m.setupSavedStart {
			m.setupProviderIdx = i
			break
		}
	}
	m.showSetup = true
	m.enterSetupStep2()
	return m
}

// TestSetupModelFetchAndPickerFlow 端到端验证 CC-Switch 风格模型配置：
//   - 手动直接填写模型名照常生效
//   - 在 model 行按 → 切到「获取模型」按钮再按 Enter（或直接按 Ctrl+F）自动拉取 base_url/models
//   - 模型选择器支持关键字筛选、↑/↓ 选型、Enter 回填，且 Pro 留空时自动复用 Flash 的 URL/Key 与缓存
//   - Ctrl+R 强制刷新、Esc 仅关选择器回到表单
func TestSetupModelFetchAndPickerFlow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-cc" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"anthropic/claude-sonnet-4"},
			{"id":"deepseek/deepseek-chat"},
			{"id":"deepseek/deepseek-reasoner"},
			{"id":"openai/gpt-4o-mini"}
		]}`))
	}))
	defer srv.Close()

	m := openCustomSetupForTest(100, 34)
	m.setupCustomFields[fCustomFlashBaseURL].SetValue(srv.URL + "/v1")
	m.setupCustomFields[fCustomFlashAPIKey].SetValue("sk-cc")

	// 1. 切到 Flash model 字段：空框直接按 → 焦点移到「获取模型」按钮
	m.focusCustomField(fCustomFlashModel)
	mm, _ := m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyRight}))
	m = mm.(model)
	if !m.setupModelFetchFocus {
		t.Fatal("pressing → at end of model input should focus the Fetch Models button")
	}

	// 在按钮上直接打字应自动退回手动输入框，不阻塞手写模型名
	mm, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: 'x', Text: "x"}))
	m = mm.(model)
	if m.setupModelFetchFocus || m.setupCustomFields[fCustomFlashModel].Value() != "x" {
		t.Fatalf("typing on fetch button should switch back to manual input: focus=%v val=%q",
			m.setupModelFetchFocus, m.setupCustomFields[fCustomFlashModel].Value())
	}
	m.setupCustomFields[fCustomFlashModel].SetValue("")

	// 目视日志：检查表单中「获取模型」按钮与「128K|256K|512K|1M」选择条排版
	t.Logf("\n=== Custom Setup Form ===\n%s\n=== End ===\n", ansi.Strip(m.setupModalBlock()))

	// 2. 按 Ctrl+F 触发异步拉取
	mm, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'f', Mod: tea.ModCtrl}))
	m = mm.(model)
	if !m.setupModelFetching || cmd == nil {
		t.Fatalf("expected async fetch command on Ctrl+F: fetching=%v cmd=%v", m.setupModelFetching, cmd != nil)
	}
	// 执行异步 cmd 并把回执送回 Update
	msg := cmd()
	mm, _ = m.Update(msg)
	m = mm.(model)
	if !m.setupModelPickerOpen || len(m.setupModelPickerList) != 4 {
		t.Fatalf("picker should open with 4 models: open=%v count=%d err=%q",
			m.setupModelPickerOpen, len(m.setupModelPickerList), m.setupErr)
	}
	pickerBlock := m.setupModalBlock()
	t.Logf("\n=== Model Picker Modal ===\n%s\n=== End ===\n", ansi.Strip(pickerBlock))
	for i, ln := range strings.Split(pickerBlock, "\n") {
		if w := lineDisplayWidth(ln); w != 72 {
			t.Errorf("picker line %d width = %d, want 72: %q (raw=%q)", i, w, ansi.Strip(ln), ln)
		}
	}

	// 3. 输入关键字 "deepseek" 筛选，再按 ↓ 选第 2 项 deepseek-reasoner，Enter 回填
	m.setupModelFilter.SetValue("deepseek")
	m.setupModelPickerIdx = 0
	mm, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	m = mm.(model)
	mm, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = mm.(model)

	if m.setupModelPickerOpen {
		t.Fatal("picker should close after Enter selection")
	}
	if got := m.setupCustomFields[fCustomFlashModel].Value(); got != "deepseek/deepseek-reasoner" {
		t.Fatalf("Flash model = %q, want deepseek/deepseek-reasoner", got)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP fetch so far, got %d", hits.Load())
	}

	// 4. 切到 Pro model 字段（Pro URL/Key 留空 → 自动继承 Flash）按 Ctrl+F 命中缓存（0 次额外请求）
	m.focusCustomField(fCustomProModel)
	mm, cmd = m.Update(tea.KeyPressMsg(tea.Key{Code: 'f', Mod: tea.ModCtrl}))
	m = mm.(model)
	if cmd != nil || !m.setupModelPickerOpen {
		t.Fatalf("Pro model fetch should reuse cached list immediately: cmd=%v open=%v", cmd != nil, m.setupModelPickerOpen)
	}
	if hits.Load() != 1 {
		t.Fatalf("cache hit should not send extra HTTP request: hits=%d", hits.Load())
	}

	// 5. 选择器内按 Ctrl+R 强制刷新（触发第 2 次 HTTP 请求）
	mm, cmd = m.Update(tea.KeyPressMsg(tea.Key{Code: 'r', Mod: tea.ModCtrl}))
	m = mm.(model)
	if cmd == nil {
		t.Fatal("Ctrl+R in picker should force refresh")
	}
	mm, _ = m.Update(cmd())
	m = mm.(model)
	if hits.Load() != 2 || !m.setupModelPickerOpen {
		t.Fatalf("expected 2nd HTTP fetch and reopened picker: hits=%d open=%v", hits.Load(), m.setupModelPickerOpen)
	}

	// 6. 选择器内按 Esc 仅关选择器、保留表单，不退出 step 2
	mm, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEsc}))
	m = mm.(model)
	if m.setupModelPickerOpen || m.setupStep != 1 || !m.showSetup {
		t.Fatalf("Esc in picker should return to custom form step 2: open=%v step=%d show=%v",
			m.setupModelPickerOpen, m.setupStep, m.showSetup)
	}
}

// TestSetupModelFetchErrorPaths 验证缺少 base_url 与 401 鉴权失败给出友好提示。
func TestSetupModelFetchErrorPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	m := openCustomSetupForTest(100, 30)
	m.focusCustomField(fCustomFlashModel)

	// 没填 base_url 直接拉取 → 提示先填 base_url
	cmd := m.triggerSetupModelFetch(fCustomFlashModel, false)
	if cmd != nil || m.setupErr != T("setup.models.need_url") {
		t.Fatalf("empty base_url should set need_url error, got cmd=%v err=%q", cmd != nil, m.setupErr)
	}

	// 401 鉴权失败 → 给出清晰的 api_key 提示
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv401.Close()

	m.setupCustomFields[fCustomFlashBaseURL].SetValue(srv401.URL + "/v1")
	cmd = m.triggerSetupModelFetch(fCustomFlashModel, false)
	if cmd == nil {
		t.Fatal("expected fetch cmd")
	}
	m.handleSetupModelsFetched(cmd().(setupModelsFetchedMsg))
	if m.setupErr != T("setup.models.err_auth") {
		t.Fatalf("401 should map to err_auth, got %q", m.setupErr)
	}
}
