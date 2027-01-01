package agent

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"axoncode/tools"
)

func TestGuardedToolCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		started, release := make(chan struct{}), make(chan struct{})
		diagnosed := false
		call := authorizedCall{ctx: ctx, tool: tools.Tool{Name: "Write", Executor: func(map[string]any) tools.ToolResult {
			close(started)
			<-release
			return tools.ToolResult{Success: true, Output: "late"}
		}}}
		result := make(chan tools.ToolResult, 1)
		go func() {
			result <- call.run(nil, func(context.Context, string) string { diagnosed = true; return "" })
		}()
		<-started
		cancel()
		synctest.Wait()
		select {
		case got := <-result:
			if got.Success || got.Output != context.Canceled.Error() {
				t.Error(got)
			}
		default:
			t.Error("still waiting for the executor after cancellation")
		}
		close(release)
		synctest.Wait()
		if diagnosed {
			t.Error("late success triggered diagnostics")
		}
	})
}

func TestGuardedToolTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tool := tools.Tool{Name: "Read", ExecuteContext: func(ctx context.Context, _ map[string]any) tools.ToolResult {
			<-ctx.Done()
			return tools.ToolResult{Success: true, Output: "late"}
		}}
		start := time.Now()
		got := runExecutorGuarded(t.Context(), &tool, nil)
		if got.Success || !strings.Contains(got.Output, "执行超时") || time.Since(start) != fsToolTimeout[tool.Name] {
			t.Fatal(got)
		}
	})
}

func TestGuardedToolCompletion(t *testing.T) {
	want := tools.ToolResult{Success: true, Output: "ok"}
	tool := tools.Tool{Name: "Read", Executor: func(map[string]any) tools.ToolResult { return want }}
	if got := runExecutorGuarded(t.Context(), &tool, nil); got != want {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tool.ExecuteContext = func(context.Context, map[string]any) tools.ToolResult {
		cancel()
		return want
	}
	if got := runExecutorGuarded(ctx, &tool, nil); got.Success || got.Output != context.Canceled.Error() {
		t.Fatal(got)
	}
}
