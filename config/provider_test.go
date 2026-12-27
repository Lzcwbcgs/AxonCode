package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"gopkg.in/yaml.v3"
)

// TestProviderRoundTrip 验证 provider.yaml 的存档/读取/列名闭环:
// SaveProvider upsert、LoadProvider 取回原值、ProviderNames 按预设顺序排列。
func TestProviderRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())        // ProviderPath 走 os.UserHomeDir() → $HOME
	t.Setenv("USERPROFILE", t.TempDir()) // Windows 兜底,避免在该平台读到真实 home

	// 初始为空。
	if names, err := ProviderNames(); err != nil || len(names) != 0 {
		t.Fatalf("空 provider.yaml 应返回空列表, got %v err=%v", names, err)
	}

	ds := &Config{
		Flash: ModelEntry{BaseURL: "https://api.deepseek.com", Model: "deepseek-flash", APIKey: "sk-ds"},
		Pro:   ModelEntry{BaseURL: "https://api.deepseek.com", Model: "deepseek-v4-pro", APIKey: "sk-ds"},
	}
	cu := &Config{
		Flash: ModelEntry{BaseURL: "https://x.example/v1", Model: "x-small", APIKey: "sk-x", MaxTokens: 4096},
		Pro:   ModelEntry{BaseURL: "https://x.example/v1", Model: "x-large", APIKey: "sk-x", MaxTokens: 8192},
	}
	if err := SaveProvider("deepseek", ds); err != nil {
		t.Fatal(err)
	}
	if err := SaveProvider("custom", cu); err != nil {
		t.Fatal(err)
	}

	// ProviderNames:预设顺序优先(deepseek 在 custom 前)。
	names, err := ProviderNames()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || names[0] != "deepseek" || names[1] != "custom" {
		t.Fatalf("期望 [deepseek custom], got %v", names)
	}

	// LoadProvider 取回原值。
	got, ok, err := LoadProvider("custom")
	if err != nil || !ok {
		t.Fatalf("custom 应存在, ok=%v err=%v", ok, err)
	}
	if got.Flash.Model != "x-small" || got.Pro.Model != "x-large" || got.Pro.MaxTokens != 8192 {
		t.Fatalf("custom 配置读回不一致: %+v", got)
	}

	// 不存在的供应商。
	if _, ok, _ := LoadProvider("nope"); ok {
		t.Fatal("不存在的供应商应返回 ok=false")
	}

	// upsert 覆盖同名,且不影响其它供应商。
	ds2 := &Config{Flash: ModelEntry{Model: "deepseek-v5-flash"}, Pro: ModelEntry{Model: "deepseek-v5-pro"}}
	if err := SaveProvider("deepseek", ds2); err != nil {
		t.Fatal(err)
	}
	got2, _, _ := LoadProvider("deepseek")
	if got2.Flash.Model != "deepseek-v5-flash" {
		t.Fatalf("deepseek 应被覆盖为 v5, got %q", got2.Flash.Model)
	}
	if cuStill, ok, _ := LoadProvider("custom"); !ok || cuStill.Flash.Model != "x-small" {
		t.Fatal("覆盖 deepseek 不应影响 custom")
	}
}

// TestProviderNameRules 覆盖自定义供应商名的规范化与校验规则:
// 空 → custom;大小写/空白被规范化;非法字符被挡;预设名是保留字。
func TestProviderNameRules(t *testing.T) {
	if got := NormalizeProviderName("  "); got != ProviderCustom {
		t.Fatalf("空名应回退 %q, got %q", ProviderCustom, got)
	}
	if got := NormalizeProviderName("  OpenRouter "); got != "openrouter" {
		t.Fatalf("规范化应去空白+转小写, got %q", got)
	}

	for _, ok := range []string{"openrouter", "my-relay", "gw_2", "a", "v1.5"} {
		if !ValidProviderName(ok) {
			t.Fatalf("%q 应合法", ok)
		}
	}
	for _, bad := range []string{"", "-lead", ".dot", "has space", "UPPER", strings.Repeat("a", 33)} {
		if ValidProviderName(bad) {
			t.Fatalf("%q 应非法", bad)
		}
	}

	for _, p := range []string{"deepseek", "mimo", "kimi", "qwen"} {
		if !IsPresetProvider(p) {
			t.Fatalf("%q 应是预设供应商名", p)
		}
	}
	// custom 是"没起名字"的默认落点,不算保留字;未知名字也不算。
	if IsPresetProvider(ProviderCustom) || IsPresetProvider("openrouter") {
		t.Fatal("custom / 未知名字都不应被当成预设供应商名")
	}
}

