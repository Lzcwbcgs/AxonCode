package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"axoncode/tools"
)

// 在慢服务的真实 tools/list 尚未返回时，快服务应保持可调用，且删除慢服务不能撤销快服务。
func TestPendingListDoesNotBlockOtherTools(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return
		}
		result := "{}"
		switch req.Method {
		case "tools/list":
			if r.URL.Path == "/slow" {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			result = `{"tools":[{"name":"echo"}]}`
		case "tools/call":
			result = `{"content":[{"type":"text","text":"ok"}]}`
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, req.ID, result)
	}))
	defer srv.Close()
	m := NewManager()
	defer m.Close()
	defer close(release)
	if err := m.Connect(ServerConfig{Name: "fast", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	if err := m.ConnectAsync(ServerConfig{Name: "slow", URL: srv.URL + "/slow"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("tools/list never started")
	}
	ts := tools.MCPTools()
	if len(ts) != 1 || ts[0].Name != "mcp__fast__echo" {
		t.Fatalf("unexpected tools: %v", ts)
	}
	done := make(chan tools.ToolResult, 1)
	go func() { done <- ts[0].Executor(nil) }()
	select {
	case got := <-done:
		if !got.Success || got.Output != "ok" {
			t.Fatalf("fast tool: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fast tool blocked by slow tools/list")
	}
	m.Disconnect("slow")
	m.workers.Wait()
	if ts := tools.MCPTools(); len(ts) != 1 || ts[0].Name != "mcp__fast__echo" {
		t.Fatalf("unexpected tools after disconnect: %v", ts)
	}
}
