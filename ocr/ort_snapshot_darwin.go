package ocr

import (
	"io"
	"os"
	"path/filepath"
)

// dyld 使用独立的私有目录和只读副本，不依赖缓存目录或其父目录保持不变。
func snapshotORT(src io.Reader, size int64) (*os.File, func(), error) {
	dir, err := os.MkdirTemp("", "axoncode-ort-*")
	if err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, ortLibName)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0500)
	if err == nil {
		_, err = io.CopyN(out, src, size)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	// 在校验及加载期间也去掉目录写权限，阻止替换目录项。
	if err := os.Chmod(dir, 0500); err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	cleanup := func() {
		_ = os.Chmod(dir, 0700)
		_ = os.RemoveAll(dir)
	}
	f, err := os.Open(path)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return f, func() {
		_ = f.Close()
		cleanup()
	}, nil
}
