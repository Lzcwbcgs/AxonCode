package app

import (
	"testing"

	"axoncode/mcp"
	"axoncode/runner"
)

func TestWorkspaceClosesMCP(t *testing.T) {
	w := &Workspace{Service: New(runner.Request{}, false, false), MCP: mcp.NewManager()}
	w.Close()
	w.Close()
	if err := w.MCP.ConnectAsync(mcp.ServerConfig{Name: "late"}); err == nil {
		t.Fatal("workspace accepted connection after close")
	}
}
