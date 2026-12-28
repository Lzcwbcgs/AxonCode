// Package config 负责 ~/.axoncode/model.yaml 的读写。
//
// YAML 结构(每个 role 独立 base_url / model / api_key,允许用不同 provider):
//
//	flash:
//	  base_url: https://api.deepseek.com
//	  model: deepseek-flash
//	  api_key: sk-...
//	pro:
//	  base_url: https://api.deepseek.com
//	  model: deepseek-v4-pro
//	  api_key: sk-...
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ModelEntry 单个 role(flash / pro)的完整配置。
//
// 字段顺序需与 agent.ModelEntry 保持一致 —— tui 用 agent.ModelEntry(cfg.Flash) 整体类型转换。
type ModelEntry modelEntry[int]

// 内存中使用 int，读写 YAML 时用 *int 区分缺失或 null 与显式 0。
type modelEntry[T int | *int] struct {
	BaseURL       string `yaml:"base_url"`
	Model         string `yaml:"model"`
	APIKey        string `yaml:"api_key"`
	ContextWindow int    `yaml:"context_window"`       // 上下文窗口大小(tokens)
	MaxTokens     T      `yaml:"max_tokens,omitempty"` // 单次生成的 completion 上限，0 表示请求不发 max_tokens
	// 推理参数,跨供应商通用,空值绝对不发送 → 任何不支持的模型(MiMo、未来 OpenAI-兼容模型)
	// 都不会被多余字段炸 400。用户主动设了才往 chat/completions 请求体里塞。
	ReasoningEffort string `yaml:"reasoning_effort,omitempty"` // "low" / "medium" / "high"
	Thinking        string `yaml:"thinking,omitempty"`         // "enabled" / "disabled"
	// Vision 不是配置项(yaml:"-" 不读不写),只为和 agent.ModelEntry 保持整体可互转。
	// 模型是否支持视觉由运行时探测决定(见 tui 视觉探测),不进 model.yaml。
	Vision bool `yaml:"-"`
}

// Config 整份 model.yaml 的反序列化目标。
// web dashboard 配置不在这里 —— 它属于全局应用设置,放在 ~/.axoncode/meta.json(见 tui/meta.go)。
type Config struct {
	Flash ModelEntry `yaml:"flash"`
	Pro   ModelEntry `yaml:"pro"`
}

type fileConfig struct {
	Flash modelEntry[*int] `yaml:"flash"`
	Pro   modelEntry[*int] `yaml:"pro"`
}

func withMaxTokens[A, B int | *int](m modelEntry[A], limit B) modelEntry[B] {
	return modelEntry[B]{
		m.BaseURL, m.Model, m.APIKey, m.ContextWindow, limit,
		m.ReasoningEffort, m.Thinking, m.Vision,
	}
}

func (m ModelEntry) forFile() modelEntry[*int] {
	return withMaxTokens(modelEntry[int](m), &m.MaxTokens)
}

// MarshalYAML 新配置的 0 是显式值，只有旧配置缺失的字段才省略。
func (m ModelEntry) MarshalYAML() (any, error) {
	return m.forFile(), nil
}

func (c Config) forFile() fileConfig {
	return fileConfig{Flash: c.Flash.forFile(), Pro: c.Pro.forFile()}
}

func (c fileConfig) config() Config {
	entry := func(m modelEntry[*int]) ModelEntry {
		limit := defaultMaxTokens(m.Model)
		if m.MaxTokens != nil && *m.MaxTokens >= 0 {
			limit = *m.MaxTokens
		}
		return ModelEntry(withMaxTokens(m, limit))
	}
	return Config{Flash: entry(c.Flash), Pro: entry(c.Pro)}
}

const (
	dirName  = ".axoncode"
	fileName = "model.yaml"

	defaultProvider   = "deepseek"
	defaultBaseURL    = "https://api.deepseek.com"
	defaultFlashModel = "deepseek-flash"
	defaultProModel   = "deepseek-v4-pro"
)

type modelT struct {
	URL           string
	FlashModel    string
	ProModel      string
	MaxTokens     int // 该供应商默认的单次 completion 上限
	ContextWindow int // 该供应商默认的上下文窗口大小
}

// ProviderOptions 是配置时可选的模型供应商,顺序即 UI 展示顺序(第一个为默认)。
// "custom" 为「其它」自定义:flash/pro 各自填 base_url/model/api_key/max_tokens/context_window,
// 全部兼容 OpenAI 接口。预设供应商(deepseek/mimo)只需填 api_key,套用 modelConfig 默认。
var ProviderOptions = []string{"deepseek", "mimo", "kimi", "qwen", "custom"}

