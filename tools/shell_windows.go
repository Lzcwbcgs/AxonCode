//go:build windows

package tools

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

// rawShellCmd 在 Windows 上用 cmd.exe 跑命令,但**绕过 Go 的自动参数转义**。
//
// 问题(issue #171):exec.Command("cmd","/C",command) 把整条命令当成一个参数,Go 的
// syscall.EscapeArg 会把其中的 " 转义成 \" —— 而 cmd.exe 不认这种反斜杠转义,导致带空格的
// 引号参数被错误拆分(如 --title "Hello World" 被拆成 "Hello 和 World")。
//
// 修法:直接设 SysProcAttr.CmdLine,Go 便不再对参数做转义,把命令串原样交给 cmd 按它自己的
// 规则解析——等价于用户在 cmd 里手敲。`/S` + 整体一对外层引号:cmd 会剥掉这对外层引号、把里面的
// 命令逐字执行,内部引号交给 cmd 正常处理;&&、||、|、& 等 cmd 原生支持的操作符也保持可用
// (这正是不改用 powershell 的原因——Windows 自带的 PowerShell 5.1 不支持 && / ||)。
func rawShellCmd(command string) *exec.Cmd {
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /S /C "` + command + `"`}
	return cmd
}

const consoleHelper = "--axon-internal-console"

var getOEMCP = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetOEMCP")

func plainShellCmd(command, cwd string) *exec.Cmd {
	cmd := rawShellCmd(command)
	// 新控制台默认使用 OEM 代码页。cmd 启动时就缓存编码，在命令前拼接 chcp
	// 无法修正内置命令的输出。仅当编码不同时才需要先启动自身设置控制台。
	in, _ := windows.GetConsoleCP()
	out, _ := windows.GetConsoleOutputCP()
	oem, _, _ := getOEMCP.Call()
	if (in != 0 && in != uint32(oem)) || (out != 0 && out != uint32(oem)) {
		exe, err := os.Executable()
		if err != nil {
			cmd.Err = err
			return cmd
		}
		cmd = exec.Command(exe, consoleHelper, strconv.Itoa(int(in)), strconv.Itoa(int(out)), command)
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// 重定向 stdout/stderr 仍允许 Write-Progress 直接绘制到继承的控制台。
	// 为 cmd 及其后代分配独立的无窗口控制台，保留原有管道。
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
	cmd.Dir = cwd
	return cmd
}

// RunSandboxTrampolineIfRequested 在私有控制台内恢复父终端编码，原样传递命令和退出码。
func RunSandboxTrampolineIfRequested() {
	if len(os.Args) != 5 || os.Args[1] != consoleHelper {
		return
	}
	in, errIn := strconv.ParseUint(os.Args[2], 10, 32)
	out, errOut := strconv.ParseUint(os.Args[3], 10, 32)
	if errIn != nil || errOut != nil {
		os.Exit(1)
	}
	if in != 0 {
		errIn = windows.SetConsoleCP(uint32(in))
	}
	if out != 0 {
		errOut = windows.SetConsoleOutputCP(uint32(out))
	}
	if errIn != nil || errOut != nil {
		fmt.Fprintln(os.Stderr, "设置子进程控制台编码失败:", errIn, errOut)
		os.Exit(1)
	}
	cmd := rawShellCmd(os.Args[4])
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			os.Exit(e.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
