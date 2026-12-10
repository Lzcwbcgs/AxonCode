package router

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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

	// 指纹取自 Xenova 在 Hugging Face 的原始文件，三个下载源共用同一组。
	modelBytes      = 118308185
	tokenizerBytes  = 17082730
	modelSHA256     = "f80102d3f2a1229f387d3c81909990d8945513e347b0eab049f7de3c6f98c193"
	tokenizerSHA256 = "0b44a9d7b51c3c62626640cda0e2c2f70fdacdc25bbbd68038369d14ebdf4c39"
)

// 下载源按顺序尝试,前一个失败就换下一个。
//
// **ModelScope 排第一是因为国内可直连**:它是阿里的模型社区、机房在境内,不需要任何代理。
// hf-mirror.com 虽然也是为国内做的镜像,但它是第三方个人维护、没有 SLA;huggingface.co
// 则在国内基本要走代理。各来源的文件都必须匹配固定的 SHA-256。
//
// 多源不是锦上添花:关键词表删除后,语义模型是入口路由的唯一判据 ——
// 下不下来直接决定这个功能有没有(见 router.go 包注释),单点源撑不起这个责任。
//
// 模型用 Xenova 的**量化版**(118 MB)而不是全精度(470 MB):这东西每个用户都要下一遍,
// 而路由只需要"够用的语义区分度",不是检索精度。Xenova 那份还是自包含单文件,
// 没有 external-data(.onnx_data)外挂权重 —— 官方 intfloat 那份和 onnx-community 的 bge
// 都是外挂式,只下主文件会加载失败。
var (
	modelURLs = []string{
		"https://modelscope.cn/models/Xenova/multilingual-e5-small/resolve/master/onnx/model_quantized.onnx",
		"https://hf-mirror.com/Xenova/multilingual-e5-small/resolve/main/onnx/model_quantized.onnx",
		"https://huggingface.co/Xenova/multilingual-e5-small/resolve/main/onnx/model_quantized.onnx",
	}
	// 配套的 HF tokenizer.json(Unigram,25 万词表)。
	tokenizerURLs = []string{
		"https://modelscope.cn/models/Xenova/multilingual-e5-small/resolve/master/tokenizer.json",
		"https://hf-mirror.com/Xenova/multilingual-e5-small/resolve/main/tokenizer.json",
		"https://huggingface.co/Xenova/multilingual-e5-small/resolve/main/tokenizer.json",
	}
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
func fetchAsset(dir string, urls []string, name string, size int64, digest string) error {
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

	var fails []string
	for _, u := range urls {
		err := ocr.DownloadTo(u, tmp, name, nil)
		if err == nil {
			err = verifyAsset(tmp, size, digest)
		}
		if err != nil {
			fails = append(fails, fmt.Sprintf("%s: %v", srcHost(u), err))
			continue
		}
		if err := os.Rename(tmp, dest); err != nil {
			return fmt.Errorf("保存 %s 失败: %w", name, err)
		}
		return nil
	}
	return fmt.Errorf("下载 %s 失败,%d 个源都不可用 —— %s",
		name, len(urls), strings.Join(fails, ";"))
}

// srcHost 从 URL 里取主机名,用于错误信息。取不出来就用原串(错误信息不值得为它失败)。
func srcHost(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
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
			urls   []string
			name   string
			size   int64
			digest string
		}{
			{modelURLs, modelFile, modelBytes, modelSHA256},
			{tokenizerURLs, tokenizerFile, tokenizerBytes, tokenizerSHA256},
		} {
			if err := fetchAsset(dir, a.urls, a.name, a.size, a.digest); err != nil {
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
