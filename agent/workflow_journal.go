package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"axoncode/tools"
	"axoncode/workflow"
)

// 父子调用共享一个文件和锁。每次 workflow.Run 的步骤序号都从 0 开始，
// 因此用 (调用作用域, seq) 标识步骤，空作用域只留给顶层。
type workflowJournal struct {
	*wfJournalFile
	scope string
}

type wfJournalFile struct {
	path     string // 空路径表示只在内存中缓存
	mu       sync.Mutex
	m        map[wfJournalStep]string
	writeErr error // 首次追加失败后停止写入，避免继续拼接可能损坏的尾行
}

type wfJournalStep struct {
	Scope string `json:"scope,omitempty"`
	Seq   int    `json:"seq"`
}

type wfJournalEntry struct {
	wfJournalStep
	Result string `json:"result"`
}

func newWorkflowJournal() *workflowJournal {
	return &workflowJournal{wfJournalFile: &wfJournalFile{m: make(map[wfJournalStep]string)}}
}

// JSON 数组保留各字段的边界，map 参数按键排序。路径按原始字节编码，
// 避免 Unix 上不同的非 UTF-8 路径在 JSON 编码时被替换成相同的字符串。
func journalKey(parts ...any) (string, error) {
	data, err := json.Marshal(parts)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// openWorkflowJournal 返回缓存、已有记录数和是否可落盘。无法确认工作区或参数时
// 只使用内存，绝不退回共享键。旧版日志没有工作区信息，留在原处，不读取或迁移。
func openWorkflowJournal(workspace string, script *workflow.Script, args any) (*workflowJournal, int, bool) {
	j := newWorkflowJournal()
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return j, 0, false
	}
	root, err := tools.CanonicalWorkspace(workspace)
	if err != nil {
		return j, 0, false
	}
	// 同名脚本可能同时运行不同版本。只校验文件头无法隔离已打开的旧版本的 Put 和 Discard。
	sourceHash := sha256.Sum256([]byte(script.Source))
	key, err := journalKey([]byte(root), script.Name, sourceHash, args)
	if err != nil {
		return j, 0, false
	}
	path := filepath.Join(home, ".axoncode", "workflows", ".journal", "v2", key+".jsonl")
	header := fmt.Sprintf(`{"script_hash":"%x"}`, sourceHash)
	if err := j.load(path, header); err != nil {
		return j, len(j.m), false
	}
	j.path = path
	return j, len(j.m), true
}

// 父脚本版本由文件隔离。子脚本、参数或调用次序变化只影响对应子调用。
func (j *workflowJournal) child(index int, script *workflow.Script, args any) *workflowJournal {
	scope, err := journalKey(j.scope, index, script.Name, sha256.Sum256([]byte(script.Source)), args)
	if err != nil {
		return newWorkflowJournal()
	}
	return &workflowJournal{wfJournalFile: j.wfJournalFile, scope: scope}
}

func (j *workflowJournal) load(path, header string) error {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	first, rest, _ := bytes.Cut(data, []byte("\n"))
	if string(first) != header {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(header+"\n"), 0o600)
	}
	for line := range bytes.SplitSeq(rest, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var e wfJournalEntry
		e.Seq = -1
		if json.Unmarshal(line, &e) == nil && e.Seq >= 0 {
			j.m[e.wfJournalStep] = e.Result
		}
	}
	// 中断可能发生在记录中间，也可能只差换行。先恢复行边界，
	// 避免下一次 Put 把有效记录粘到损坏的尾行上。
	if data[len(data)-1] != '\n' {
		tail := bytes.LastIndexByte(data, '\n') + 1
		if !json.Valid(data[tail:]) {
			return os.Truncate(path, int64(tail))
		}
		return appendJournalLine(path, nil)
	}
	return nil
}

func (j *workflowJournal) Get(seq int) (string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	r, ok := j.m[wfJournalStep{Scope: j.scope, Seq: seq}]
	return r, ok
}

func (j *workflowJournal) Put(seq int, result string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	step := wfJournalStep{Scope: j.scope, Seq: seq}
	j.m[step] = result
	if j.path == "" || j.writeErr != nil {
		return
	}
	line, err := json.Marshal(wfJournalEntry{wfJournalStep: step, Result: result})
	if err == nil {
		err = appendJournalLine(j.path, line)
	}
	j.writeErr = err
	if os.IsNotExist(err) {
		// 日志已被清理，不重建，也不在成功时删除同一路径下后续新建的日志。
		j.path = ""
	}
}

func appendJournalLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Discard 在顶层成功后一次清理父子步骤。
func (j *workflowJournal) Discard() {
	if j.path != "" {
		_ = os.Remove(j.path)
	}
}
