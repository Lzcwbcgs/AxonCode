//go:build windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 无进程组语义,启动时无需特殊设置。
func setPgid(cmd *exec.Cmd) {}

// killProc 用 taskkill /T 连子进程树一起杀。对"进程已退出"幂等(返回 nil)。
func killProc(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", pid).Run(); err != nil {
		// taskkill 不可用(或进程已没)时退而只杀主进程;进程已退出则视为已达成。
		if kerr := cmd.Process.Kill(); kerr != nil && !errors.Is(kerr, os.ErrProcessDone) {
			return kerr
		}
	}
	return nil
}

// Hold the job handle until the leader and inherited output pipes are gone.
// Start suspended so even a short-lived shell cannot spawn outside the job.
type commandTree struct{ job windows.Handle }

func startCommandTree(cmd *exec.Cmd) (commandTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return commandTree{}, err
	}
	tree := commandTree{job}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		tree.close()
		return commandTree{}, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err = cmd.Start(); err != nil {
		tree.close()
		return commandTree{}, err
	}
	if err = tree.attach(uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		tree.close()
		_ = cmd.Wait()
		return commandTree{}, err
	}
	return tree, nil
}

func (t commandTree) attach(pid uint32) error {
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

func (t commandTree) kill() error { return windows.TerminateJobObject(t.job, 1) }
func (t commandTree) close()      { windows.CloseHandle(t.job) }
