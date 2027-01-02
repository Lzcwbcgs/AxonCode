package tools

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"axoncode/internal/proctree"
)

// 后台进程支持:RunCommand(run_in_background=true) 启动的常驻进程(dev server / watch / daemon)
// 登记在此,不阻塞 agent 主循环;之后用 BashOutput 读增量输出/查状态,KillBash 结束(连同子进程树)。
// 包级单例,跟 cgIndex / skillLoader 一样的注入风格;运行时单 workspace。

// 单个后台进程的输出缓冲上限:常驻进程输出通常不大(启动 banner + 偶发日志),
// 超出则丢弃最旧的,只保留尾部,避免重蹈"内存无限上涨"。
const maxBgOutput = 256 * 1024

// lockedBuffer 是并发安全、容量有上限的输出缓冲:子进程 goroutine 写,工具调用读后清空。
type lockedBuffer struct {
	mu   sync.Mutex
	b    []byte
	head int
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	if n >= maxBgOutput {
		l.b = append(l.b[:0], p[n-maxBgOutput:]...)
		l.head = 0
		return n, nil
	}
	// Grow lazily for short commands. Once full, overwrite the oldest bytes in place.
	take := min(n, maxBgOutput-len(l.b))
	l.b = append(l.b, p[:take]...)
	p = p[take:]
	if len(p) > 0 {
		k := copy(l.b[l.head:], p)
		copy(l.b, p[k:])
		l.head = (l.head + len(p)) % maxBgOutput
	}
	return n, nil
}

// drain 取走当前全部输出并清空(BashOutput 的增量读语义)。
func (l *lockedBuffer) drain() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := string(l.b[l.head:]) + string(l.b[:l.head])
	l.head = 0
	l.b = l.b[:0]
	return s
}

// The runner marks successful turns before releasing their context. Only
// explicitly requested services may then outlive the turn.
type commandTurnKey struct{}

func WithCommandTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, commandTurnKey{}, new(atomic.Bool))
}

func CompleteCommandTurn(ctx context.Context) {
	if success, _ := ctx.Value(commandTurnKey{}).(*atomic.Bool); success != nil {
		success.Store(true)
	}
}

const maxBackgroundCommands = 16

type bgProc struct {
	id                               string
	cmd                              *exec.Cmd
	buf                              lockedBuffer
	startedAt                        time.Time
	leaderDone, readerDone, finished chan struct{}
	// Serialize OS handle use against release by the sole reaper.
	mu              sync.Mutex
	done            bool
	exitErr         error
	stopReason      string
	tree            proctree.Tree
	stopCancel      func() bool
	timeout, expiry *time.Timer
}

var (
	bgMu           sync.Mutex
	bgProcs        = map[string]*bgProc{}
	activeCommands = map[*bgProc]struct{}{}
	bgSeq          int
	shuttingDown   bool
	shutdownMu     sync.Mutex
)

// bgMu protects registration, shutdown and the transition from foreground.
// Finished handles remain readable for five minutes unless space is needed.
func roomForBackground() bool {
	if len(bgProcs) < maxBackgroundCommands {
		return true
	}
	for id, p := range bgProcs {
		if _, running := activeCommands[p]; !running {
			p.expiry.Stop()
			delete(bgProcs, id)
			return true
		}
	}
	return false
}

func (p *bgProc) register() {
	bgSeq++
	p.id = fmt.Sprintf("bash_%d", bgSeq)
	bgProcs[p.id] = p
}

func (p *bgProc) reap() {
	err := p.cmd.Wait()
	close(p.leaderDone)
	<-p.readerDone
	bgMu.Lock()
	defer bgMu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopCancel()
	p.stopCancel = nil
	if p.timeout != nil {
		p.timeout.Stop()
	}
	p.tree.Close()
	p.exitErr, p.done = err, true
	delete(activeCommands, p)
	if id := p.id; bgProcs[id] == p {
		p.expiry = time.AfterFunc(5*time.Minute, func() {
			bgMu.Lock()
			delete(bgProcs, id)
			bgMu.Unlock()
		})
	}
	close(p.finished)
}

func (p *bgProc) terminate(reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done || p.stopReason != "" {
		return nil
	}
	// The OS process and its pipe can finish before the reaper gets bgMu.
	// A late timer must not overwrite a natural exit or signal a stale group.
	select {
	case <-p.leaderDone:
		select {
		case <-p.readerDone:
			return nil
		default:
		}
	default:
	}
	if err := p.tree.Kill(); err != nil {
		return err
	}
	p.stopReason = reason
	return nil
}

