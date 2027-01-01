//go:build windows

package tools

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) {
	RunSandboxTrampolineIfRequested()
	os.Exit(m.Run())
}

func TestShellIsolatesPowerShellProgress(t *testing.T) {
	// Give the test its own console even on a headless runner. A nested
	// PowerShell sharing that console can see the title and paint over it.
	const marker = "AXON_TEST_CONSOLE"
	if os.Getenv(marker) == "" {
		cmd := exec.CommandContext(t.Context(), "cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: windows.CREATE_NO_WINDOW,
			CmdLine:       `cmd /D /S /C "title axon-parent-console&& "` + os.Args[0] + `" -test.run=^TestShellIsolatesPowerShellProgress$"`,
		}
		cmd.Env = append(os.Environ(), marker+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("console test: %v\n%s", err, out)
		}
		return
	}

	dir := t.TempDir()
	useWorkspace(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "input file.txt"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	command := `powershell.exe -NoProfile -NonInteractive -Command "` +
		`if ([Console]::Title -eq 'axon-parent-console') { throw 'shared console' }; ` +
		`Write-Progress -Activity 'progress-only' -PercentComplete 50; ` +
		`Compress-Archive -LiteralPath 'input file.txt' -DestinationPath 'test.zip'; ` +
		`Write-Output 'stdout-marker'; [Console]::Error.WriteLine('stderr-marker'); exit 23"`
	result := RunCommandContext(t.Context(), map[string]any{"command": command, "cwd": dir})
	if result.Success || strings.Contains(result.Output, "progress-only") ||
		!strings.Contains(result.Output, "stdout-marker") || !strings.Contains(result.Output, "stderr-marker") ||
		!strings.Contains(result.Output, "exit status 23") {
		t.Fatalf("unexpected result: %+v", result)
	}
	archive, err := zip.OpenReader(filepath.Join(dir, "test.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if len(archive.File) != 1 || archive.File[0].Name != "input file.txt" {
		t.Fatal("missing archive entry")
	}

	// A new console otherwise defaults to the OEM code page even when
	// the TUI uses UTF-8. Only change the private test console.
	if err := windows.SetConsoleOutputCP(65001); err != nil {
		t.Fatal(err)
	}
	bg := RunCommand(map[string]any{
		"command": `echo 正常输出&& powershell.exe -NoProfile -NonInteractive -Command "` +
			`Write-Progress -Activity 'progress-only' -PercentComplete 50; ` +
			`if ([Console]::Title -eq 'axon-parent-console') { throw 'shared console' }; ` +
			`[Console]::Error.WriteLine('错误输出')"`,
		"cwd":               dir,
		"run_in_background": true,
	})
	if !bg.Success {
		t.Fatal(bg.Output)
	}
	args := map[string]any{"id": extractID(t, bg.Output)}
	defer KillBash(args)
	var output strings.Builder
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		res := BashOutput(args)
		output.WriteString(res.Output)
		if strings.Contains(res.Output, "[已退出]") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	got := output.String()
	if !strings.Contains(got, "退出码 0") || !strings.Contains(got, "正常输出") ||
		!strings.Contains(got, "错误输出") || strings.Contains(got, "progress-only") {
		t.Fatalf("unexpected background output: %q", got)
	}
}
