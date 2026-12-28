package config

// provider.yaml 是「已配置供应商」的存档,供 /provider 快捷切换。
//
// 每次 /config 完成会把当前配置按供应商名(deepseek / mimo / kimi / qwen / custom)
// upsert 进来;/provider 从这里读名字列表、把选中供应商的 flash/pro 写回 model.yaml。
//
// YAML 结构(供应商名 → 该供应商的 {flash, pro},与 model.yaml 的 Config 同构):
//
//	deepseek:
//	  flash: {base_url, model, api_key, context_window, max_tokens}
//	  pro:   {base_url, model, api_key, context_window, max_tokens}
//	mimo:
//	  flash: {...}
//	  pro:   {...}

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

const providerFileName = "provider.yaml"

// providerNameRe 限定自定义供应商名的字符集:小写字母/数字开头,其后可跟小写字母/数字/. _ -,总长 1..32。
// 这个名字既是 provider.yaml 的 YAML key,也是 `/provider <名字>` 的参数,所以不收空格、不收大小写歧义。
var providerNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// NormalizeProviderName 规范化用户输入的供应商名:去首尾空白 + 转小写。
// 空输入回退到 ProviderCustom —— 不起名字就还是占 "custom" 那个槽,保持老行为。
func NormalizeProviderName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ProviderCustom
	}
	return s
}

// ValidProviderName 报告规范化后的名字是否符合字符集要求。
func ValidProviderName(name string) bool { return providerNameRe.MatchString(name) }

// IsPresetProvider 报告 name 是否为预设供应商 id(deepseek / mimo / kimi / qwen)。
// ProviderCustom 不算 —— 它是"没起名字的自定义"的默认落点,允许被自定义配置占用。
//
// 预设名对自定义配置是保留字:那些槽由「选预设供应商 + 填 api_key」的流程维护(base_url/model 都套
// modelConfig 默认),自定义配置占了名字会让 /provider 列表里的同名项名不副实。
func IsPresetProvider(name string) bool {
	for _, p := range ProviderOptions {
		if p == name {
			return p != ProviderCustom
		}
	}
	return false
}

// Providers 是 provider.yaml 的反序列化目标:供应商名 → 该供应商的 {flash, pro} 配置。
type Providers map[string]Config

type providerFile map[string]fileConfig

// ProviderPath 返回 ~/.axoncode/provider.yaml 绝对路径。
func ProviderPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法获取用户目录: %w", err)
	}
	return filepath.Join(home, dirName, providerFileName), nil
}

// LoadProviders 读 provider.yaml,并把已下线的 model id 在内存里换成现役 id(见 migrate.go)。
// 文件不存在视为空(返回空 map,非错误);解析失败返回 err。
func LoadProviders() (Providers, error) {
	ps, err := loadProvidersRaw()
	if err != nil {
		return nil, err
	}
	for name, c := range ps {
		if migrateConfig(&c) {
			ps[name] = c
		}
	}
	return ps, nil
}

// 存档的读改写使用原始配置，避免修改一个供应商时迁移其它供应商。
func loadProvidersRaw() (Providers, error) {
	path, err := ProviderPath()
	if err != nil {
		return nil, err
	}
	file, err := readProviders(path, false)
	if err != nil {
		return nil, err
	}
	ps := make(Providers, len(file))
	for name, c := range file {
		ps[name] = c.config()
	}
	return ps, nil
}