// TestMultipleNamedCustomProviders 验证本次改动的核心诉求:多份自定义配置按各自的名字
// 各占一个槽,互不覆盖,且都能被 ProviderNames 列出、被 LoadProvider 取回。
func TestMultipleNamedCustomProviders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	or := &Config{Flash: ModelEntry{BaseURL: "https://openrouter.ai/api/v1", Model: "ox-alpha", APIKey: "sk-or"}}
	relay := &Config{Flash: ModelEntry{BaseURL: "https://relay.local/v1", Model: "gpt-4o-mini", APIKey: "sk-relay"}}
	if err := SaveProvider("openrouter", or); err != nil {
		t.Fatal(err)
	}
	if err := SaveProvider("my-relay", relay); err != nil {
		t.Fatal(err)
	}

	got, ok, err := LoadProvider("openrouter")
	if err != nil || !ok || got.Flash.Model != "ox-alpha" {
		t.Fatalf("openrouter 应原样取回, ok=%v err=%v got=%+v", ok, err, got)
	}
	if got, ok, _ := LoadProvider("my-relay"); !ok || got.Flash.Model != "gpt-4o-mini" {
		t.Fatal("存第二个自定义供应商不应覆盖第一个")
	}

	// 两个自定义名都不在 ProviderOptions 里 → 按字母序排在预设之后。
	names, err := ProviderNames()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || names[0] != "my-relay" || names[1] != "openrouter" {
		t.Fatalf("期望 [my-relay openrouter], got %v", names)
	}
}

// TestProviderNamesOrder 固定 /provider 列表的排序:预设(按 ProviderOptions 顺序)→
// 具名自定义(字母序)→ custom 垫底。
func TestProviderNamesOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	// 故意打乱写入顺序:custom 最先写、预设夹在中间,验证排序不依赖写入次序。
	for _, n := range []string{"custom", "openrouter", "qwen", "deepseek", "my-relay", "mimo"} {
		if err := SaveProvider(n, &Config{Flash: ModelEntry{Model: n}}); err != nil {
			t.Fatal(err)
		}
	}

	names, err := ProviderNames()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"deepseek", "mimo", "qwen", "my-relay", "openrouter", "custom"}
	if len(names) != len(want) {
		t.Fatalf("期望 %v, got %v", want, names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("期望 %v, got %v", want, names)
		}
	}
}

// TestProviderNamesNoCustom 没存过 custom 时,列表里不该凭空多出一项。
func TestProviderNamesNoCustom(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	if err := SaveProvider("openrouter", &Config{Flash: ModelEntry{Model: "ox-alpha"}}); err != nil {
		t.Fatal(err)
	}
	names, err := ProviderNames()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0] != "openrouter" {
		t.Fatalf("期望 [openrouter], got %v", names)
	}
}

