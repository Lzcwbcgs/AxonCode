package tools

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// The helper exits immediately, leaving only its child holding the output pipe.
// Killing a tree by looking up the original shell PID would miss this child.
func TestCommandJobSurvivesLeaderExit(t *testing.T) {
	const marker = "AXON_TEST_CHILD_HOLDS_PIPE"
	if os.Getenv(marker) == "1" {
		child := exec.Command("ping.exe", "-n", "20", "127.0.0.1")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCommandJobSurvivesLeaderExit$")
	cmd.Env = append(os.Environ(), marker+"=1")
	p, err := startCommand(t.Context(), cmd, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(StopCommands)
	select {
	case <-p.leaderDone:
	case <-time.After(5 * time.Second):
		t.Fatal("leader did not exit")
	}
	if !p.cmd.ProcessState.Success() {
		t.Fatal("child launch failed")
	}
	select {
	case <-p.finished:
		t.Fatal("child did not inherit the pipe")
	case <-time.After(100 * time.Millisecond):
	}
	if r := KillBash(map[string]any{"id": p.id}); !r.Success {
		t.Fatal(r.Output)
	}
	waitForCommandExit(t, p)
}

func TestResumeAlreadyRunningCommand(t *testing.T) {
	cmd := exec.Command("ping.exe", "-n", "20", "127.0.0.1")
	p, err := startCommand(t.Context(), cmd, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(StopCommands)
	if err := resumeCommand(uint32(p.cmd.Process.Pid)); err != nil {
		t.Fatal(err)
	}
}
