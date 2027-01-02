package tools

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"axoncode/internal/proctree"
)

// autoBackgroundBudget 是前台命令"还没退出就自动切后台"的预算时间。
// 对齐 claude-code 的 ASSISTANT_BLOCKING_BUDGET_MS(15s)设计 —— 主 agent 不该为单条命令
// 卡这么久;超 15s 仍在跑的命令大概率是 dev server / watch / 长构建,统一切到 bg 不杀进程,
// 模型继续推进,后续用 BashOutput / KillBash 接力。
//
// 设成 package-level var 而非 const,方便测试时调小(避免单测真等 15s)。
var autoBackgroundBudget = 15 * time.Second

// readerDrainGrace:进程退出后,最多再等输出管道收尾这么久,以抓全残余输出。
// 正常完成的命令几乎瞬间 EOF;若超过这点仍未 EOF,说明有后台子进程还占着输出
// (典型是命令里用 shell `&` 把 server / daemon 丢到了后台)→ 切到后台管理给句柄,
// 而不是干等。设成 var 便于测试调小。
var readerDrainGrace = 200 * time.Millisecond

// Start and register as one operation so shutdown cannot miss a new tree.
// Use a real pipe: Wait must report leader exit even if children hold stdout.
func startCommand(ctx context.Context, cmd *exec.Cmd, explicit bool) (*bgProc, error) {
	bgMu.Lock()
	defer bgMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if shuttingDown {
		return nil, context.Canceled
	}
	if explicit && !roomForBackground() {
		return nil, fmt.Errorf("后台命令达到 %d 个上限，请先用 KillBash 结束闲置命令", maxBackgroundCommands)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer pw.Close()
	cmd.Stdout, cmd.Stderr = pw, pw
	tree, err := proctree.Start(cmd)
	if err != nil {
		pr.Close()
		return nil, err
	}
	p := &bgProc{
		cmd: cmd, tree: tree, startedAt: time.Now(),
		leaderDone: make(chan struct{}), readerDone: make(chan struct{}), finished: make(chan struct{}),
	}
	activeCommands[p] = struct{}{}
	if explicit {
		p.register()
	}
	success, _ := ctx.Value(commandTurnKey{}).(*atomic.Bool)
	p.stopCancel = context.AfterFunc(ctx, func() {
		reason := "本轮已取消"
		if success != nil && success.Load() {
			if explicit {
				return
			}
			reason = "本轮结束"
		} else if ctx.Err() == context.DeadlineExceeded {
			reason = "任务超时"
		}
		_ = p.terminate(reason)
	})
	go func() { _, _ = io.Copy(&p.buf, pr); pr.Close(); close(p.readerDone) }()
	go p.reap()
	return p, nil
}

// backgroundHandoffResult 是"前台命令被切到后台"统一的返回文案(15s 预算到期 / 进程退出但
// 仍有后台子进程占着输出两种路径共用)。
func backgroundHandoffResult(id, reason string, seconds int, deadline time.Time) ToolResult {
	return ToolResult{Success: true, Output: fmt.Sprintf(
		"%s，已**切到后台**。\n句柄 id: %s\n"+
			"原超时从命令启动时计算（timeout=%ds，截止 %s）。到期、本轮结束或取消时，命令会自动停止。\n"+
			"用 BashOutput(id=%q) 查看输出和退出原因，用 KillBash(id=%q) 提前结束。需要跨轮运行的服务请显式传 run_in_background: true。",
		reason, id, seconds, deadline.Format(time.RFC3339), id, id)}
}

// RunCommand 执行 shell 命令并返回输出。
// 参数:
//
//	command            (string) 要执行的命令
//	cwd                (string, 可选) 工作目录
//	timeout            (int,    可选) 超时秒数,默认 60(自动转后台后仍生效)
//	run_in_background  (bool,   可选) true → 直接走后台路径,立即返回句柄
//
// 前台路径行为:
//  1. 在 autoBackgroundBudget(15s)内退出 → 正常返回 stdout/stderr
//  2. 超 15s 仍在跑 + 不是 sleep 类 → 自动接管到后台,返回句柄(进程不杀,继续跑)
//  3. sleep 等"用户明确要等"的命令 → 不自动 bg,跑到 timeout 才算超时
func RunCommand(args map[string]any) ToolResult {
	return RunCommandContext(context.Background(), args)
}

// RunCommandContext keeps temporary commands bound to the enclosing turn.
func RunCommandContext(ctx context.Context, args map[string]any) ToolResult {
	if err := ctx.Err(); err != nil {
		return ToolResult{Output: err.Error()}
	}
	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" {
		return ToolResult{Output: "错误: command 参数为空", Success: false}
	}
	// 沙箱预检(前台/后台同一入口,这里一处覆盖):当前模式策略不放行就拒掉,不执行。
	if err := SandboxCheck(command); err != nil {
		return ToolResult{Output: "🛡️ " + err.Error(), Success: false}
	}
	cwd, _ := args["cwd"].(string)

	explicit := toBool(args["run_in_background"])
	cmd, err := sandboxCmd(command, cwd)
	if err != nil {
		return ToolResult{Output: "沙箱启动失败: " + err.Error()}
	}
	p, err := startCommand(ctx, cmd, explicit)
	if err != nil {
		return ToolResult{Output: "启动失败: " + err.Error()}
	}
	if explicit {
		return ToolResult{Output: fmt.Sprintf("已在后台启动 (id: %s)。服务可能尚未就绪，请稍后用 BashOutput 查看输出或检查服务。闲置进程会占用后台名额（上限 %d 个），用完请用 KillBash 结束。", p.id, maxBackgroundCommands), Success: true}
	}
	timeout := toInt(args["timeout"], 60)
	if timeout <= 0 {
		timeout = 60
	}
	return p.waitForeground(ctx, command, timeout)
}