// ProviderCustom 是「其它」自定义供应商的 id。
const ProviderCustom = "custom"

// CustomDefaults:自定义供应商在 max_tokens / context_window 留空时用的通用回退值
// (兼容多数 OpenAI 兼容端点;高级用户可在 model.yaml 里改)。
const (
	CustomDefaultMaxTokens     = 8192
	CustomDefaultContextWindow = 131072
)

// ContextWindowPreset 描述 /config 中可选的标准上下文窗口档位。
type ContextWindowPreset struct {
	Label  string
	Tokens int
}

// ContextWindowPresets 定义 /config 中可选的上下文窗口档位（最小 128K，最大 1M）。
var ContextWindowPresets = []ContextWindowPreset{
	{Label: "128K", Tokens: 131_072},
	{Label: "256K", Tokens: 262_144},
	{Label: "512K", Tokens: 524_288},
	{Label: "1M", Tokens: 1_048_576},
}

// ParseContextWindow 解析上下文窗口字符串，支持 "128K"/"256K"/"512K"/"1M"（大小写不敏感）
// 以及兼容旧配置的纯整数 token 数；空或非法值回退 def。
func ParseContextWindow(s string, def int) int {
	raw := strings.TrimSpace(strings.ToLower(s))
	if raw == "" {
		return def
	}
	if strings.HasSuffix(raw, "m") {
		if n, err := strconv.Atoi(strings.TrimSuffix(raw, "m")); err == nil && n > 0 {
			return n * 1024 * 1024
		}
		return def
	}
	if strings.HasSuffix(raw, "k") {
		if n, err := strconv.Atoi(strings.TrimSuffix(raw, "k")); err == nil && n > 0 {
			return n * 1024
		}
		return def
	}
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	return def
}

// NearestContextWindowPresetIdx 返回与 tokens 最接近的 ContextWindowPresets 下标（夹在 128K..1M）。
func NearestContextWindowPresetIdx(tokens int) int {
	if tokens <= 0 {
		return 0
	}
	bestIdx := 0
	bestDiff := absInt(tokens - ContextWindowPresets[0].Tokens)
	for i := 1; i < len(ContextWindowPresets); i++ {
		if tokens == ContextWindowPresets[i].Tokens {
			return i
		}
		if d := absInt(tokens - ContextWindowPresets[i].Tokens); d < bestDiff {
			bestDiff = d
			bestIdx = i
		}
	}
	return bestIdx
}

// FormatContextWindowLabel 将 token 数格式化成人类可读档位标签（如 128K / 256K / 512K / 1M）。
func FormatContextWindowLabel(tokens int) string {
	for _, p := range ContextWindowPresets {
		if tokens == p.Tokens {
			return p.Label
		}
	}
	if tokens >= 1024*1024 && tokens%(1024*1024) == 0 {
		return fmt.Sprintf("%dM", tokens/(1024*1024))
	}
	if tokens >= 1024 && tokens%1024 == 0 {
		return fmt.Sprintf("%dK", tokens/1024)
	}
	if tokens <= 0 {
		return ContextWindowPresets[0].Label
	}
	return strconv.Itoa(tokens)
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// modelConfig 各供应商的默认 base_url 与 flash/pro 模型 id。
// 注意:URL 只到域名(+可选 /v1),因为请求时 agent 会自行追加 "/chat/completions"
// (见 agent/llm.go);写成带 /chat/completions 的完整路径会被拼成
// ".../chat/completions/chat/completions" 而请求失败。
var modelConfig = map[string]modelT{
	"deepseek": {
		URL:           defaultBaseURL, // https://api.deepseek.com
		FlashModel:    defaultFlashModel,
		ProModel:      defaultProModel,
		MaxTokens:     393216,
		ContextWindow: 1_048_576, // 1M
	},
	"mimo": {
		URL:           "https://api.xiaomimimo.com/v1",
		FlashModel:    "mimo-v2.6-flash", // v2.5 系列已于 2026-10-21 下线,旧名直接失效
		ProModel:      "mimo-v2.6-pro",
		MaxTokens:     131072,    // mimo 单次 completion 上限(128K)
		ContextWindow: 1_048_576, // 1M
	},
	"kimi": {
		URL:           "https://api.moonshot.cn/v1", // 必须带 /v1,端点为 /v1/chat/completions
		FlashModel:    "kimi-k3",                    // k2.5 已下线、k2.6 在停服名单里,现役是 k3 系列
		ProModel:      "kimi-k3.1-pro",
		MaxTokens:     0,         // 0 = 不发 max_tokens,走模型默认输出上限(见 agent.chatRequest omitempty)
		ContextWindow: 1_048_576, // 1M
	},
	"qwen": {
		// 共享域名 dashscope.aliyuncs.com 自 2026-09-30 起只保不增(维护模式),官方推荐换成
		// 工作空间专属域名 https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1。
		// 预设里填不了 WorkspaceId,所以继续用共享域名;要迁移就在 model.yaml 里改 base_url。
		URL:           "https://dashscope.aliyuncs.com/compatible-mode/v1", // 阿里云北京;端点 /v1/chat/completions
		FlashModel:    "qwen3.8-flash",                                     // qwen3.7-max 已不在现役列表
		ProModel:      "qwen4-max",
		MaxTokens:     0,         // 0 = 不发 max_tokens,走模型默认输出上限(两者均 131072)
		ContextWindow: 1_048_576, // 1M
	},
}

// Path 返回 ~/.axoncode/model.yaml 绝对路径。
func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法获取用户目录: %w", err)
	}
	return filepath.Join(home, dirName, fileName), nil
}

