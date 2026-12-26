package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 对话(conversation)层:在一个 workspace session 内部支持多条对话 + 列表/切换/新建。
//
// 零迁移设计:**默认对话就是 rootDir 本身**(老数据原地不动、旧版本也能打开),
// 只有 /new 出来的新对话才落到 rootDir/conversations/{id}/。
// current 指针文件记录当前激活的对话 id("default" 或时间戳 id)。
const (
	currentFile      = "current"       // rootDir 下,内容是当前对话 id
	conversationsDir = "conversations" // rootDir 下,装非默认对话
	defaultConvID    = "default"       // 默认对话(= rootDir)的虚拟 id
	convMetaFile     = "conv.json"     // 每条对话目录下的元信息
	historyGob       = "history.gob"   // 对话历史文件名(与 tui 调用 SaveGob 的一致)
)

// ConvInfo 是列给 UI 的单条对话信息。
type ConvInfo struct {
	ID         string
	Title      string
	CreatedAt  time.Time
	LastSeenAt time.Time
	Active     bool // 是否当前对话
}

// convMeta 是 conv.json 的结构。标题由 TUI 设置(取首条用户消息),session 不解码 history.gob。
type convMeta struct {
	Title      string    `json:"title,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

const conversationLayout = "20060102-150405"

// 仅接受 NewConversation 生成的时间戳和可选的同秒序号。
func validConversationID(id string) bool {
	if len(id) < len(conversationLayout) {
		return false
	}
	if _, err := time.Parse(conversationLayout, id[:len(conversationLayout)]); err != nil {
		return false
	}
	suffix := id[len(conversationLayout):]
	if suffix == "" {
		return true
	}
	if suffix[0] != '-' {
		return false
	}
	n, err := strconv.Atoi(suffix[1:])
	return err == nil && n > 0 && strconv.Itoa(n) == suffix[1:]
}

func realDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir() && fi.Mode()&os.ModeSymlink == 0
}

func (m *Manager) conversationDir(id string) (string, error) {
	if id == defaultConvID {
		return m.rootDir, nil
	}
	if !validConversationID(id) {
		return "", fmt.Errorf("invalid conversation ID %q", id)
	}
	base := filepath.Join(m.rootDir, conversationsDir)
	dir := filepath.Join(base, id)
	// 父目录和直接子目录都不能是链接。
	if !realDir(base) || !realDir(dir) {
		return "", fmt.Errorf("conversation %q not found", id)
	}
	return dir, nil
}

// 指针失效时 ID 和目录一起回退，不改写磁盘。
func (m *Manager) currentConversation() (string, string) {
	data, err := readRegularFile(filepath.Join(m.rootDir, currentFile))
	if err == nil {
		id := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
		if dir, err := m.conversationDir(id); err == nil {
			return id, dir
		}
	}
	return defaultConvID, m.rootDir
}

// CurrentConversation 返回当前对话 ID。current 缺失、不可读、内容无效或
// 指向的对话目录已失效时返回 "default"，不改写指针文件。
func (m *Manager) CurrentConversation() string {
	id, _ := m.currentConversation()
	return id
}

// OnDefaultConversation 当前是否为默认对话(= rootDir,升级前的老会话)。
// 用途:只有默认对话才可用 workspace 级 JSONL 做"无 gob 兜底恢复";/new 出来的新对话
// 没有自己的 history.gob 时应显示空,绝不能去捞共享 JSONL 里别的对话的内容(否则新会话显示旧内容)。
func (m *Manager) OnDefaultConversation() bool {
	return m.CurrentConversation() == defaultConvID
}

// 先持久化指针，成功后才切换读写目录。
func (m *Manager) activate(id, dir string) error {
	if err := writeConversationFile(m.rootDir, currentFile, []byte(id)); err != nil {
		return err
	}
	m.convDir = dir
	return nil
}

// NewConversation 创建并切换到新对话，返回格式为 YYYYMMDD-HHMMSS 的 ID。
// 同秒重名时依次追加 -1、-2 等正整数后缀。
func (m *Manager) NewConversation() (string, error) {
	parent := filepath.Join(m.rootDir, conversationsDir)
	if err := os.Mkdir(parent, 0755); err != nil && !os.IsExist(err) {
		return "", err
	}
	if !realDir(parent) {
		return "", fmt.Errorf("invalid conversations directory")
	}
	now := time.Now()
	base := now.Format(conversationLayout)
	for i := 0; ; i++ {
		id := base
		if i > 0 {
			id = fmt.Sprintf("%s-%d", base, i)
		}
		dir := filepath.Join(parent, id)
		err := os.Mkdir(dir, 0755)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("mkdir conversation: %w", err)
		}
		if err = writeConvMetaTo(dir, convMeta{CreatedAt: now, LastSeenAt: now}); err == nil {
			err = m.activate(id, dir)
		}
		if err != nil {
			return "", errors.Join(err, os.RemoveAll(dir))
		}
		return id, nil
	}
}

// SwitchConversation 切换到 "default" 或符合 NewConversation ID 格式的已有对话。
// 空字符串不再代表默认对话。ID 无效、目录失效或指针写入失败时保留当前对话。
func (m *Manager) SwitchConversation(id string) error {
	dir, err := m.conversationDir(id)
	if err != nil {
		return err
	}
	return m.activate(id, dir)
}

// RenameConversation 修改对话标题，沿用 SwitchConversation 的 ID 规则，不切换对话。
// 保留已有的创建和最近访问时间。元数据损坏时返回错误，不覆盖原文件。
func (m *Manager) RenameConversation(id, title string) error {
	dir, err := m.conversationDir(id)
	if err != nil {
		return err
	}
	meta, err := loadConvMeta(dir)
	if err != nil {
		return err
	}
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = time.Now()
	}
	meta.Title = strings.TrimSpace(title)
	return writeConvMetaTo(dir, meta)
}

// DeleteConversation 删除符合 NewConversation ID 格式的已有对话及其目录。
// 默认对话 "default" 不可删除。删除当前对话前先切回默认对话，
// 若删除失败且原目录仍有效，则尝试恢复原对话指针。
func (m *Manager) DeleteConversation(id string) error {
	root, err := os.OpenRoot(m.rootDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return m.deleteConversation(id, root.RemoveAll)
}

func (m *Manager) deleteConversation(id string, removeAll func(string) error) error {
	dir, err := m.conversationDir(id)
	if err != nil {
		return err
	}
	if id == defaultConvID {
		return fmt.Errorf("default conversation cannot be deleted")
	}
	active := m.CurrentConversation() == id
	if active {
		if err := m.activate(defaultConvID, m.rootDir); err != nil {
			return err
		}
	}
	if err := removeAll(filepath.Join(conversationsDir, id)); err != nil {
		// 删除失败且原目录仍存在时恢复指针。
		if active {
			if _, checkErr := m.conversationDir(id); checkErr == nil {
				return errors.Join(err, m.activate(id, dir))
			}
		}
		return err
	}
	if m.convDir == dir {
		m.convDir = m.rootDir
	}
	return nil
}

// SetConvTitle 设置/刷新当前对话标题(由 TUI 取首条用户消息设),并更新 last_seen。
func (m *Manager) SetConvTitle(title string) {
	meta := readConvMeta(m.convDir)
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = time.Now()
	}
	meta.Title = title
	meta.LastSeenAt = time.Now()
	m.writeConvMeta(meta)
}

// TouchConv 更新当前对话的 last_seen(每轮结束时调,用于列表按最近排序)。
func (m *Manager) TouchConv() {
	meta := readConvMeta(m.convDir)
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = time.Now()
	}
	meta.LastSeenAt = time.Now()
	m.writeConvMeta(meta)
}

// ConvTitle 返回当前对话已存的标题(空串表示未设)。
func (m *Manager) ConvTitle() string { return readConvMeta(m.convDir).Title }

// ListConversations 按最近访问时间倒序列出有历史记录的默认对话和可管理的子对话。
// 忽略不符合 NewConversation ID 格式的目录和符号链接。
func (m *Manager) ListConversations() []ConvInfo {
	cur := m.CurrentConversation()
	var out []ConvInfo

	// 兼容仅有 JSONL 的默认对话。
	if fileExists(filepath.Join(m.rootDir, historyGob)) || len(m.loadRecentTurns(1, defaultConvID)) > 0 {
		out = append(out, m.convInfoFor(defaultConvID, m.rootDir, cur))
	}
	// 非默认对话
	base := filepath.Join(m.rootDir, conversationsDir)
	if realDir(base) {
		entries, _ := os.ReadDir(base)
		for _, e := range entries {
			id := e.Name()
			if !e.IsDir() || id == defaultConvID {
				continue
			}
			if dir, err := m.conversationDir(id); err == nil {
				out = append(out, m.convInfoFor(id, dir, cur))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeenAt.After(out[j].LastSeenAt) })
	return out
}

// convInfoFor 从对话目录 dir 拼出 ConvInfo;时间缺失时用 history.gob / 目录 mtime 兜底。
func (m *Manager) convInfoFor(id, dir, cur string) ConvInfo {
	meta := readConvMeta(dir)
	ci := ConvInfo{ID: id, Title: meta.Title, CreatedAt: meta.CreatedAt, LastSeenAt: meta.LastSeenAt, Active: id == cur}
	if ci.LastSeenAt.IsZero() {
		if fi, err := os.Stat(filepath.Join(dir, historyGob)); err == nil {
			ci.LastSeenAt = fi.ModTime()
		} else if fi, err := os.Stat(dir); err == nil {
			ci.LastSeenAt = fi.ModTime()
		}
	}
	// CreatedAt 缺失(老默认会话没存 conv.json)→ 用历史文件 / 目录 mtime 兜底,保证按创建时间排序稳定。
	if ci.CreatedAt.IsZero() {
		if fi, err := os.Stat(filepath.Join(dir, historyGob)); err == nil {
			ci.CreatedAt = fi.ModTime()
		} else if fi, err := os.Stat(dir); err == nil {
			ci.CreatedAt = fi.ModTime()
		}
	}
	return ci
}

func (m *Manager) writeConvMeta(meta convMeta) { _ = writeConvMetaTo(m.convDir, meta) }

func writeConvMetaTo(dir string, meta convMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return writeConversationFile(dir, convMetaFile, data)
}

func writeConversationFile(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, name+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func readRegularFile(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", path)
	}
	return os.ReadFile(path)
}

func loadConvMeta(dir string) (convMeta, error) {
	var meta convMeta
	data, err := readRegularFile(filepath.Join(dir, convMetaFile))
	if os.IsNotExist(err) {
		return meta, nil
	}
	if err != nil {
		return meta, err
	}
	err = json.Unmarshal(data, &meta)
	return meta, err
}

func readConvMeta(dir string) convMeta {
	meta, _ := loadConvMeta(dir)
	return meta
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
