package workflow

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 独立进程兜底：即使 WASM 中断失效，也不会挂住整个测试进程。
func TestRuntimeIsolation(t *testing.T) {
	if os.Getenv("AXON_WORKFLOW_TEST_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRuntimeIsolation$")
		cmd.Env = append(os.Environ(), "AXON_WORKFLOW_TEST_CHILD=1")
		out, err := cmd.CombinedOutput()
		if err != nil || strings.Contains(string(out), "private-output") {
			t.Fatalf("workflow child: %v, %v\n%s", err, ctx.Err(), out)
		}
		return
	}

	t.Chdir(t.TempDir())
	if err := os.WriteFile("host-marker", []byte("host"), 0600); err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{Executor: &mockExec{}}
	var logged string
	opts.OnLog = func(s string) { logged = s }
	run := func(ctx context.Context, body string) (string, error) {
		return Run(ctx, &Script{Name: "test", Source: "export default async function main() {" + body + "}"}, opts)
	}
	got, err := run(context.Background(), `
		console.log("private-output");
		std.err.puts("private-output\n");
		log("explicit");
		return "ok";
	`)
	if err != nil || got != "ok" || logged != "explicit" {
		t.Fatalf("isolated Run = %q, %v, log = %q", got, err, logged)
	}

	got, err = run(context.Background(), `return !!std.open("host-marker", "r");`)
	if !errors.Is(err, errWorkflowResource) {
		t.Fatalf("host file access = %q, %v", got, err)
	}
	got, err = run(context.Background(), `return new ArrayBuffer(80 * 1024 * 1024).byteLength;`)
	if err == nil || got != "" {
		t.Fatalf("oversized allocation = %q, %v", got, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var started time.Time
	opts.OnPhase = func(string) {
		started = time.Now()
		time.AfterFunc(50*time.Millisecond, cancel)
	}
	got, err = run(ctx, `phase("running"); for (let i = 0; i < 100000000; i++) {} return "late";`)
	if !errors.Is(err, context.Canceled) || got != "" || time.Since(started) > 2*time.Second {
		t.Fatalf("canceled Run = %q, %v after %v", got, err, time.Since(started))
	}

	ctx, cancelAgent := context.WithCancel(context.Background())
	defer cancelAgent()
	opts.Executor = ExecutorFunc(func(ctx context.Context, _ AgentCall) (string, error) {
		started = time.Now()
		time.AfterFunc(50*time.Millisecond, cancelAgent)
		<-ctx.Done()
		return "", ctx.Err()
	})
	got, err = run(ctx, `return await agent("wait");`)
	if !errors.Is(err, context.Canceled) || got != "" || time.Since(started) > 2*time.Second {
		t.Fatalf("canceled agent = %q, %v after %v", got, err, time.Since(started))
	}

	opts.ScriptTimeout = 100 * time.Millisecond
	started = time.Now()
	got, err = run(context.Background(), `os.sleep(3000);`)
	if !errors.Is(err, errWorkflowResource) || time.Since(started) > 2*time.Second {
		t.Fatalf("blocking sleep = %q, %v after %v", got, err, time.Since(started))
	}

	started = time.Now()
	got, err = run(context.Background(), `await Promise.resolve(); while(true) {}`)
	if !errors.Is(err, context.DeadlineExceeded) || got != "" || time.Since(started) > 2*time.Second {
		t.Fatalf("timed Run = %q, %v after %v", got, err, time.Since(started))
	}

	opts.Executor = ExecutorFunc(func(ctx context.Context, _ AgentCall) (string, error) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(200 * time.Millisecond):
			return "done", nil
		}
	})
	got, err = run(context.Background(), `return await agent("slow");`)
	if err != nil || got != "done" {
		t.Fatalf("Run after timeout = %q, %v", got, err)
	}
}
