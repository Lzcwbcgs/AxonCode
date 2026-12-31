package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"axoncode/workflow"
)

func workflowTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestWorkflowJournal_WorkspaceIsolation(t *testing.T) {
	home, a, b := workflowTestHome(t), t.TempDir(), t.TempDir()
	t.Setenv("AXONCODE_LSP", "off")
	// 两个工作区加载同一份全局子脚本，父子各有一个已完成步骤。
	_, err := workflow.Save(filepath.Join(home, ".axoncode", "workflows"), "child",
		`export default async function main() { return await agent("child"); }`, false)
	if err != nil {
		t.Fatal(err)
	}
	script := &workflow.Script{Name: "parent", Source: `export default async function main(args) {
  const first = await agent("first");
  const child = await workflow("child", args);
  log("checkpoint");
  return [first, child, await agent("last")].join(",");
}`}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":"result-%d"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", calls.Add(1))
	}))
	defer srv.Close()
	cfg := ModelConfig{Flash: ModelEntry{BaseURL: srv.URL, Model: "test", ContextWindow: 20000, MaxTokens: 1024}}
	run := func(workspace string, interrupt bool) (string, error) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		return runWorkflowWithProgress(ctx, cfg, AgentMode_Auto, workspace, "", script, map[string]int{"x": 1}, func(s string) {
			if interrupt && strings.Contains(s, "checkpoint") {
				cancel()
			}
		}, func(Event) {})
	}
	if _, err := run(a, true); !errors.Is(err, context.Canceled) || calls.Load() != 2 {
		t.Fatalf("interrupt A: err=%v, calls=%d", err, calls.Load())
	}
	if got, err := run(b, false); err != nil || got != "result-3,result-4,result-5" {
		t.Fatalf("fresh B: got %q, err=%v, calls=%d", got, err, calls.Load())
	}
	if got, err := run(a, false); err != nil || got != "result-1,result-2,result-6" {
		t.Fatalf("resume A: got %q, err=%v, calls=%d", got, err, calls.Load())
	}
	if got, err := run(a, false); err != nil || got != "result-7,result-8,result-9" {
		t.Fatalf("fresh A after success: got %q, err=%v", got, err)
	}
}

func TestWorkflowJournal_WorkspaceAliases(t *testing.T) {
	workflowTestHome(t)
	base := t.TempDir()
	t.Chdir(base)
	workspace := filepath.Join(base, "Project")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	script := &workflow.Script{Name: "report", Source: "source"}
	j, _, _ := openWorkflowJournal(workspace, script, nil)
	j.Put(0, "saved")
	check := func(alias string) {
		t.Helper()
		resumed, _, _ := openWorkflowJournal(alias, script, nil)
		if got, ok := resumed.Get(0); !ok || got != "saved" {
			t.Errorf("alias %q: got %q, %v", alias, got, ok)
		}
	}
	check("./Project/../Project/")
	if err := os.Mkdir("project", 0o700); err == nil {
		// 区分大小写的卷允许两份同名不同大小写的工作区并存。
		if _, count, persisted := openWorkflowJournal("project", script, nil); !persisted || count != 0 {
			t.Fatalf("distinct workspace: persisted=%v, count=%d", persisted, count)
		}
	} else if os.IsExist(err) {
		check("project")
		if runtime.GOOS == "windows" {
			check(strings.ToUpper(workspace))
		}
	} else {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "alias", workspace).CombinedOutput(); err != nil {
			t.Fatalf("create junction: %v: %s", err, out)
		}
	} else if err := os.Symlink(workspace, "alias"); err != nil {
		t.Fatal(err)
	}
	check("alias")
}

func TestWorkflowJournal_UnknownIdentityStaysInMemory(t *testing.T) {
	home, workspace := workflowTestHome(t), t.TempDir()
	script := &workflow.Script{Name: "report", Source: "source"}
	for _, tc := range []struct {
		root string
		args any
	}{
		{"", nil},
		{filepath.Join(workspace, "missing"), nil},
		{workspace, make(chan int)},
	} {
		j, count, persisted := openWorkflowJournal(tc.root, script, tc.args)
		if persisted || count != 0 {
			t.Fatalf("unexpected disk cache: persisted=%v, count=%d", persisted, count)
		}
		j.Put(0, "local")
		if got, ok := j.Get(0); !ok || got != "local" {
			t.Fatalf("in-memory result = %q, %v", got, ok)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".axoncode", "workflows", ".journal")); !os.IsNotExist(err) {
		t.Fatalf("unexpected journal directory: %v", err)
	}
}

