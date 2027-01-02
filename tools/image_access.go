package tools

import (
	"bytes"
	"crypto/sha256"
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

var (
	ErrImageDenied = errors.New("图片访问权限拒绝")
	ErrImageRead   = errors.New("图片读取失败")
	ErrImageParse  = errors.New("图片解析失败")
)

type ImageSnapshot struct {
	Path, MIME string
	Data       []byte
	Info       os.FileInfo
	SHA256     [sha256.Size]byte
}

// ImageValidator is local to one agent turn. Only successful content checks
// are cached. Each read still opens the authorized file and checks its bytes.
type ImageValidator struct {
	verified map[[sha256.Size]byte]struct{}
}

// ReadImage validates one image without retaining state between calls.
func ReadImage(path string) (*ImageSnapshot, error) {
	return new(ImageValidator).ReadImage(path)
}

func (v *ImageValidator) ReadImage(path string) (*ImageSnapshot, error) {
	snap, err := readImageSnapshot(path)
	if err != nil {
		return nil, err
	}
	snap.SHA256 = sha256.Sum256(snap.Data)
	if _, ok := v.verified[snap.SHA256]; !ok {
		if _, err := snap.decode(); err != nil {
			return nil, err
		}
		if v.verified == nil {
			v.verified = make(map[[sha256.Size]byte]struct{})
		}
		v.verified[snap.SHA256] = struct{}{}
	}
	return snap, nil
}

func (s *ImageSnapshot) decode() (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(s.Data))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImageParse, err)
	}
	return img, nil
}

// readImageSnapshot is independent of command sandbox mode. All file operations
// stay relative to an authorized root, including the final bounded read.
func readImageSnapshot(path string) (*ImageSnapshot, error) {
	ws := sbWorkspace.Load()
	if !filepath.IsAbs(path) {
		if ws == nil || !filepath.IsLocal(path) {
			return nil, fmt.Errorf("%w: 相对路径必须位于已配置的工作区内", ErrImageDenied)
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
		return nil, fmt.Errorf("%w: 不支持的文件类型", ErrImageParse)
	}
	info, err := root.Stat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: 文件不存在", ErrImageRead)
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
		return nil, fmt.Errorf("%w: 文件已变更或无法确认文件身份", ErrImageDenied)
	}
	if opened.Size() > MaxImageBytes {
		return nil, fmt.Errorf("%w: 超过 10 MiB", ErrImageDenied)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxImageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImageRead, err)
	}
	if len(data) > MaxImageBytes {
		return nil, fmt.Errorf("%w: 超过 10 MiB", ErrImageDenied)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != ext {
		return nil, fmt.Errorf("%w: 内容无效或与扩展名不符", ErrImageParse)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImagePixels/cfg.Height {
		return nil, fmt.Errorf("%w: 图片像素超限", ErrImageDenied)
	}
	return &ImageSnapshot{Path: path, MIME: "image/" + format, Data: data, Info: opened}, nil
}

func imageRoot(path string, ws *workspaceConfig) (*os.Root, string, error) {
	if rel, ok := pasteCacheRelative(path); ok {
		root, err := openPasteCache(false)
		return root, rel, err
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
