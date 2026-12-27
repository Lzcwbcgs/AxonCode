//go:build !windows

package ocr

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	ort "github.com/getcharzp/onnxruntime_purego"
	"golang.org/x/sys/unix"
)

// 归档摘要来自微软发行页，库摘要来自该归档中的指定成员。缺少固定值时禁止安装或加载。
func (pkg ortPackage) validatePins() error {
	for _, digest := range []string{pkg.archiveSHA256, pkg.librarySHA256} {
		if b, err := hex.DecodeString(digest); err != nil || len(b) != sha256.Size {
			return fmt.Errorf("ONNX Runtime %s 缺少有效的可信 SHA-256，请更新 AxonCode", filepath.Base(pkg.url))
		}
	}
	if pkg.librarySize <= 0 {
		return fmt.Errorf("ONNX Runtime %s 缺少预期库大小，请更新 AxonCode", filepath.Base(pkg.url))
	}
	return nil
}

func verifyORTDigest(src io.Reader, expected string) error {
	h := sha256.New()
	if _, err := io.Copy(h, src); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != expected {
		return fmt.Errorf("SHA-256 不匹配，期望 %s，实际 %s", expected, got)
	}
	return nil
}

func (pkg ortPackage) extract(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := verifyORTDigest(f, pkg.archiveSHA256); err != nil {
		return fmt.Errorf("下载包: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := extractFromTgz(f, pkg.member, dest, pkg.librarySize); err != nil {
		return err
	}
	return pkg.verifyLibrary(dest)
}

// 在打开的文件上检查类型和大小。拒绝链接和 FIFO 等特殊文件，避免校验时阻塞。
func (pkg ortPackage) openLibrary(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("不是普通文件")
	}
	if err == nil && info.Size() != pkg.librarySize {
		err = fmt.Errorf("大小不符，期望 %d 字节，实际 %d", pkg.librarySize, info.Size())
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (pkg ortPackage) cacheError(path string, err error) error {
	return fmt.Errorf("ONNX Runtime %s 校验失败: %w；请检查权限，若缓存损坏请移除 %q 后重试下载", filepath.Base(pkg.url), err, path)
}

func (pkg ortPackage) verifyLibrary(path string) error {
	f, err := pkg.openLibrary(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return verifyORTDigest(io.LimitReader(f, pkg.librarySize+1), pkg.librarySHA256)
}

func (pkg ortPackage) checkCache(path string) error {
	if err := pkg.validatePins(); err != nil {
		return err
	}
	if err := pkg.verifyLibrary(path); err != nil {
		return pkg.cacheError(path, err)
	}
	return nil
}

// 加载器只接收通过校验的快照，不再打开可能被替换或原地改写的缓存文件。
func (pkg ortPackage) load(path string, load ortLoader) (*ort.Engine, error) {
	if err := pkg.validatePins(); err != nil {
		return nil, err
	}
	src, err := pkg.openLibrary(path)
	if err != nil {
		return nil, pkg.cacheError(path, err)
	}
	defer src.Close()
	snapshot, release, err := snapshotORT(src, pkg.librarySize)
	if err != nil {
		return nil, fmt.Errorf("为 ONNX Runtime %q 创建加载快照失败: %w", path, err)
	}
	defer release()
	if err := verifyORTDigest(io.NewSectionReader(snapshot, 0, pkg.librarySize+1), pkg.librarySHA256); err != nil {
		return nil, pkg.cacheError(path, err)
	}
	return load(snapshot.Name())
}
