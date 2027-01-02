package lsp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/sourcegraph/jsonrpc2"
	"golang.org/x/sys/windows"
)

// Model a batch launcher that leaves a server running after its own exit.
func TestLSPStopsChildAfterLauncherExit(t *testing.T) {
	const key = "AXON_LSP_TEST_CHILD_PID_FILE"
	if file := os.Getenv(key); file != "" {
		child := exec.Command("ping.exe", "-n", "10", "127.0.0.1")
		child.Stdin, child.Stdout = os.Stdin, os.Stdout
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		if err := os.WriteFile(file, []byte(strconv.Itoa(child.Process.Pid)), 0600); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "child.pid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLSPStopsChildAfterLauncherExit$")
	cmd.Env = append(os.Environ(), key+"="+file)
	c, err := connect(cmd, dir, dir, jsonrpc2.VSCodeObjectCodec{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	open := func(pid int) windows.Handle {
		h, e := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { windows.CloseHandle(h) })
		return h
	}
	if result, err := windows.WaitForSingleObject(open(cmd.Process.Pid), 5000); err != nil || result != windows.WAIT_OBJECT_0 {
		t.Fatalf("launcher: %d %v", result, err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatal(err)
	}
	h := open(pid)
	if result, err := windows.WaitForSingleObject(h, 0); err != nil || result != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("child was not running: %d %v", result, err)
	}
	c.kill()
	if result, err := windows.WaitForSingleObject(h, 2000); err != nil || result != windows.WAIT_OBJECT_0 {
		t.Fatalf("child outlived LSP shutdown: %d %v", result, err)
	}
}
