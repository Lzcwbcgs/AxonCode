// Package skill 加载 SKILL.md 文件(兼容 Anthropic Agent Skills 极简子集)。
//
// SKILL.md 格式:
//
//	---
//	name: <短名,跟目录名一致即可>
//	description: <一句话说明做什么 + 何时用,LLM 据此决策是否加载>
//	---
//	<markdown 正文,加载后塞进 LLM 上下文>
//
// 发现路径(同名时 workspace 覆盖 global,组内按 slice 顺序后者覆盖前者):
//
//	workspace 级:<wd>/.axoncode/skills
//	global 级:  ~/.agents/skills,~/.claude/skills,~/.axoncode/skills
//
// global 多来源是为了兼容生态:已有 ~/.claude/skills / ~/.agents/skills 的用户能直接复用。
// 项目级只认 <wd>/.axoncode/skills,避免扫到项目自家叫 skills/ 的目录或其他工具的配置。
package skill

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Skill 加载完成的 skill 实例。
type Skill struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`

	// 以下字段不来自 yaml,加载时由 loader 注入。
	Scope string `yaml:"-"` // "global" / "project"
	Path  string `yaml:"-"` // SKILL.md 绝对路径
	Body  string `yaml:"-"` // frontmatter 之后的 markdown 正文
}

// Metadata 是 List 返回的技能信息。磁盘技能以目录名为唯一标识。
type Metadata struct {
	Name        string
	Description string
	Scope       string
	Path        string
}

// Loader 多目录扫描器。
//
// WorkspaceDirs / GlobalDirs 都是有序 slice,扫描顺序 = slice 顺序,**同名后者覆盖前者**。
// 跨组 workspace 优先于 global(workspace 后扫,自然覆盖 global)。任一目录不存在不报错,
// Loader.List 静默跳过。
type Loader struct {
	WorkspaceDirs []string // 项目级,workspace 内的多个候选目录
	GlobalDirs    []string // 用户级,$HOME 下的多个候选目录

	// builtins 是从 embed 直接加载的内置 skill(不落盘),由 New 注入。
	// 优先级最低:磁盘上的同名 skill(用户自定义)会覆盖它。这样内置 skill 与全局
	// 用户 skill 分离、互不污染。
	builtins []Skill
}

// New 构造 loader。传 nil 表示该层无目录(只用单层也合法)。
// 内置 skill 通过 BuiltinSkills() 从 embed 加载并入,不依赖磁盘。
func New(workspaceDirs, globalDirs []string) *Loader {
	return &Loader{WorkspaceDirs: workspaceDirs, GlobalDirs: globalDirs, builtins: BuiltinSkills()}
}

// AllDirs 返回 Loader 持有的所有目录(按扫描顺序),给 /skills 空目录提示用。
func (l *Loader) AllDirs() []string {
	out := make([]string, 0, len(l.GlobalDirs)+len(l.WorkspaceDirs))
	out = append(out, l.GlobalDirs...)
	out = append(out, l.WorkspaceDirs...)
	return out
}

// List 扫所有目录,返回 skill 元数据(name 字典序)。
// 同名:workspace 覆盖 global;组内后扫覆盖先扫。
func (l *Loader) List() []Metadata {
	seen := make(map[string]Metadata)
	// 内置最低优先级,先放(会被磁盘同名覆盖)
	for _, s := range l.builtins {
		seen[s.Name] = Metadata{Name: s.Name, Description: s.Description, Scope: "builtin", Path: s.Path}
	}
	// 先 global(后被 workspace 覆盖)
	for _, dir := range l.GlobalDirs {
		scanDir(dir, "global", seen)
	}
	for _, dir := range l.WorkspaceDirs {
		scanDir(dir, "workspace", seen)
	}
	out := make([]Metadata, 0, len(seen))
	for _, m := range seen {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// scanDir 扫单个目录,匹配的 skill 写入 seen(覆盖式)。dir 不存在 / 不可读静默跳过。
func scanDir(dir, scope string, seen map[string]Metadata) {
	if dir == "" {
		return
	}
	root, err := openSkillRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		s, err := readDiskSkill(root, e.Name(), scope)
		if err != nil {
			continue
		}
		seen[s.Name] = Metadata{Name: s.Name, Description: s.Description, Scope: scope, Path: s.Path}
	}
}

// Load 按 List 的覆盖顺序查找，优先工作区，其次全局，最后回退到内置技能。
func (l *Loader) Load(name string) (*Skill, error) {
	if err := validateSkillName(name); err != nil {
		return nil, err
	}
	var invalid error
	for _, group := range []struct {
		dirs  []string
		scope string
	}{{l.WorkspaceDirs, "workspace"}, {l.GlobalDirs, "global"}} {
		for i := len(group.dirs) - 1; i >= 0; i-- {
			dir := group.dirs[i]
			if dir == "" {
				continue
			}
			root, err := openSkillRoot(dir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err == nil {
				s, readErr := readDiskSkill(root, name, group.scope)
				root.Close()
				if readErr == nil {
					return s, nil
				}
				err = readErr
			}
			if invalid == nil && !errors.Is(err, os.ErrNotExist) {
				invalid = err
			}
		}
	}
	for _, s := range l.builtins {
		if s.Name == name {
			return &s, nil
		}
	}
	if invalid != nil {
		return nil, invalid
	}
	return nil, fmt.Errorf("skill %q 未找到", name)
}

// 磁盘对象由目录项决定，frontmatter 的 name 不能指向另一个技能。
func readDiskSkill(root *os.Root, name, scope string) (*Skill, error) {
	dir, err := openSkillDir(root, name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	s, err := readDescriptor(dir)
	if err != nil {
		return nil, fmt.Errorf("skill %q: %w", name, err)
	}
	s.Name = name
	s.Scope = scope
	s.Path = filepath.Join(root.Name(), name, "SKILL.md")
	return s, nil
}

func readDescriptor(dir *os.Root) (*Skill, error) {
	if err := checkDescriptor(dir); err != nil {
		return nil, err
	}
	data, err := dir.ReadFile("SKILL.md")
	if err != nil {
		return nil, err
	}
	return parseSkillContent(data)
}

// parseSkillContent 解析一段 SKILL.md 内容(frontmatter + body)成 Skill。
// 不设 Name 兜底 / Scope / Path —— 由调用方按来源(磁盘 / embed)补齐。
// 供磁盘读取(readDiskSkill)和内置加载(BuiltinSkills)共用,统一解析口径。
func parseSkillContent(data []byte) (*Skill, error) {
	fm, body, err := splitFrontmatter(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var s Skill
	if fm != "" {
		if err := yaml.Unmarshal([]byte(fm), &s); err != nil {
			return nil, fmt.Errorf("解析 frontmatter: %w", err)
		}
	}
	s.Body = body
	return &s, nil
}

// splitFrontmatter 从文件中分出 yaml frontmatter 和 markdown body。
// 约定格式: "---\n<yaml>\n---\n<body>"。
// 没有 frontmatter(文件首行非 "---") → 全文当 body,fm 返回空串。
func splitFrontmatter(r io.Reader) (fm, body string, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024) // 1MB 单行上限,够任何合理 SKILL.md
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return "", "", err
	}
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", strings.Join(lines, "\n"), nil
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		// 没有闭合 "---" → 当作没有 frontmatter
		return "", strings.Join(lines, "\n"), nil
	}
	fm = strings.Join(lines[1:end], "\n")
	body = strings.Join(lines[end+1:], "\n")
	return fm, body, nil
}
