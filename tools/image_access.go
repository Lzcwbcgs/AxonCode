package tools

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"

	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

const (
	MaxImageBytes  = 10 << 20
	maxImagePixels = 25_000_000
)

var ErrImageDenied = errors.New("图片访问权限拒绝")

type ImageSnapshot struct {
	Path, MIME string
	Data       []byte
	Decoded    image.Image
}

// ReadImage is independent of command sandbox mode. All file operations
// stay relative to an authorized root, including the final bounded read.
func ReadImage(path string) (*ImageSnapshot, error) {
	ws := sbWorkspace.Load()
	if !filepath.IsAbs(path) {
		if ws == nil || !filepath.IsLocal(path) {
			return nil, ErrImageDenied
		}
		path = filepath.Join(ws.path, path)
	}
	path = filepath.Clean(path)
	root, name, err := imageRoot(path, ws)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrImageDenied, err)
	}
	defer root.Close()

	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	if ext == "jpg" {
		ext = "jpeg"
	}
	switch ext {
	case "jpeg", "png", "gif", "webp", "bmp":
	default:
		return nil, errors.New("图片解析失败: 不支持的文件类型")
	}
	info, err := root.Stat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("图片读取失败: 文件不存在")
		}
		return nil, fmt.Errorf("%w: %v", ErrImageDenied, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: 仅允许普通文件", ErrImageDenied)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrImageDenied, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, ErrImageDenied
	}
	if opened.Size() > MaxImageBytes {
		return nil, fmt.Errorf("%w: 超过 10 MiB", ErrImageDenied)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxImageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("图片读取失败: %w", err)
	}
	if len(data) > MaxImageBytes {
		return nil, fmt.Errorf("%w: 超过 10 MiB", ErrImageDenied)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != ext {
		return nil, errors.New("图片解析失败: 内容无效或与扩展名不符")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImagePixels/cfg.Height {
		return nil, fmt.Errorf("%w: 图片像素超限", ErrImageDenied)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("图片解析失败: %w", err)
	}
	return &ImageSnapshot{Path: path, MIME: "image/" + format, Data: data, Decoded: img}, nil
}

func imageRoot(path string, ws *workspaceConfig) (*os.Root, string, error) {
	if cache := PasteCacheDir(); cache != "" {
		if rel, err := filepath.Rel(cache, path); err == nil && filepath.IsLocal(rel) {
			// A symlink replacing the cache must not grant access to another directory.
			home, _ := os.UserHomeDir()
			root, err := os.OpenRoot(home)
			if err != nil {
				return nil, "", err
			}
			for _, dir := range []string{".axoncode", "ocr", "cache"} {
				info, err := root.Lstat(dir)
				if err != nil || !info.IsDir() {
					root.Close()
					return nil, "", errors.New("粘贴缓存目录不可用")
				}
				next, err := root.OpenRoot(dir)
				root.Close()
				if err != nil {
					return nil, "", err
				}
				opened, err := next.Stat(".")
				if err != nil || !os.SameFile(info, opened) {
					next.Close()
					return nil, "", errors.New("粘贴缓存目录已变更")
				}
				root = next
			}
			return root, rel, nil
		}
	}
	if ws == nil || ws.err != nil {
		return nil, "", errors.New("工作区不可用")
	}
	rel, err := filepath.Rel(ws.path, path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, "", errors.New("仅允许工作区和粘贴缓存目录")
	}
	root, err := os.OpenRoot(ws.path)
	if err != nil {
		return nil, "", err
	}
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(ws.info, info) {
		root.Close()
		return nil, "", errors.New("工作区已变更")
	}
	return root, rel, nil
}