func TestWorkflowJournal_IgnoreUnscopedLegacyFile(t *testing.T) {
	home, workspace := workflowTestHome(t), t.TempDir()
	script := &workflow.Script{Name: "report", Source: "source"}
	dir := filepath.Join(home, ".axoncode", "workflows", ".journal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	argsHash := sha256.Sum256([]byte("null"))
	scriptHash := sha256.Sum256([]byte(script.Source))
	legacy := filepath.Join(dir, fmt.Sprintf("report.%x.jsonl", argsHash[:4]))
	data := fmt.Sprintf(`{"script_hash":"%x"}
{"seq":0,"result":"unknown workspace"}
`, scriptHash[:8])
	if err := os.WriteFile(legacy, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	j, count, persisted := openWorkflowJournal(workspace, script, nil)
	if !persisted || count != 0 {
		t.Fatalf("new journal: persisted=%v count=%d", persisted, count)
	}
	j.Discard()
	if got, err := os.ReadFile(legacy); err != nil || string(got) != data {
		t.Fatalf("legacy file changed: %q, %v", got, err)
	}
}

func TestWorkflowJournal_RepairTailBeforeAppend(t *testing.T) {
	workflowTestHome(t)
	for _, tc := range []struct {
		name, tail string
		complete   bool
	}{
		{"partial JSON", `{"seq":1,"result":"par`, false},
		{"missing newline", `{"seq":1,"result":"complete"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			script := &workflow.Script{Name: "report", Source: "source"}
			open := func() *workflowJournal {
				t.Helper()
				j, _, persisted := openWorkflowJournal(workspace, script, nil)
				if !persisted {
					t.Fatal("journal not persisted")
				}
				return j
			}
			j := open()
			j.Put(0, "first")
			data, err := os.ReadFile(j.path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(j.path, append(data, tc.tail...), 0o600); err != nil {
				t.Fatal(err)
			}
			open().Put(2, "new")
			reloaded := open()
			if got, ok := reloaded.Get(1); ok != tc.complete || (ok && got != "complete") {
				t.Fatalf("tail after repair = %q, %v", got, ok)
			}
			for seq, want := range map[int]string{0: "first", 2: "new"} {
				if got, ok := reloaded.Get(seq); !ok || got != want {
					t.Errorf("Get(%d) = %q, %v", seq, got, ok)
				}
			}
		})
	}
}

func TestWorkflowJournal_PersistReloadResume(t *testing.T) {
	workflowTestHome(t)
	workspace := t.TempDir()
	script := &workflow.Script{Name: "j", Source: `export const meta={name:"j"}; export default async function main(){}`}
	args := map[string]string{"v": "1"}

	// 第一次:新建,写两条结果。
	j1, cached, _ := openWorkflowJournal(workspace, script, args)
	if cached != 0 {
		t.Fatalf("全新应 cached=0, got %d", cached)
	}
	j1.Put(0, "r0")
	j1.Put(1, "r1")

	// 重载(模拟下次重跑):应 resume 出 2 条。
	j2, cached, _ := openWorkflowJournal(workspace, script, args)
	if cached != 2 {
		t.Fatalf("重载应 cached=2, got %d", cached)
	}
	if r, ok := j2.Get(1); !ok || r != "r1" {
		t.Fatalf("Get(1) = %q,%v", r, ok)
	}
}

func TestWorkflowJournal_InterleavedScriptVersions(t *testing.T) {
	workflowTestHome(t)
	workspace := t.TempDir()
	v1 := &workflow.Script{Name: "report", Source: "first version"}
	v2 := &workflow.Script{Name: "report", Source: "second version"}
	first, _, _ := openWorkflowJournal(workspace, v1, nil)
	first.Put(0, "old-0")
	second, cached, persisted := openWorkflowJournal(workspace, v2, nil)
	if !persisted || cached != 0 {
		t.Fatalf("new version: persisted=%v, cached=%d", persisted, cached)
	}
	second.Put(0, "new-0")
	first.Put(1, "old-1")

	resumed, count, _ := openWorkflowJournal(workspace, v2, nil)
	if got, ok := resumed.Get(0); count != 1 || !ok || got != "new-0" {
		t.Errorf("second version: count=%d, first step=%q, %v", count, got, ok)
	}
	resumed.Discard()
	original, count, _ := openWorkflowJournal(workspace, v1, nil)
	if got, ok := original.Get(1); count != 2 || !ok || got != "old-1" {
		t.Errorf("first version after second completed: count=%d, second step=%q, %v", count, got, ok)
	}
}

func TestWorkflowJournal_RemovedDuringRun(t *testing.T) {
	workflowTestHome(t)
	workspace := t.TempDir()
	script := &workflow.Script{Name: "report", Source: "source"}
	j, _, _ := openWorkflowJournal(workspace, script, nil)
	if err := os.Remove(j.path); err != nil {
		t.Fatal(err)
	}
	child := j.child(0, &workflow.Script{Name: "child"}, nil)
	child.Put(0, "local")
	if got, ok := child.Get(0); !ok || got != "local" || !os.IsNotExist(j.writeErr) {
		t.Fatalf("child result=%q, ok=%v, shared write error=%v", got, ok, j.writeErr)
	}
	// 新实例创建了同路径日志。旧实例发现删除后不应继续写入或清理它。
	next, _, _ := openWorkflowJournal(workspace, script, nil)
	next.Put(0, "new")
	j.Put(0, "old")
	j.Discard()
	reloaded, _, _ := openWorkflowJournal(workspace, script, nil)
	if got, ok := reloaded.Get(0); !ok || got != "new" {
		t.Fatalf("new journal after old run finished = %q, %v", got, ok)
	}
}

func TestWorkflowJournal_RepairStructuredStep(t *testing.T) {
	workflowTestHome(t)
	workspace := t.TempDir()
	script := &workflow.Script{Name: "repair", Source: `export default async function main() {
  const result = await agent("check", {schema: {type:"object", required:["n"], properties:{n:{type:"integer"}}}});
  throw new Error("interrupt after " + result.n);
}`}
	journal, _, persisted := openWorkflowJournal(workspace, script, nil)
	if !persisted {
		t.Fatal("journal was not persisted")
	}
	const old = `{"n":"old"}`
	journal.Put(0, old)
	var calls atomic.Int32
	url := sseServer(t, func(w http.ResponseWriter, _ func(), _ <-chan struct{}) {
		finish := "tool_calls"
		if calls.Add(1) <= maxBadOutputRetries+1 {
			finish = "length" // JSON 恰好完整也不能接受
		}
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"structured_output","arguments":"{\"n\":7}"}}]},"finish_reason":%q}]}`+"\n\ndata: [DONE]\n\n", finish)
	})
	cfg := ModelConfig{Flash: ModelEntry{BaseURL: url, Model: "test", ContextWindow: 65536}}
	// 失败不覆盖旧条目，下一次重算成功后保留新值，再次续跑无需请求模型。
	for i, want := range []string{old, `{"n":7}`, `{"n":7}`} {
		_, err := runWorkflowWithProgress(t.Context(), cfg, AgentMode_Auto, workspace, "", script, nil, func(string) {}, func(Event) {})
		if err == nil || (i > 0 && !strings.Contains(err.Error(), "interrupt after 7")) {
			t.Fatalf("run %d: %v", i, err)
		}
		reloaded, _, _ := openWorkflowJournal(workspace, script, nil)
		if got, ok := reloaded.Get(0); !ok || got != want {
			t.Fatalf("run %d: cached %q, want %q", i, got, want)
		}
	}
	if calls.Load() != maxBadOutputRetries+2 {
		t.Fatalf("model calls = %d", calls.Load())
	}
}

func TestWorkflowJournal_InterruptedParallelCanResume(t *testing.T) {
	workflowTestHome(t)
	workspace := t.TempDir()
	script := &workflow.Script{Name: "interrupted-parallel", Source: `export default async function main() {
  const first = await agent("first");
  const second = await parallel([() => agent("second")]);
  return JSON.stringify([first, second[0]]);
}`}
	journal, _, persisted := openWorkflowJournal(workspace, script, nil)
	if !persisted {
		t.Fatal("journal was not persisted")
	}
	journal.Put(0, "saved")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	emitText := func(string) { cancel() }
	emitEvent := func(Event) {}
	got, err := runWorkflowWithProgress(ctx, ModelConfig{}, AgentMode_Auto, workspace, "", script, nil, emitText, emitEvent)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %q, %v; want context.Canceled", got, err)
	}
	reloaded, count, persisted := openWorkflowJournal(workspace, script, nil)
	if !persisted || count != 1 {
		t.Fatalf("journal after cancellation: persisted=%v, count=%d", persisted, count)
	}
	if value, ok := reloaded.Get(0); !ok || value != "saved" {
		t.Fatalf("saved checkpoint = %q, %v", value, ok)
	}
	var calls int
	got, err = workflow.Run(context.Background(), script, workflow.RunOptions{
		Results: reloaded,
		Executor: workflow.ExecutorFunc(func(_ context.Context, call workflow.AgentCall) (string, error) {
			calls++
			return "resumed:" + call.Prompt, nil
		}),
	})
	if err != nil || got != `["saved","resumed:second"]` || calls != 1 {
		t.Fatalf("resumed Run = %q, %v, calls=%d", got, err, calls)
	}
}