// TestDeleteProvider 验证存档删除:删掉的名字消失、其余不受影响、删不存在的名字是幂等成功。
func TestDeleteProvider(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	for _, n := range []string{"openrouter", "my-relay"} {
		if err := SaveProvider(n, &Config{Flash: ModelEntry{Model: n}}); err != nil {
			t.Fatal(err)
		}
	}
	// 改名场景:存新名 + 删旧名。
	if err := DeleteProvider("openrouter"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := LoadProvider("openrouter"); ok {
		t.Fatal("删除后不应还能读到")
	}
	if _, ok, _ := LoadProvider("my-relay"); !ok {
		t.Fatal("删一个不应影响另一个")
	}
	// 幂等:删不存在的名字不报错。
	if err := DeleteProvider("openrouter"); err != nil {
		t.Fatalf("删不存在的名字应幂等成功, got %v", err)
	}
	// 文件本身没坏,仍能正常列名。
	names, err := ProviderNames()
	if err != nil || len(names) != 1 || names[0] != "my-relay" {
		t.Fatalf("期望 [my-relay], got %v err=%v", names, err)
	}
}

func isolatedProviderPath(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path, err := ProviderPath()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProviderMaxTokens(t *testing.T) {
	path := isolatedProviderPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const legacy = `old:
  flash: {model: deepseek-flash}
  pro: {model: custom, max_tokens: 0}
other:
  flash: {max_tokens: -1}
`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	// 更新别的供应商不能把缺失的上限写成显式 0。
	if err := SaveProvider("kimi", DefaultFor("kimi", "")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]map[string]struct {
		Limit *int `yaml:"max_tokens"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if n := raw["other"]["flash"].Limit; n == nil || *n != -1 || raw["old"]["flash"].Limit != nil {
		t.Fatal("rewriting a different provider changed an existing or missing max_tokens")
	}
	cfg, ok, err := LoadProvider("old")
	if err != nil || !ok {
		t.Fatalf("LoadProvider: ok=%v err=%v", ok, err)
	}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Flash.MaxTokens != 393216 || got.Pro.MaxTokens != 0 {
		t.Fatalf("max_tokens = %d/%d, want 393216/0", got.Flash.MaxTokens, got.Pro.MaxTokens)
	}
}

func TestProviderSavePreservesInvalidArchive(t *testing.T) {
	path := isolatedProviderPath(t)
	for _, name := range []string{"a", "b"} {
		if err := SaveProvider(name, &Config{Flash: ModelEntry{APIKey: "fake-original-" + name}}); err != nil {
			t.Fatal(err)
		}
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"broken: [", "broken:\n  flash:\n    max_tokens: fake-key\n", "---\nbroken: [", "---\nother: {}\n"} {
		bad := append(bytes.Clone(original), suffix...)
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		_, loadErr := LoadProviders()
		saveErr := SaveProvider("c", &Config{Flash: ModelEntry{APIKey: "fake-new"}})
		for op, err := range map[string]error{"load": loadErr, "save": saveErr} {
			if err == nil || !strings.Contains(err.Error(), providerFileName) || strings.Contains(err.Error(), "fake-") {
				t.Errorf("%s: expected safe provider error for %q", op, suffix)
			}
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(bad, after) {
			t.Errorf("damaged archive changed after save for %q", suffix)
		}
	}
}

func TestProviderSavePreservesOtherRawEntries(t *testing.T) {
	path := isolatedProviderPath(t)
	b := Config{Flash: ModelEntry{BaseURL: "https://api.moonshot.cn/v1", Model: "kimi-k2.5", APIKey: "fake-b"}, Pro: ModelEntry{APIKey: "fake-pro"}}
	if err := SaveProvider("b", &b); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"fake-a", "fake-updated"} {
		a := Config{Flash: ModelEntry{APIKey: key}}
		if err := SaveProvider("a", &a); err != nil {
			t.Fatal(err)
		}
		raw, err := loadProvidersRaw()
		if err != nil || len(raw) != 2 || raw["b"] != b || raw["a"] != a {
			t.Fatal("upsert changed another provider or lost data")
		}
	}
	if err := DeleteProvider("a"); err != nil {
		t.Fatal(err)
	}
	raw, err := loadProvidersRaw()
	if err != nil || len(raw) != 1 || raw["b"] != b {
		t.Fatal("delete changed another provider")
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("provider file should be private")
	}
}

func TestProviderSaveReadError(t *testing.T) {
	path := isolatedProviderPath(t)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	err := SaveProvider("c", &Config{Flash: ModelEntry{APIKey: "fake-new"}})
	if err == nil || strings.Contains(err.Error(), "fake-new") || !strings.Contains(err.Error(), "读取") {
		t.Fatal("expected safe read error")
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatal("unexpected directory changes")
	}
}

func TestProviderPartialWritePreservesArchive(t *testing.T) {
	path := isolatedProviderPath(t)
	cfg := Config{Flash: ModelEntry{APIKey: "fake-original"}}
	if err := SaveProvider("a", &cfg); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// First copy a partial document to the temporary file, then fail mid-copy.
	src := io.MultiReader(strings.NewReader("a: {flash: {api_key: fake-partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := replaceProviderFile(path, src); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected copy failure, got %v", err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed save modified archive")
	}
	if saved, ok, err := LoadProvider("a"); err != nil || !ok || *saved != cfg {
		t.Fatal("original provider no longer readable")
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
		t.Fatal("temporary file left behind")
	}
}

func TestProviderConcurrentUpdatesAndRename(t *testing.T) {
	isolatedProviderPath(t)
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d"} {
		wg.Go(func() {
			if err := SaveProvider(name, &Config{Flash: ModelEntry{Model: name}}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err := SaveProviderAs("new", &Config{Flash: ModelEntry{Model: "updated"}}, "a"); err != nil {
		t.Fatal(err)
	}
	ps, err := loadProvidersRaw()
	if err != nil || len(ps) != 4 || ps["new"].Flash.Model != "updated" {
		t.Fatal("lost provider during update")
	}
	if _, exists := ps["a"]; exists {
		t.Fatal("old provider name remained")
	}
	for _, name := range []string{"b", "c", "d"} {
		if ps[name].Flash.Model != name {
			t.Errorf("lost provider %s", name)
		}
	}
}

func TestProviderFirstSave(t *testing.T) {
	path := isolatedProviderPath(t)
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("expected a fresh home")
	}
	cfg := Config{Flash: ModelEntry{Model: "first", APIKey: "fake-first"}}
	if err := SaveProvider("first", &cfg); err != nil {
		t.Fatal(err)
	}
	ps, err := LoadProviders()
	if err != nil || len(ps) != 1 || ps["first"] != cfg {
		t.Fatal("first provider did not round trip")
	}
}

func TestProviderUnknownFieldsAllowReadOnly(t *testing.T) {
	path := isolatedProviderPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const original = "a:\n  flash: {model: example, future_option: fake-secret}\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if cfg, ok, err := LoadProvider("a"); err != nil || !ok || cfg.Flash.Model != "example" {
		t.Fatal("unknown field blocked provider selection")
	}
	for _, err := range []error{SaveProvider("b", &Config{}), DeleteProvider("a")} {
		if err == nil || strings.Contains(err.Error(), "fake-secret") {
			t.Fatal("expected safe rejection of a lossy rewrite")
		}
	}
	migrateProviderFile()
	if data, err := os.ReadFile(path); err != nil || string(data) != original {
		t.Fatal("unknown field lost")
	}
}

func TestProviderTrailingDocumentErrors(t *testing.T) {
	path := isolatedProviderPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ tail, want string }{
		{"bad: [fake-secret", "格式"},
		{"other: {}", "一个 YAML 文档"},
		{"", "一个 YAML 文档"},
	} {
		if err := os.WriteFile(path, []byte("a: {}\n---\n"+tc.tail), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadProviders(); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "fake-secret") {
			t.Errorf("expected safe %q error for trailing document", tc.want)
		}
	}
}

func TestProviderRenameFailureCleansTemp(t *testing.T) {
	path := isolatedProviderPath(t)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory cannot be replaced by a regular file.
	original := filepath.Join(path, "original")
	if err := os.WriteFile(original, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	err := replaceProviderFile(path, strings.NewReader("new: {}"))
	var link *os.LinkError
	if !errors.As(err, &link) || link.Op != "rename" {
		t.Fatalf("expected rename failure, got %v", err)
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "keep" {
		t.Fatal("existing target changed")
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatal("temporary file left after rename failure")
	}
}
