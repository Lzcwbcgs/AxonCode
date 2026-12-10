package router

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"axoncode/ocr"
)

// === 语义路由的资产:模型 + 分词器 ===
//
// 全部异步下载,**绝不阻塞启动**。没下完就不做入口路由(起手一律 flash),下完了下次启动
// 自动启用。这是有意为之:路由是每轮对话的必经之路,不能因为一个可选增强而让用户等在启动界面。

const (
	modelFile     = "e5-small-quantized.onnx"
	tokenizerFile = "e5-small-tokenizer.json"

	// 指纹取自 Xenova 在 Hugging Face 的原始文件。
	modelBytes      = 118308185
	tokenizerBytes  = 17082730
	modelSHA256     = "f80102d3f2a1229f387d3c81909990d8945513e347b0eab049f7de3c6f98c193"
	tokenizerSHA256 = "0b44a9d7b51c3c62626640cda0e2c2f70fdacdc25bbbd68038369d14ebdf4c39"
)

// Xenova's quantized ONNX model includes its weights in a single file.
const (
	xenovaAssetBaseURL = "https://huggingface.co/Xenova/multilingual-e5-small/resolve/main/"
	modelURL           = xenovaAssetBaseURL + "onnx/model_quantized.onnx"
	tokenizerURL       = xenovaAssetBaseURL + "tokenizer.json"
)

// Status 是资产就绪状态,给 UI 显示用。
type Status int

const (
	StatusDisabled       Status = iota // 未启用(用户没开)
	StatusDownloading                  // 下载中
	StatusReady                        // 就绪,语义路由生效
	StatusDownloadFailed               // 下载或完整性校验失败
	StatusInitFailed                   // 运行库或推理会话初始化失败
)

func (s Status) String() string {
	switch s {
	case StatusDownloading:
		return "下载中"
	case StatusReady:
		return "就绪"
	case StatusDownloadFailed:
		return "下载失败"
	case StatusInitFailed:
		return "初始化失败"
	default:
		return "未启用"
	}
}

var (
	status  atomic.Int32
	lastErr atomic.Pointer[string]
)

// CurrentStatus 返回当前资产状态与失败原因(成功时为空)。
// 失败必须能被看见:关键词表已删除,语义没起来就等于完全不做入口路由,用户有权知道。
func CurrentStatus() (Status, string) {
	s := Status(status.Load())
	msg := ""
	if p := lastErr.Load(); p != nil {
		msg = *p
	}
	return s, msg
}

func setStatus(s Status, err error) {
	status.Store(int32(s))
	if err == nil {
		lastErr.Store(nil)
		return
	}
	m := err.Error()
	lastErr.Store(&m)
}

// AssetDir 返回语义路由资产目录 ~/.axoncode/router。
func AssetDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".axoncode", "router"), nil
}

// assetsReady verifies both cached files before they can be used.
func assetsReady(dir string) bool {
	return verifyAsset(filepath.Join(dir, modelFile), modelBytes, modelSHA256) == nil &&
		verifyAsset(filepath.Join(dir, tokenizerFile), tokenizerBytes, tokenizerSHA256) == nil
}

func verifyAsset(path string, size int64, digest string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	// Read at most one byte beyond the expected size, including for a bad cache.
	n, err := io.Copy(hash, io.LimitReader(f, size+1))
	if err != nil {
		return err
	}
	if n != size {
		return fmt.Errorf("文件大小不符，期望 %d 字节", size)
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != digest {
		return errors.New("SHA-256 校验失败")
	}
	return nil
}

var ensureOnce sync.Once

// EnsureAssetsAsync 在后台补齐资产,立即返回。已就绪则直接加载嵌入器。
// 每个进程只跑一次(sync.Once):路由每轮都会问"好了没",不能每次都触发一轮下载。
//
// onDone 在最终状态确定后回调(就绪 / 失败),供 UI 提示;可以为 nil。
func EnsureAssetsAsync(onDone func(Status, string)) {
	ensureOnce.Do(func() {
		go func() {
			s, msg := ensureAssets()
			if onDone != nil {
				onDone(s, msg)
			}
		}()
	})
}

// fetchAsset only publishes files that match the pinned digest.
func fetchAsset(dir string, url, name string, size int64, digest string) error {
	dest := filepath.Join(dir, name)
	if verifyAsset(dest, size, digest) == nil {
		return nil
	}
	staging, err := os.MkdirTemp(dir, ".download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	tmp := filepath.Join(staging, name)

	if err := ocr.DownloadTo(url, tmp, name, nil); err != nil {
		return fmt.Errorf("下载 %s 失败: %w", name, err)
	}
	if err := verifyAsset(tmp, size, digest); err != nil {
		return fmt.Errorf("校验 %s 失败: %w", name, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("保存 %s 失败: %w", name, err)
	}
	return nil
}

func ensureAssets() (Status, string) {
	dir, err := AssetDir()
	if err != nil {
		setStatus(StatusDownloadFailed, err)
		s, m := CurrentStatus()
		return s, m
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		setStatus(StatusDownloadFailed, err)
		s, m := CurrentStatus()
		return s, m
	}

	ortDir, err := ortCacheDir()
	if err != nil {
		setStatus(StatusInitFailed, err)
		return CurrentStatus()
	}
	// ONNX Runtime is shared with OCR and may be missing even with a valid model cache.
	if _, err := os.Stat(filepath.Join(ortDir, ocr.ORTLibName())); err != nil {
		setStatus(StatusDownloading, nil)
	}
	if err := ocr.EnsureORT(ortDir, nil); err != nil {
		setStatus(StatusDownloadFailed, fmt.Errorf("下载或解压 ONNX Runtime 失败: %w", err))
		return CurrentStatus()
	}
	if !assetsReady(dir) {
		setStatus(StatusDownloading, nil)
		for _, a := range []struct {
			url    string
			name   string
			size   int64
			digest string
		}{
			{modelURL, modelFile, modelBytes, modelSHA256},
			{tokenizerURL, tokenizerFile, tokenizerBytes, tokenizerSHA256},
		} {
			if err := fetchAsset(dir, a.url, a.name, a.size, a.digest); err != nil {
				setStatus(StatusDownloadFailed, err)
				s, m := CurrentStatus()
				return s, m
			}
		}
	}

	if err := loadEmbedder(dir); err != nil {
		setStatus(StatusInitFailed, err)
		s, m := CurrentStatus()
		return s, m
	}
	// 趁还在后台,把样板句向量先算出来(约 140ms)。不预热的话这笔开销会落在
	// 用户的第一条消息上 —— 路由是发消息的必经之路,那一下等待很显眼。
	WarmUp()
	setStatus(StatusReady, nil)
	s, m := CurrentStatus()
	return s, m
}

// ortCacheDir 返回 ORT 动态库所在目录 —— 直接取 OCR 的资产目录,库只存一份。
//
// 必须走 ocr.DefaultCacheDir() 而不是自己拼路径:~/.axoncode/ocr 下还有个 cache/ 子目录,
// 那是**粘贴图片**的缓存(tools.PasteCacheDir),不是资产目录。两者只差一层,
// 拼错了就是"库明明下好了却报找不到"——PR #219 当初栽的就是这个。
func ortCacheDir() (string, error) {
	dir := ocr.DefaultCacheDir()
	if dir == "" {
		return "", errNoHome
	}
	return dir, nil
}

var errNoHome = errors.New("无法确定用户目录,语义路由资产无处存放")
