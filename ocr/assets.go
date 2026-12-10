package ocr

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	detModelFile = "PP-OCRv5_mobile_det.onnx"
	recModelFile = "PP-OCRv5_mobile_rec.onnx"
	dictFile     = "ppocrv5_dict.txt"
)

type ocrAsset struct {
	name   string
	url    string
	size   int64
	digest string
}

// PaddlePaddle's official ONNX exports and PaddleOCR's dictionary at fixed revisions.
var ocrAssets = [...]ocrAsset{
	{
		name:   detModelFile,
		url:    "https://huggingface.co/PaddlePaddle/PP-OCRv5_mobile_det_onnx/resolve/e6f4fa85f00e168c862bc462aebca69eef9b3d3d/inference.onnx",
		size:   4826518,
		digest: "a431985659dc921974177a95adcfbb90fd9e51989a5e04d70d0b75f597b6e61d",
	},
	{
		name:   recModelFile,
		url:    "https://huggingface.co/PaddlePaddle/PP-OCRv5_mobile_rec_onnx/resolve/ed152b8b495f84de93cda5709d768548a9127622/inference.onnx",
		size:   16534782,
		digest: "da72dc72ca4dc220df0dfde68c1dedc31c58d3e76a25871122e5056227d50092",
	},
	{
		name:   dictFile,
		url:    "https://raw.githubusercontent.com/PaddlePaddle/PaddleOCR/a38c087bcb2579f9ccc2068aea02ec893b1c2311/ppocr/utils/dict/ppocrv5_dict.txt",
		size:   74012,
		digest: "d1979e9f794c464c0d2e0b70a7fe14dd978e9dc644c0e71f14158cdf8342af1b",
	},
}

// ProgressFunc 下载进度回调,total 为 -1 表示未知。
type ProgressFunc func(name string, current, total int64)

// EnsureAssets downloads missing or invalid OCR model files and the ONNX Runtime.
func EnsureAssets(cacheDir string, onProgress ProgressFunc) error {
	if err := EnsureORT(cacheDir, onProgress); err != nil {
		return fmt.Errorf("下载 onnxruntime 动态库失败: %w", err)
	}
	for _, asset := range ocrAssets {
		if err := asset.ensure(cacheDir, onProgress); err != nil {
			return err
		}
	}
	return nil
}

func isReady(cacheDir string) bool {
	if !fileExists(filepath.Join(cacheDir, ortLibName)) {
		return false
	}
	for _, asset := range ocrAssets {
		if err := asset.verify(filepath.Join(cacheDir, asset.name)); err != nil {
			return false
		}
	}
	return true
}

func (a ocrAsset) verify(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, a.size+1))
	if err != nil {
		return err
	}
	if n != a.size {
		return fmt.Errorf("文件大小不符，期望 %d 字节", a.size)
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != a.digest {
		return fmt.Errorf("SHA-256 校验失败")
	}
	return nil
}

