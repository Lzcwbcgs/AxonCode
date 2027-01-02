package tools

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

func longCommand() string {
	if runtime.GOOS == "windows" {
		return "ping -n 20 127.0.0.1"
	}
	return "echo started; sleep 20"
}

func TestCancelAfterAutoHandoff(t *testing.T) {
	withShortAutoBgBudget(t, 50*time.Millisecond)
	t.Cleanup(StopCommands)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := RunCommandContext(ctx, map[string]any{"command": longCommand()})
	if !r.Success {
		t.Fatal(r.Output)
	}
	args := map[string]any{"id": extractID(t, r.Output)}
	if !strings.Contains(r.Output, "timeout=60s") || !strings.Contains(r.Output, "本轮结束") || !strings.Contains(r.Output, "截止") {
		t.Errorf("missing handoff policy: %s", r.Output)
	}
	defer KillBash(args)
	p, err := lookupBg(args)
	if p == nil {
		t.Fatal(err)
	}
	cancel()
	waitForCommandExit(t, p)
	if out := BashOutput(args).Output; !strings.Contains(out, "取消") {
		t.Errorf("missing cancellation reason: %s", out)
	}
}

func waitForCommandExit(t *testing.T, p *bgProc) {
	t.Helper()
	select {
	case <-p.finished:
	case <-time.After(3 * time.Second):
		t.Fatal("command or a child holding its output pipe survived cancellation")
	}
}

func TestBackgroundLifetime(t *testing.T) {
	useWorkspace(t, t.TempDir())
	t.Cleanup(StopCommands)
	for _, success := range []bool{false, true} {
		ctx, cancel := context.WithCancel(WithCommandTurn(t.Context()))
		r := RunCommandContext(ctx, map[string]any{"command": longCommand(), "run_in_background": true})
		if !r.Success {
			cancel()
			t.Fatal(r.Output)
		}
		if !strings.Contains(r.Output, "16") || !strings.Contains(r.Output, "就绪") {
			t.Errorf("missing service guidance: %s", r.Output)
		}
		id := extractID(t, r.Output)
		args := map[string]any{"id": id}
		p, msg := lookupBg(args)
		if p == nil {
			cancel()
			t.Fatal(msg)
		}
		if success {
			CompleteCommandTurn(ctx)
		}
		cancel()
		if success {
			select {
			case <-p.finished:
				t.Fatal("service stopped on success")
			case <-time.After(150 * time.Millisecond):
			}
		}
		if !success {
			waitForCommandExit(t, p)
		}
		StopCommands()
		waitForCommandExit(t, p)
		if BashOutput(args).Success {
			t.Fatal("stale handle after shutdown")
		}
	}
}

func TestAutoHandoffKeepsDeadline(t *testing.T) {
	withShortAutoBgBudget(t, 50*time.Millisecond)
	t.Cleanup(StopCommands)
	r := RunCommandContext(t.Context(), map[string]any{"command": longCommand(), "timeout": 1})
	if !r.Success {
		t.Fatal(r.Output)
	}
	if !strings.Contains(r.Output, "timeout=1s") {
		t.Errorf("missing custom deadline: %s", r.Output)
	}
	args := map[string]any{"id": extractID(t, r.Output)}
	p, msg := lookupBg(args)
	if p == nil {
		t.Fatal(msg)
	}
	waitForCommandExit(t, p)
	if out := BashOutput(args).Output; !strings.Contains(out, "超时") || !strings.Contains(out, "1s") {
		t.Errorf("missing deadline reason: %s", out)
	}
	if time.Since(p.startedAt) < time.Second {
		t.Fatal("command terminated before deadline")
	}
}

func TestBackgroundQuota(t *testing.T) {
	withShortAutoBgBudget(t, 50*time.Millisecond)
	StopCommands()
	// Fill the registry without launching sixteen services.
	bgMu.Lock()
	for range maxBackgroundCommands {
		p := &bgProc{}
		p.register()
		activeCommands[p] = struct{}{}
	}
	bgMu.Unlock()
	t.Cleanup(func() {
		bgMu.Lock()
		for id, p := range bgProcs {
			if p.cmd == nil {
				delete(activeCommands, p)
				delete(bgProcs, id)
			}
		}
		bgMu.Unlock()
		StopCommands()
	})
	for _, explicit := range []bool{true, false} {
		r := RunCommandContext(t.Context(), map[string]any{"command": longCommand(), "run_in_background": explicit})
		if r.Success || !strings.Contains(r.Output, "上限") {
			t.Fatal(r.Output)
		}
		bgMu.Lock()
		live := len(activeCommands)
		bgMu.Unlock()
		if live != maxBackgroundCommands {
			t.Fatalf("untracked overflow: %d", live)
		}
	}
}

func TestAutoHandoffEndsWithSuccessfulTurn(t *testing.T) {
	withShortAutoBgBudget(t, 50*time.Millisecond)
	t.Cleanup(StopCommands)
	ctx, cancel := context.WithCancel(WithCommandTurn(t.Context()))
	defer cancel()
	r := RunCommandContext(ctx, map[string]any{"command": longCommand()})
	if !r.Success {
		t.Fatal(r.Output)
	}
	args := map[string]any{"id": extractID(t, r.Output)}
	p, msg := lookupBg(args)
	if p == nil {
		t.Fatal(msg)
	}
	CompleteCommandTurn(ctx)
	cancel()
	waitForCommandExit(t, p)
	if out := BashOutput(args).Output; !strings.Contains(out, "本轮结束") {
		t.Fatal(out)
	}
}

func TestNaturalBackgroundExitKeepsCode(t *testing.T) {
	useWorkspace(t, t.TempDir())
	t.Cleanup(StopCommands)
	r := RunCommandContext(t.Context(), map[string]any{"command": "exit 7", "run_in_background": true})
	if !r.Success {
		t.Fatal(r.Output)
	}
	args := map[string]any{"id": extractID(t, r.Output)}
	p, msg := lookupBg(args)
	if p == nil {
		t.Fatal(msg)
	}
	waitForCommandExit(t, p)
	if err := p.terminate("迟到的超时"); err != nil {
		t.Fatal(err)
	}
	if out := BashOutput(args).Output; !strings.Contains(out, "退出码 7") {
		t.Fatal(out)
	}
}