func readProviders(path string, forRewrite bool) (providerFile, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return providerFile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取供应商存档 %s 失败: %w", path, err)
	}
	// YAML 类型错误可能包含密钥原文。只报告文件和修复方向，不转发解析器的错误。
	dec := yaml.NewDecoder(bytes.NewReader(data))
	// 读取时兼容新版字段。重写会丢失当前版本不认识的字段，因此必须严格解析。
	dec.KnownFields(forRewrite)
	var ps providerFile
	if err := dec.Decode(&ps); err != nil && err != io.EOF {
		return nil, fmt.Errorf("解析供应商存档 %s 失败，请检查 YAML 格式和字段", path)
	}
	// Unmarshal 只读取第一个文档，直接重写会静默丢失后续内容。
	switch dec.Decode(new(yaml.Node)) {
	case io.EOF:
	case nil:
		return nil, fmt.Errorf("解析供应商存档 %s 失败，请确保文件只包含一个 YAML 文档", path)
	default:
		return nil, fmt.Errorf("解析供应商存档 %s 失败，请检查文件末尾的 YAML 格式", path)
	}
	if ps == nil {
		ps = providerFile{}
	}
	return ps, nil
}

// SaveProvider 按名称创建或更新供应商存档。
func SaveProvider(name string, c *Config) error {
	return SaveProviderAs(name, c, "")
}

// SaveProviderAs 将改名和更新作为一次存档提交，失败时旧名称仍然可用。
func SaveProviderAs(name string, c *Config, previous string) error {
	if name == "" || c == nil {
		return nil
	}
	return updateProviders(func(ps providerFile) bool {
		if previous != "" && previous != name {
			delete(ps, previous)
		}
		ps[name] = c.forFile()
		return true
	})
}

// DeleteProvider 只修改存档，名称不存在时无需写入。
func DeleteProvider(name string) error {
	return updateProviders(func(ps providerFile) bool {
		if _, ok := ps[name]; !ok {
			return false
		}
		delete(ps, name)
		return true
	})
}

// 同一进程内所有存档变更共用读改写锁，避免并发更新覆盖彼此。
var providerMu sync.Mutex

func updateProviders(change func(providerFile) bool) error {
	providerMu.Lock()
	defer providerMu.Unlock()
	path, err := ProviderPath()
	if err != nil {
		return err
	}
	ps, err := readProviders(path, true)
	if err != nil {
		return err
	}
	if !change(ps) {
		return nil
	}
	data, err := yaml.Marshal(ps)
	if err != nil {
		return fmt.Errorf("编码供应商存档 %s 失败", path)
	}
	if err := replaceProviderFile(path, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("保存供应商存档 %s 失败: %w", path, err)
	}
	return nil
}

// 临时文件和目标位于同一目录。完成写入、同步和关闭后才替换旧文件。
func replaceProviderFile(path string, src io.Reader) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".provider-*.tmp") // 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = io.Copy(f, src)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadProvider 取单个供应商的存档配置;不存在返回 (nil, false, nil)。
func LoadProvider(name string) (*Config, bool, error) {
	ps, err := LoadProviders()
	if err != nil {
		return nil, false, err
	}
	c, ok := ps[name]
	if !ok {
		return nil, false, nil
	}
	return &c, true, nil
}

// ProviderNames 返回 provider.yaml 中已存的供应商名,顺序供 /provider 选择器稳定展示:
//
//  1. 预设供应商(deepseek / mimo / kimi / qwen)按 ProviderOptions 的顺序排在最前;
//  2. 用户起了名字的自定义供应商按字母序跟在后面;
//  3. ProviderCustom("custom")固定垫底 —— 它是"没起名字"的杂物槽,内容随时被下一次匿名
//     自定义覆盖,排在有名有姓的配置前面只会碍眼。
//
// 文件为空时返回空切片。
func ProviderNames() ([]string, error) {
	ps, err := LoadProviders()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(ps))
	seen := make(map[string]bool, len(ps))
	for _, p := range ProviderOptions {
		if p == ProviderCustom {
			continue // 留到最后
		}
		if _, ok := ps[p]; ok {
			names = append(names, p)
			seen[p] = true
		}
	}
	rest := make([]string, 0)
	for k := range ps {
		if !seen[k] && k != ProviderCustom {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	names = append(names, rest...)
	if _, ok := ps[ProviderCustom]; ok {
		names = append(names, ProviderCustom)
	}
	return names, nil
}
