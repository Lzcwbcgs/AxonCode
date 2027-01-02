package proctree

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Hold the job handle until the leader and inherited output pipes are gone.
// Start suspended so even a short-lived shell cannot spawn outside the job.
type Tree struct{ job windows.Handle }

func Start(cmd *exec.Cmd) (Tree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return Tree{}, err
	}
	tree := Tree{job}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		tree.Close()
		return Tree{}, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err = cmd.Start(); err != nil {
		tree.Close()
		return Tree{}, err
	}
	if err = tree.attach(uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		tree.Close()
		_ = cmd.Wait()
		return Tree{}, err
	}
	return tree, nil
}

func (t Tree) attach(pid uint32) error {
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(proc)
	if err = windows.AssignProcessToJobObject(t.job, proc); err != nil {
		return err
	}
	return resumeCommand(pid)
}

// os/exec closes the initial thread handle. Reopen the suspended thread.
func resumeCommand(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	alreadyRunning := false
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, e := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if e != nil {
			return fmt.Errorf("打开启动线程 %d 失败: %w", entry.ThreadID, e)
		}
		count, e := windows.ResumeThread(thread)
		windows.CloseHandle(thread)
		if e != nil {
			return fmt.Errorf("恢复启动线程 %d 失败: %w", entry.ThreadID, e)
		}
		switch count {
		case 0:
			// An already-running secondary thread does not prove that
			// the initial thread has resumed. Finish searching first.
			alreadyRunning = true
		case 1:
			return nil
		default:
			return fmt.Errorf("线程 %d 仍被挂起，剩余挂起计数 %d", entry.ThreadID, count-1)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return fmt.Errorf("枚举进程 %d 的线程失败: %w", pid, err)
	}
	if alreadyRunning {
		return nil
	}
	return fmt.Errorf("未找到进程 %d 的启动线程", pid)
}

func (t Tree) Kill() error { return windows.TerminateJobObject(t.job, 1) }
func (t Tree) Close()      { windows.CloseHandle(t.job) }