func TestWorkflowJournal_CancelRunningParallelAndResume(t *testing.T) {
	workflowTestHome(t)
	workspace := t.TempDir()
	t.Setenv("AXONCODE_LSP", "off")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var calls atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			stop()
			<-release
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"finished"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer func() { close(release); srv.Close() }()
	cfg := ModelConfig{Flash: ModelEntry{BaseURL: srv.URL, Model: "test", ContextWindow: 20000, MaxTokens: 1024}}
	script := &workflow.Script{Name: "running-parallel", Source: `export default async function main() {
  const first = await agent("first");
  const second = await parallel([() => agent("second")]);
  return JSON.stringify([first, second[0]]);
}`}
	got, err := runWorkflowWithProgress(ctx, cfg, AgentMode_Auto, workspace, "", script, nil, func(string) {}, func(Event) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %q, %v; want context.Canceled", got, err)
	}
	journal, count, persisted := openWorkflowJournal(workspace, script, nil)
	if !persisted || count != 1 {
		t.Fatalf("journal after cancellation: persisted=%v, count=%d", persisted, count)
	}
	if value, ok := journal.Get(0); !ok || value != "finished" {
		t.Fatalf("completed checkpoint = %q, %v", value, ok)
	}
	resumeCalls := 0
	got, err = workflow.Run(context.Background(), script, workflow.RunOptions{
		Results: journal,
		Executor: workflow.ExecutorFunc(func(_ context.Context, call workflow.AgentCall) (string, error) {
			resumeCalls++
			return "resumed:" + call.Prompt, nil
		}),
	})
	if err != nil || got != `["finished","resumed:second"]` || resumeCalls != 1 {
		t.Fatalf("resumed Run = %q, %v, calls=%d", got, err, resumeCalls)
	}
}

