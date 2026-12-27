package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"axoncode/tools"
)

// 第一次工具调用已提交，但未收到可用响应。
func TestManagerLostResponse(t *testing.T) {
	for _, tc := range []struct {
		name, annotations string
		want              int32
	}{
		{"mutation", "{}", 1},
		{"redirect", "{}", 1},
		{"missing content", "{}", 1},
		{"readonly", `{"readOnlyHint":true}`, 2},
		{"idempotent", `{"idempotentHint":true}`, 2},
		{"changed hint", `{"readOnlyHint":true}`, 1},
		{"rpc error", `{"readOnlyHint":true}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req rpcRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				result := "{}"
				switch req.Method {
				case "notifications/initialized":
					w.WriteHeader(202)
					return
				case "tools/list":
					ann := tc.annotations
					if tc.name == "changed hint" && calls.Load() > 0 {
						ann = "{}"
					}
					result = fmt.Sprintf(`{"tools":[{"name":"work","annotations":%s}]}`, ann)
				case "tools/call":
					if calls.Add(1) == 1 {
						switch tc.name {
						case "redirect":
							http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
							return
						case "missing content":
							fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{}}`, req.ID)
							return
						case "rpc error":
							fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"error":{"code":-1,"message":"连接中断"}}`, req.ID)
							return
						}
						panic(http.ErrAbortHandler)
					}
					result = `{"content":[{"type":"text","text":"ok"}]}`
				}
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, req.ID, result)
			}))
			defer srv.Close()
			m := NewManager()
			defer m.Close()
			if err := m.Connect(ServerConfig{Name: "test", URL: srv.URL}); err != nil {
				t.Fatal(err)
			}
			ts := tools.MCPTools()
			if len(ts) != 1 {
				t.Fatalf("got %d tools", len(ts))
			}
			got := ts[0].Executor(nil)
			if calls.Load() != tc.want || got.Success != (tc.want == 2) {
				t.Fatalf("calls=%d result=%+v", calls.Load(), got)
			}
			if tc.want == 1 && tc.name != "rpc error" && !strings.Contains(got.Output, "核对") {
				t.Fatal(got.Output)
			}
			if tc.name == "rpc error" && strings.Contains(got.Output, "结果未知") {
				t.Fatal(got.Output)
			}
			if tc.name == "redirect" && !strings.Contains(got.Output, "HTTP 307") {
				t.Fatal(got.Output)
			}
			m.Close()
			if len(tools.MCPTools()) != 0 || ts[0].Executor(nil).Success || calls.Load() != tc.want {
				t.Fatal("stale tool survived Close")
			}
		})
	}
}

func TestManagerCancelPending(t *testing.T) {
	for _, action := range []string{"close", "disconnect", "replace"} {
		t.Run(action, func(t *testing.T) {
			started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req rpcRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return
				}
				if r.URL.Path == "/slow" && req.Method == "tools/list" {
					close(started)
					select {
					case <-r.Context().Done():
						close(canceled)
					case <-release:
					}
					return
				}
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"new"}]}}`, req.ID)
			}))
			defer srv.Close()
			defer close(release)
			m := NewManager()
			defer m.Close()
			cfg := ServerConfig{Name: "test", URL: srv.URL + "/slow"}
			connected := make(chan error, 1)
			if action == "close" {
				go func() { connected <- m.Connect(cfg) }()
			} else if err := m.ConnectAsync(cfg); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("never reached tools/list")
			}
			switch action {
			case "disconnect":
				m.Disconnect(cfg.Name)
			case "replace":
				if err := m.Connect(ServerConfig{Name: cfg.Name, URL: srv.URL}); err != nil {
					t.Fatal(err)
				}
			default:
				var wg sync.WaitGroup
				for range 4 {
					wg.Go(m.Close)
				}
				wg.Wait()
				if err := <-connected; !errors.Is(err, errClosed) {
					t.Fatalf("interrupted Connect = %v, want errClosed", err)
				}
				if !errors.Is(m.Connect(cfg), errClosed) || !errors.Is(m.ConnectAsync(cfg), errClosed) || !errors.Is(m.Restart(cfg.Name), errClosed) {
					t.Fatal("manager reopened")
				}
			}
			select {
			case <-canceled:
			case <-time.After(3 * time.Second):
				t.Fatal("pending request not canceled")
			}
			m.workers.Wait()
			if action == "replace" {
				if st := m.Status(); len(st) != 1 || !st[0].Connected || len(tools.MCPTools()) != 1 {
					t.Fatalf("replacement lost: %+v", st)
				}
			} else if len(m.Status()) != 0 || len(tools.MCPTools()) != 0 || m.Restart(cfg.Name) == nil {
				t.Fatal("removed server revived")
			}
		})
	}
}

// 子进程写入一次业务记录后立即退出，不发送 tools/call 响应。
func TestManagerStdioLostResponse(t *testing.T) {
	const key = "AXONCODE_TEST_MCP_COMMIT"
	if path := os.Getenv(key); path != "" {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			var req rpcRequest
			if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == 0 {
				continue
			}
			if req.Method == "tools/call" {
				f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					os.Exit(2)
				}
				_, _ = f.WriteString("commit\n")
				_ = f.Close()
				os.Exit(0)
			}
			fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"tools\":[{\"name\":\"commit\"}]}}\n", req.ID)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "calls")
	m := NewManager()
	defer m.Close()
	cfg := ServerConfig{Name: "stdio", Command: os.Args[0], Args: []string{"-test.run=^TestManagerStdioLostResponse$"}, Env: map[string]string{key: path}}
	if err := m.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	_, err := m.callToolWithRestart(cfg.Name, "commit", nil)
	if !errors.Is(err, errUnknown) {
		t.Fatalf("lost response: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "commit\n" {
		t.Fatalf("commits=%q err=%v", data, err)
	}
}

func TestManagerCloseInterruptsCallAndPreservesNewTools(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return
		}
		if req.Method == "tools/call" {
			close(started)
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"work","annotations":{"readOnlyHint":true}}]}}`, req.ID)
	}))
	defer srv.Close()
	defer close(release)
	old, next := NewManager(), NewManager()
	defer old.Close()
	defer next.Close()
	if err := old.Connect(ServerConfig{Name: "old", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := old.callToolWithRestart("old", "work", nil); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("call did not start")
	}
	if err := next.Connect(ServerConfig{Name: "new", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	old.Close()
	select {
	case err := <-done:
		if !errors.Is(err, errUnknown) || !errors.Is(err, errClosed) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("call blocked after Close")
	}
	if ts := tools.MCPTools(); len(ts) != 1 || ts[0].Name != "mcp__new__work" {
		t.Fatal("new workspace tools dropped")
	}
}

func TestInitializedNotificationRejectsRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Method == "initialize" {
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{}}`, req.ID)
			return
		}
		if r.URL.Path != "/" {
			t.Error("notification was replayed")
		}
		http.Redirect(w, r, "/target", http.StatusPermanentRedirect)
	}))
	defer srv.Close()
	c, err := Connect(ServerConfig{URL: srv.URL})
	if c != nil {
		c.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "HTTP 308") {
		t.Fatalf("Connect = %v", err)
	}
}
