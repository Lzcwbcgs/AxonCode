package ocr

import (
	"errors"
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"
)

func describeORTLoadError(err error) error {
	if !errors.Is(err, windows.ERROR_DLL_INIT_FAILED) &&
		!errors.Is(err, windows.ERROR_MOD_NOT_FOUND) &&
		!errors.Is(err, windows.ERROR_PROC_NOT_FOUND) {
		return err
	}
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "ARM64"
	}
	return fmt.Errorf("%w；请检查 Microsoft Visual C++ v14 Redistributable（%s），更新后重启 AxonCode：https://learn.microsoft.com/cpp/windows/latest-supported-vc-redist", err, arch)
}