func (p *bgProc) stop(reason string) error {
	if err := p.terminate(reason); err != nil {
		return err
	}
	select {
	case <-p.finished:
		return nil
	case <-time.After(3 * time.Second):
		return errors.New("进程仍未退出")
	}
}

// StopCommands shuts down the workspace's foreground and background trees.
// Signal all of them before waiting, with one shared shutdown deadline.
func StopCommands() {
	shutdownMu.Lock()
	defer shutdownMu.Unlock()
	bgMu.Lock()
	shuttingDown = true
	defer func() { bgMu.Lock(); shuttingDown = false; bgMu.Unlock() }()
	pending := make([]*bgProc, 0, len(activeCommands))
	for p := range activeCommands {
		pending = append(pending, p)
	}
	for _, p := range bgProcs {
		if p.expiry != nil {
			p.expiry.Stop()
		}
	}
	clear(bgProcs)
	bgMu.Unlock()
	for _, p := range pending {
		_ = p.terminate("工作区关闭")
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for _, p := range pending {
		select {
		case <-p.finished:
		case <-deadline.C:
			return
		}
	}
}

func lookupBg(args map[string]any) (*bgProc, string) {
	id, _ := args["id"].(string)
	if id == "" {
		return nil, "id 参数为空,请传 RunCommand 后台启动时返回的 id(形如 bash_1)"
	}
	bgMu.Lock()
	p := bgProcs[id]
	bgMu.Unlock()
	if p == nil {
		return nil, fmt.Sprintf("没有 id 为 %q 的后台进程(可能已结束并被清理)", id)
	}
	return p, ""
}

// statusLine 描述后台进程当前状态(运行中 / 已退出+退出码)。
func (p *bgProc) statusLine() string {
	p.mu.Lock()
	done, exitErr, reason := p.done, p.exitErr, p.stopReason
	p.mu.Unlock()
	if reason != "" {
		if !done {
			return fmt.Sprintf("[结束中] %s，%s", p.id, reason)
		}
		return fmt.Sprintf("[已退出] %s，%s", p.id, reason)
	}
	if !done {
		return fmt.Sprintf("[运行中] %s,已运行 %s", p.id, time.Since(p.startedAt).Round(time.Second))
	}
	if exitErr == nil {
		return fmt.Sprintf("[已退出] %s,退出码 0", p.id)
	}
	var ee *exec.ExitError
	if errors.As(exitErr, &ee) {
		return fmt.Sprintf("[已退出] %s,退出码 %d", p.id, ee.ExitCode())
	}
	return fmt.Sprintf("[已退出] %s,错误: %v", p.id, exitErr)
}

// BashOutput 读取后台进程自上次读取以来的新输出,并报告其状态。
func BashOutput(args map[string]any) ToolResult {
	p, errMsg := lookupBg(args)
	if p == nil {
		return ToolResult{Output: errMsg, Success: false}
	}
	out := p.buf.drain()
	if out == "" {
		out = "(暂无新输出)"
	}
	return ToolResult{Output: p.statusLine() + "\n" + out, Success: true}
}

// KillBash 结束后台进程(连同其子进程树),返回剩余输出,并从注册表移除。
// 进程若已自行退出,视为干净的 no-op(成功),不报"process already finished"。
func KillBash(args map[string]any) ToolResult {
	p, errMsg := lookupBg(args)
	if p == nil {
		return ToolResult{Output: errMsg, Success: false}
	}
	p.mu.Lock()
	alreadyDone := p.done
	p.mu.Unlock()

	if err := p.stop("KillBash 主动结束"); err != nil {
		return ToolResult{Output: fmt.Sprintf("结束 %s 时出错: %v", p.id, err)}
	}

	bgMu.Lock()
	if p.expiry != nil {
		p.expiry.Stop()
	}
	delete(bgProcs, p.id)
	bgMu.Unlock()

	tail := p.buf.drain()
	var msg string
	switch {
	case alreadyDone:
		msg = fmt.Sprintf("%s 已自行退出,已从列表移除。", p.id)
	default:
		msg = fmt.Sprintf("已结束 %s。", p.id)
	}
	if tail != "" {
		msg += "\n剩余输出:\n" + tail
	}
	return ToolResult{Output: msg, Success: true}
}

// toBool 把 LLM 传来的布尔参数归一(可能是 bool 或字符串)。
func toBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "true" || x == "1" || x == "yes"
	}
	return false
}