func (p *bgProc) waitForeground(ctx context.Context, command string, seconds int) ToolResult {
	deadline := p.startedAt.Add(time.Duration(seconds) * time.Second)
	timeoutReason := fmt.Sprintf("命令超时（%ds）", seconds)
	timeout := time.NewTimer(time.Until(deadline))
	defer timeout.Stop()
	handoff := time.NewTimer(autoBackgroundBudget)
	defer handoff.Stop()
	var auto <-chan time.Time
	if isAutoBackgroundAllowed(command) {
		auto = handoff.C
	}
	leader := p.leaderDone
	reason := fmt.Sprintf("命令前台跑了 %s 仍未退出", autoBackgroundBudget)
	for {
		select {
		case <-ctx.Done():
			_ = p.stop("本轮已取消")
			return ToolResult{Output: p.buf.drain() + "\n" + ctx.Err().Error()}
		case <-timeout.C:
			_ = p.stop(timeoutReason)
			return ToolResult{Output: p.buf.drain() + fmt.Sprintf("\n超时(%ds)", seconds)}
		case <-p.finished:
			if ctx.Err() != nil {
				return ToolResult{Output: ctx.Err().Error()}
			}
			return formatForegroundResult(p.buf.drain(), p.exitErr)
		case <-leader:
			leader = nil
			handoff.Reset(readerDrainGrace)
			auto = handoff.C
			reason = "命令已返回,但仍有子进程在后台占用输出"
		case <-auto:
			bgMu.Lock()
			if _, running := activeCommands[p]; !running {
				bgMu.Unlock()
				return formatForegroundResult(p.buf.drain(), p.exitErr)
			}
			if shuttingDown || ctx.Err() != nil {
				bgMu.Unlock()
				_ = p.stop("本轮已取消")
				return ToolResult{Output: context.Canceled.Error()}
			}
			if !roomForBackground() {
				bgMu.Unlock()
				_ = p.stop("后台命令达到上限")
				return ToolResult{Output: "后台命令达到上限，已停止本次命令"}
			}
			p.register()
			// Handoff changes visibility only. The original timeout and cancellation remain active.
			p.timeout = time.AfterFunc(time.Until(deadline), func() { _ = p.terminate(timeoutReason) })
			bgMu.Unlock()
			return backgroundHandoffResult(p.id, reason, seconds, deadline)
		}
	}
}

// formatForegroundResult 把完成态的 cmd 输出 + exit 错误整理成 ToolResult。
// 保持跟历史行为一致:无输出兜底"(无输出)",超 16KB 截断尾部。
func formatForegroundResult(out string, err error) ToolResult {
	if err != nil {
		if out != "" {
			out += "\n"
		}
		return ToolResult{Output: out + fmt.Sprintf("[exit] %v", err), Success: false}
	}
	if out == "" {
		out = "(无输出)"
	}
	const maxOut = 16 * 1024
	if len(out) > maxOut {
		out = out[:maxOut] + "\n... (输出被截断)"
	}
	return ToolResult{Output: out, Success: true}
}

// isAutoBackgroundAllowed 判断命令是否允许在超 autoBackgroundBudget 时自动切后台。
// 当前只排除 `sleep`(对齐 claude-code 的 DISALLOWED_AUTO_BACKGROUND_COMMANDS=['sleep']):
// `sleep N` 本身的语义就是"等 N 秒",切到 bg 反而破坏意图;让它跑到 timeout 才算超时即可。
//
// 取命令首个 token —— 简单可靠,不做 shell parse(那是误伤温床)。
func isAutoBackgroundAllowed(command string) bool {
	s := strings.TrimSpace(command)
	if s == "" {
		return false
	}
	end := len(s)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == ';' || c == '&' || c == '|' {
			end = i
			break
		}
	}
	return s[:end] != "sleep"
}
