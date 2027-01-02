//go:build !windows

package proctree

import (
	"os/exec"
	"syscall"
)

type Tree struct{ pgid int }

func Start(cmd *exec.Cmd) (Tree, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.SysProcAttr.Pgid = 0
	if err := cmd.Start(); err != nil {
		return Tree{}, err
	}
	return Tree{cmd.Process.Pid}, nil
}

// The original group remains addressable after its leader exits while a
// child still holds the pipes. Looking up the leader here can fail (#20).
func (t Tree) Kill() error {
	if t.pgid <= 0 {
		return nil
	}
	if err := syscall.Kill(-t.pgid, syscall.SIGKILL); err != syscall.ESRCH {
		return err
	}
	return nil
}

// A numeric PGID is not an owned handle and may be reused after Wait.
func (t Tree) Close() {}
