package proctree

import (
	"os/exec"
	"testing"
)

func TestResumeAlreadyRunningCommand(t *testing.T) {
	cmd := exec.Command("ping.exe", "-n", "20", "127.0.0.1")
	tree, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { tree.Close(); _ = cmd.Wait() }()
	if err := resumeCommand(uint32(cmd.Process.Pid)); err != nil {
		t.Fatal(err)
	}
}