func (a ocrAsset) ensure(cacheDir string, onProgress ProgressFunc) error {
	dest := filepath.Join(cacheDir, a.name)
	if a.verify(dest) == nil {
		return nil
	}
	staging, err := os.MkdirTemp(cacheDir, ".ocr-download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	tmp := filepath.Join(staging, a.name)
	if err := DownloadTo(a.url, tmp, a.name, onProgress); err != nil {
		return fmt.Errorf("下载 %s 失败: %w", a.name, err)
	}
	if err := a.verify(tmp); err != nil {
		return fmt.Errorf("校验 %s 失败: %w", a.name, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		if a.verify(dest) == nil {
			return nil // Another caller published the same verified file.
		}
		return fmt.Errorf("保存 %s 失败: %w", a.name, err)
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// downloadClient 给所有 OCR 资源下载共用:
//   - ResponseHeaderTimeout 8s = 及时报告服务器无响应
//   - TLSHandshakeTimeout 6s = 防国外 CDN 在国内握手卡死
//   - 不设总体 Timeout,大模型文件 body 可能十几秒到几分钟
var downloadClient = &http.Client{
	Transport: &http.Transport{
		ResponseHeaderTimeout: 8 * time.Second,
		TLSHandshakeTimeout:   6 * time.Second,
	},
}

func tryDownload(url, destPath, displayName string, onProgress ProgressFunc) error {
	resp, err := downloadClient.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, url)
	}

	tmpPath := destPath + ".tmp"
	dst, err := os.Create(tmpPath)
	if err != nil {
		return err
	}

	var reader io.Reader = resp.Body
	if onProgress != nil {
		reader = &progressReader{
			reader: resp.Body, total: resp.ContentLength,
			name: displayName, callback: onProgress,
		}
	}

	_, err = io.Copy(dst, reader)
	dst.Close()
	if err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, destPath)
}

func downloadAndExtractORT(cacheDir string, onProgress ProgressFunc) error {
	tmp, err := os.CreateTemp("", "ort-*."+ortArchiveFormat)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)

	// ONNX Runtime is executable code. Fetch it from the official release URL.
	if err := tryDownload(ortDownloadURL, tmpPath, ortLibName, onProgress); err != nil {
		return err
	}

	dest := filepath.Join(cacheDir, ortLibName)
	switch ortArchiveFormat {
	case "tgz":
		if err := extractFromTgz(tmpPath, ortArchiveLibPath, dest); err != nil {
			return err
		}
	case "zip":
		if err := extractFromZip(tmpPath, ortArchiveLibPath, dest); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持的归档格式: %s", ortArchiveFormat)
	}
	return os.Chmod(dest, 0755)
}

func extractFromTgz(archivePath, target, dest string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		// 全路径匹配 或 文件名后缀匹配,后者用来兜底版本号略有出入的情形
		if h.Name == target || strings.HasSuffix(h.Name, "/"+filepath.Base(target)) {
			out, err := os.Create(dest)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			out.Close()
			return err
		}
	}
	return fmt.Errorf("归档中未找到: %s", target)
}

func extractFromZip(archivePath, target, dest string) error {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, zf := range r.File {
		if zf.Name == target || strings.HasSuffix(zf.Name, "/"+filepath.Base(target)) {
			src, err := zf.Open()
			if err != nil {
				return err
			}
			defer src.Close()
			out, err := os.Create(dest)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, src)
			out.Close()
			return err
		}
	}
	return fmt.Errorf("归档中未找到: %s", target)
}

type progressReader struct {
	reader   io.Reader
	total    int64
	current  int64
	name     string
	callback ProgressFunc
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.reader.Read(b)
	p.current += int64(n)
	p.callback(p.name, p.current, p.total)
	return n, err
}

// === 供其它模块复用的导出入口 ===
//
// ORT 动态库的下载/解压/命名在各平台都不一样(见 ort_*.go),而且版本要跟 purego 绑定的
// 那份对齐。语义路由(agent/router)也要跑 ONNX,与其复制一份、以后两处各自漂移,
// 不如把这里已经调通的东西导出去共用 —— 库只下一次,放同一个 cacheDir。

// ORTLibName 返回当前平台的 ONNX Runtime 动态库文件名。
func ORTLibName() string { return ortLibName }

// EnsureORT 只确保 ORT 动态库就位(不碰 OCR 的模型/字典),供只需要跑推理、
// 不需要 OCR 的调用方使用。已存在则直接返回。
func EnsureORT(cacheDir string, onProgress ProgressFunc) error {
	if fileExists(filepath.Join(cacheDir, ortLibName)) {
		return nil
	}
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return err
	}
	return downloadAndExtractORT(cacheDir, onProgress)
}

// DownloadTo downloads directly from url, without rewriting it through mirrors.
func DownloadTo(url, destPath, displayName string, onProgress ProgressFunc) error {
	return tryDownload(url, destPath, displayName, onProgress)
}