// Exists 配置文件是否已存在。出错或不存在均返回 false。
func Exists() bool {
	p, err := Path()
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// DefaultFor 按指定供应商构造初始配置:flash/pro 共享该供应商的 base_url 和 key,
// 只是 model id 不同(flash 便宜起手 / pro 升级强模型)。未知供应商回退 deepseek。
// 用户之后仍可手动编辑 model.yaml 微调 base_url / model。
func DefaultFor(provider, apiKey string) *Config {
	mc, ok := modelConfig[provider]
	if !ok {
		mc = modelConfig[defaultProvider]
	}
	return &Config{
		Flash: ModelEntry{
			BaseURL:       mc.URL,
			Model:         mc.FlashModel,
			APIKey:        apiKey,
			ContextWindow: mc.ContextWindow,
			MaxTokens:     mc.MaxTokens,
		},
		Pro: ModelEntry{
			BaseURL:       mc.URL,
			Model:         mc.ProModel,
			APIKey:        apiKey,
			ContextWindow: mc.ContextWindow,
			MaxTokens:     mc.MaxTokens,
		},
	}
}

// Default 用默认供应商(deepseek)构造初始配置。保留以兼容现有调用。
func Default(apiKey string) *Config {
	return DefaultFor(defaultProvider, apiKey)
}

// defaultContextWindow 根据模型名推断上下文窗口,给旧 yaml(没写 context_window)兜底用。
// 预设供应商的现役模型都是 1M tokens;其它未知模型保守取 64K —— 宁可早压缩,也别把窗口报大了
// 让请求超长被拒。名字按子串匹配,所以只列能确认 1M 的那几族(kimi 旧的 k2 系列只有 256K)。
func defaultContextWindow(model string) int {
	m := strings.ToLower(model)
	for _, k := range []string{"deepseek", "mimo", "kimi-k3", "qwen3.8", "qwen4"} {
		if strings.Contains(m, k) {
			return 1_048_576
		}
	}
	return 65_536
}

// defaultMaxTokens 根据模型名推断单次 completion 上限。含 deepseek 的模型沿用既有 384K;
// 其它模型保守取 131072(mimo 等的上限),避免超过模型实际允许值被拒。
// 给旧 model.yaml(没写 max_tokens)兜底用。
func defaultMaxTokens(model string) int {
	if strings.Contains(strings.ToLower(model), "deepseek") {
		return 393216
	}
	return 131072
}

// Load 从 ~/.axoncode/model.yaml 读配置。文件缺失或解析失败返回 err。
func Load() (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var file fileConfig
	if err := yaml.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", p, err)
	}
	c := file.config()
	// 已下线的 model id 换成同族现役 id(见 migrate.go)。这里只改内存里的副本 ——
	// 落盘由 Migrate() 在启动时统一做,免得每个 Load 调用方都去写一次文件。
	migrateConfig(&c)
	if c.Flash.ContextWindow <= 0 {
		c.Flash.ContextWindow = defaultContextWindow(c.Flash.Model)
	}
	if c.Pro.ContextWindow <= 0 {
		c.Pro.ContextWindow = defaultContextWindow(c.Pro.Model)
	}
	return &c, nil
}

// Save 写配置到 ~/.axoncode/model.yaml,目录不存在会自动创建。
// 文件权限 0600(只有当前用户可读写,因为含 api key)。
func Save(c *Config) error {
	return saveModelFile(c)
}

func saveModelFile(c any) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0600)
}
