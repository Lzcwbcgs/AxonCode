package config

import "testing"

// DefaultFor 按供应商给出正确的 base_url / 模型 / max_tokens。
// 关键回归:base_url 只到域名(agent 再追加 /chat/completions),mimo 的 max_tokens=131072;
// 四家预设的 model id 必须是现役的 —— 旧 id(mimo-v2.5 / kimi-k2.5 / qwen3.7-max)已被厂商下线。
func TestDefaultForProviders(t *testing.T) {
	cases := []struct {
		provider    string
		wantBaseURL string
		wantFlash   string
		wantPro     string
		wantMaxTok  int
		wantCtxWin  int
	}{
		{"deepseek", "https://api.deepseek.com", "deepseek-flash", "deepseek-v4-pro", 393216, 1_048_576},
		{"mimo", "https://api.xiaomimimo.com/v1", "mimo-v2.6-flash", "mimo-v2.6-pro", 131072, 1_048_576},
		{"kimi", "https://api.moonshot.cn/v1", "kimi-k3", "kimi-k3.1-pro", 0, 1_048_576},
		{"qwen", "https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen3.8-flash", "qwen4-max", 0, 1_048_576},
		{"unknown-provider", "https://api.deepseek.com", "deepseek-flash", "deepseek-v4-pro", 393216, 1_048_576}, // 回退 deepseek
	}
	for _, c := range cases {
		cfg := DefaultFor(c.provider, "sk-test")
		if cfg.Flash.BaseURL != c.wantBaseURL || cfg.Pro.BaseURL != c.wantBaseURL {
			t.Errorf("%s base_url = %q/%q, want %q", c.provider, cfg.Flash.BaseURL, cfg.Pro.BaseURL, c.wantBaseURL)
		}
		if cfg.Flash.Model != c.wantFlash || cfg.Pro.Model != c.wantPro {
			t.Errorf("%s models = %q/%q, want %q/%q", c.provider, cfg.Flash.Model, cfg.Pro.Model, c.wantFlash, c.wantPro)
		}
		if cfg.Flash.MaxTokens != c.wantMaxTok || cfg.Pro.MaxTokens != c.wantMaxTok {
			t.Errorf("%s max_tokens = %d/%d, want %d", c.provider, cfg.Flash.MaxTokens, cfg.Pro.MaxTokens, c.wantMaxTok)
		}
		if cfg.Flash.ContextWindow != c.wantCtxWin || cfg.Pro.ContextWindow != c.wantCtxWin {
			t.Errorf("%s context_window = %d/%d, want %d", c.provider, cfg.Flash.ContextWindow, cfg.Pro.ContextWindow, c.wantCtxWin)
		}
	}
}

// defaultMaxTokens 给旧 yaml 兜底:deepseek 走 384K,其它(含 mimo)保守 131072。
func TestDefaultMaxTokens(t *testing.T) {
	if got := defaultMaxTokens("deepseek-v4-pro"); got != 393216 {
		t.Errorf("deepseek max_tokens = %d, want 393216", got)
	}
	if got := defaultMaxTokens("mimo-v2.6-pro"); got != 131072 {
		t.Errorf("mimo max_tokens = %d, want 131072", got)
	}
}

// defaultContextWindow 给旧 yaml 兜底:预设供应商的现役模型 1M,认不出的模型保守 64K
// (含 kimi 的 k2 老系列 —— 它只有 256K,报 1M 会让请求超长被拒)。
func TestDefaultContextWindow(t *testing.T) {
	for _, m := range []string{"deepseek-flash", "mimo-v2.6-flash", "kimi-k3.1-pro", "qwen4-max", "qwen3.8-flash"} {
		if got := defaultContextWindow(m); got != 1_048_576 {
			t.Errorf("%s context_window = %d, want 1048576", m, got)
		}
	}
	for _, m := range []string{"kimi-k2.6", "gpt-x", ""} {
		if got := defaultContextWindow(m); got != 65_536 {
			t.Errorf("%s context_window = %d, want 65536", m, got)
		}
	}
}

func TestContextWindowPresetsAndParsing(t *testing.T) {
	if len(ContextWindowPresets) != 4 {
		t.Fatalf("expected 4 presets (128K/256K/512K/1M), got %d", len(ContextWindowPresets))
	}
	wantPresets := []ContextWindowPreset{
		{Label: "128K", Tokens: 131_072},
		{Label: "256K", Tokens: 262_144},
		{Label: "512K", Tokens: 524_288},
		{Label: "1M", Tokens: 1_048_576},
	}
	for i, wp := range wantPresets {
		if ContextWindowPresets[i] != wp {
			t.Errorf("preset[%d] = %+v, want %+v", i, ContextWindowPresets[i], wp)
		}
		if got := ParseContextWindow(wp.Label, 0); got != wp.Tokens {
			t.Errorf("ParseContextWindow(%q) = %d, want %d", wp.Label, got, wp.Tokens)
		}
		if got := NearestContextWindowPresetIdx(wp.Tokens); got != i {
			t.Errorf("NearestContextWindowPresetIdx(%d) = %d, want %d", wp.Tokens, got, i)
		}
		if got := FormatContextWindowLabel(wp.Tokens); got != wp.Label {
			t.Errorf("FormatContextWindowLabel(%d) = %q, want %q", wp.Tokens, got, wp.Label)
		}
	}
	// 兼容小写、纯整数与非法兜底
	if got := ParseContextWindow(" 256k ", 0); got != 262_144 {
		t.Errorf("ParseContextWindow(256k) = %d, want 262144", got)
	}
	if got := ParseContextWindow("1m", 0); got != 1_048_576 {
		t.Errorf("ParseContextWindow(1m) = %d, want 1048576", got)
	}
	if got := ParseContextWindow("65536", 0); got != 65_536 {
		t.Errorf("ParseContextWindow(65536) = %d, want 65536", got)
	}
	if got := ParseContextWindow("bad", CustomDefaultContextWindow); got != CustomDefaultContextWindow {
		t.Errorf("ParseContextWindow(bad) = %d, want default %d", got, CustomDefaultContextWindow)
	}
}