func TestWorkflowJournal_DiscardAndArgsIsolation(t *testing.T) {
	home, workspace := workflowTestHome(t), t.TempDir()
	script := &workflow.Script{Name: "j", Source: `export const meta={name:"j"};`}

	jA, _, _ := openWorkflowJournal(workspace, script, map[string]int{"a": 1})
	jA.Put(0, "ra")
	_, cached, _ := openWorkflowJournal(workspace, script, map[string]int{"a": 2}) // 不同 args → 独立 journal
	if cached != 0 {
		t.Fatalf("不同 args 应独立(cached=0), got %d", cached)
	}

	// Discard 后文件应消失,重载 cached=0。
	jA.Discard()
	if _, err := os.Stat(jA.path); !os.IsNotExist(err) {
		t.Fatalf("Discard 后 journal 文件应被删:%v", err)
	}
	jA2, cached, _ := openWorkflowJournal(workspace, script, map[string]int{"a": 1})
	if cached != 0 {
		t.Fatalf("Discard 后重载应 cached=0, got %d", cached)
	}
	// journal 应落在 ~/.axoncode/workflows/.journal/v2/ 下
	if filepath.Dir(jA2.path) != filepath.Join(home, ".axoncode", "workflows", ".journal", "v2") {
		t.Fatalf("journal 路径不对: %s", jA2.path)
	}
}
