package ocr

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// 密封后连持有写描述符的调用方也不能改变 dlopen 将看到的字节。
func snapshotORT(src io.Reader, size int64) (*os.File, func(), error) {
	fd, err := unix.MemfdCreate("axoncode-ort", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), fmt.Sprintf("/proc/self/fd/%d", fd))
	if _, err = io.CopyN(f, src, size); err == nil {
		_, err = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_WRITE|unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, func() { f.Close() }, nil
}
