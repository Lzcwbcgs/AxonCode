package skill

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// === /skill-add 和 /skill-delete 的纯逻辑层 ===
//
// 设计原则:
//  1. 安装目标永远是 ~/.axoncode/skills/<dir>/,不动用户其他工具拥有的 ~/.claude / ~/.agents
//  2. 删除只允许操作 ~/.axoncode/skills 下的目录,白名单校验 dir 名,杜绝 ../ 越界
//  3. 安装时不执行任何下载内容,SKILL.md 是 markdown 文本,LLM 读取后自己理解,
//     工具层零代码执行风险

// InstalledDir 返回 ~/.axoncode/skills 绝对路径,目录不存在不报错(Install 时会自动创建)。
func InstalledDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法定位用户目录: %w", err)
	}
	return filepath.Join(home, ".axoncode", "skills"), nil
}

// InstalledList 列出已安装在 ~/.axoncode/skills/ 下的 skill 元数据(name 字典序)。
// **跟 Loader.List() 不同 —— 这只看 axoncode 自己装的,不混进 ~/.claude / ~/.agents 那些**,
// 给 /skill-delete 防误删别人工具的 skill 用。
func InstalledList() ([]Metadata, error) {
	dir, err := InstalledDir()
	if err != nil {
		return nil, err
	}
	seen := map[string]Metadata{}
	scanDir(dir, "global", seen)
	out := make([]Metadata, 0, len(seen))
	for _, m := range seen {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Delete 只删除安装根下有普通 SKILL.md 的真实子目录。内置技能不可删除。
func Delete(name string) error {
	if err := validateSkillName(name); err != nil {
		return err
	}
	if IsBuiltin(name) {
		return fmt.Errorf("内置技能不可删除: %s", name)
	}
	path, err := InstalledDir()
	if err != nil {
		return err
	}
	root, err := openSkillRoot(path)
	if err == nil {
		defer root.Close()
		err = removeSkill(root, name)
	}
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("skill %q 不在 %s 下: %w", name, path, err)
	}
	return err
}

// 迁移旧版内置副本时也必须验证对象，不能只凭清单删除。
func removeSkill(root *os.Root, name string) error {
	dir, err := openSkillDir(root, name)
	if err != nil {
		return err
	}
	_, err = readDescriptor(dir)
	dir.Close()
	if err != nil {
		return fmt.Errorf("skill %q: %w", name, err)
	}
	return root.RemoveAll(name)
}

// InstallFromSource 按源 ID 装一个 skill。当前只支持内置 Clawhub。
// remoteRef = Clawhub slug,落到 ~/.axoncode/skills/<remoteRef>/。
//
// 安全防御:
//   - remoteRef 使用统一的技能名称规则
//   - Clawhub:ZIP 解压时拒 ..,总文件数 ≤ 256,总解压字节 ≤ 10MB
//   - 整个过程在 staging 目录里做,成功才 rename 到 target,失败 cleanup
//
// 同名已装报错,**不**静默覆盖(用户先 /skill-delete 再装语义清楚)。
func InstallFromSource(ctx context.Context, sourceID, remoteRef string) (string, error) {
	if err := validateSkillName(remoteRef); err != nil {
		return "", err
	}
	var source SkillSource
	for _, s := range ListSources() {
		if s.ID == sourceID && s.Enabled {
			source = s
			break
		}
	}
	if source.ID == "" {
		return "", fmt.Errorf("未找到源 id=%s", sourceID)
	}
	root, err := InstalledDir()
	if err != nil {
		return "", err
	}
	if source.Type != "clawhub" {
		return "", fmt.Errorf("未知源类型: %s", source.Type)
	}
	return installFromClawhub(ctx, source, remoteRef, root)
}

// 安全限制:防 zip slip / zip bomb。
const (
	maxInstallBytes = 10 * 1024 * 1024 // 10MB
	maxInstallFiles = 256
)

// installFromClawhub 下 ZIP → 防 zip slip/bomb 解压到 staging → atomic rename 到 target。
// SKILL.md 可能在 zip 根或一层子目录,自动剥层落到 ~/.axoncode/skills/<remoteRef>/;两者都没就 fail。
func installFromClawhub(ctx context.Context, src SkillSource, remoteRef, root string) (string, error) {
	return installSkill(root, remoteRef, func(stage *os.Root) error {
		return downloadClawhub(ctx, src, remoteRef, stage)
	})
}

func downloadClawhub(ctx context.Context, src SkillSource, remoteRef string, stage *os.Root) error {
	base := src.URL
	if base == "" {
		base = clawhubBase
	}
	ctx2, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	dl := fmt.Sprintf("%s/api/v1/download?slug=%s",
		strings.TrimRight(base, "/"), url.QueryEscape(remoteRef))
	req, err := http.NewRequestWithContext(ctx2, "GET", dl, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set("Accept", "application/zip")
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("Clawhub 下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("Clawhub 下载 HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	// 全文读进内存(zip.NewReader 需要随机访问)。LimitReader 多读 1 字节用来检测超限。
	zipBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxInstallBytes+1))
	if err != nil {
		return fmt.Errorf("读取下载: %w", err)
	}
	if len(zipBytes) > maxInstallBytes {
		return fmt.Errorf("压缩包超过 %dMB 上限(疑似异常)", maxInstallBytes/1024/1024)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return fmt.Errorf("ZIP 解析: %w", err)
	}

	// 找 SKILL.md:zip 根 / 一层子目录;都没就 fail
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, "/") {
			names = append(names, f.Name)
		}
	}
	strip := ""
	hasRoot := false
	for _, n := range names {
		if n == "SKILL.md" {
			hasRoot = true
			break
		}
	}
	if !hasRoot {
		nested := ""
		for _, n := range names {
			parts := strings.Split(n, "/")
			if len(parts) == 2 && parts[1] == "SKILL.md" {
				nested = n
				break
			}
		}
		if nested == "" {
			return fmt.Errorf("Clawhub 包里没有 SKILL.md(包含: %s)", strings.Join(names, ", "))
		}
		strip = nested[:strings.Index(nested, "/")+1]
	}

	var totalBytes int64
	var fileCount int
	for _, f := range zr.File {
		name := f.Name
		if strip != "" {
			if !strings.HasPrefix(name, strip) {
				continue
			}
			name = name[len(strip):]
		}
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		// 安全:拒 .. 和绝对路径
		if strings.Contains(name, "..") || strings.HasPrefix(name, "/") {
			return fmt.Errorf("ZIP 含可疑路径: %s", f.Name)
		}
		fileCount++
		if fileCount > maxInstallFiles {
			return fmt.Errorf("ZIP 文件数超 %d", maxInstallFiles)
		}
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || !f.Mode().IsRegular() {
			return fmt.Errorf("ZIP 含可疑路径或非普通文件: %s", f.Name)
		}
		dst, err := filepath.Localize(name)
		if err != nil {
			return fmt.Errorf("ZIP 路径无效: %w", err)
		}
		if err := stage.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		w, err := stage.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		remaining := int64(maxInstallBytes) - totalBytes + 1
		n, copyErr := io.Copy(w, io.LimitReader(rc, remaining))
		copyErr = errors.Join(copyErr, w.Close(), rc.Close())
		if copyErr != nil {
			return copyErr
		}
		totalBytes += n
		if totalBytes > maxInstallBytes {
			return fmt.Errorf("解压总大小超 %dMB 上限", maxInstallBytes/1024/1024)
		}
	}
	return nil
}

// Install 把 src 安装到 ~/.axoncode/skills/<dir>/,返回最终的 <dir>(skill 名)。
//
// 支持两种 src:
//   - GitHub URL(https://github.com/<owner>/<repo>(.git)?)→ git clone --depth 1
//   - 本地目录路径(/abs/path 或 ./rel 或 ~/...)→ 递归拷贝
//
// 安装前会查 SKILL.md 是否存在(repo 根或拷贝源根)。同名 skill 已存在则报错,
// 不静默覆盖(用户自己 /skill-delete 后再装,语义最清晰)。
func Install(src string) (string, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return "", fmt.Errorf("source 不能为空")
	}
	root, err := InstalledDir()
	if err != nil {
		return "", err
	}
	switch {
	case strings.HasPrefix(src, "https://github.com/"), strings.HasPrefix(src, "http://github.com/"):
		return installFromGitHub(src, root)
	case filepath.IsAbs(src),
		strings.HasPrefix(src, "/"),
		strings.HasPrefix(src, "./"),
		strings.HasPrefix(src, "../"),
		strings.HasPrefix(src, `.\`),
		strings.HasPrefix(src, `..\`),
		strings.HasPrefix(src, "~"):
		return installFromLocal(src, root)
	}
	return "", fmt.Errorf("无法识别 source(支持 https://github.com/... 或本地路径):%s", src)
}

// parseGitHubInstallURL 解析两种形式的 GitHub URL:
//
//	https://github.com/<owner>/<repo>                          → 单 skill 仓库,SKILL.md 在根
//	https://github.com/<owner>/<repo>/tree/<branch>/<subpath>  → 多 skill 仓库,装其中 <subpath> 子目录
//
// .git 后缀容忍。返回 cloneURL(剥掉 tree/... 给 git 用)、branch(可空)、subpath(可空)、
// baseName(最终装到的目录名 = subpath 的最后一段,或 repo 名)。
//
// 限制:branch 只取一段(tree/<branch>/...),所以名字带 `/` 的分支没法配子路径。这是
// URL 自身的歧义(github web 也是这样),无解。
func parseGitHubInstallURL(raw string) (cloneURL, branch, subpath, baseName string, err error) {
	s := strings.TrimSuffix(strings.TrimRight(raw, "/"), ".git")
	low := strings.ToLower(s)
	idx := strings.Index(low, "github.com/")
	if idx < 0 {
		return "", "", "", "", fmt.Errorf("不是合法 GitHub URL: %s", raw)
	}
	head := s[:idx+len("github.com/")]
	rest := s[idx+len("github.com/"):]
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", "", fmt.Errorf("不是合法 GitHub URL: %s", raw)
	}
	cloneURL = head + parts[0] + "/" + parts[1]
	baseName = parts[1]
	if len(parts) > 3 && parts[2] == "tree" {
		branch = parts[3]
		if len(parts) > 4 {
			subpath = strings.Join(parts[4:], "/")
			baseName = filepath.Base(subpath)
		}
	} else if len(parts) > 2 && parts[2] == "blob" {
		return "", "", "", "", fmt.Errorf("URL 指向文件而非目录,请改成 /tree/<branch>/<dir> 形式")
	}
	return cloneURL, branch, subpath, baseName, nil
}

// installFromGitHub 始终在独立临时目录克隆，只将选中的技能复制到安装暂存区。
func installFromGitHub(rawURL, root string) (string, error) {
	cloneURL, branch, subpath, name, err := parseGitHubInstallURL(rawURL)
	if err != nil {
		return "", err
	}
	if subpath != "" && (subpath == "." || !fs.ValidPath(subpath) || strings.Contains(subpath, "\\") || !filepath.IsLocal(subpath)) {
		return "", fmt.Errorf("非法 GitHub 子路径: %q", subpath)
	}
	return installSkill(root, name, func(stage *os.Root) error {
		tmp, err := os.MkdirTemp("", "axoncode-clone-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		cloneDir := filepath.Join(tmp, "repo")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		args := []string{"clone", "--depth", "1"}
		if branch != "" {
			args = append(args, "--branch", branch)
		}
		args = append(args, cloneURL, cloneDir)
		out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("git clone 失败: %w\n%s", err, strings.TrimSpace(string(out)))
		}
		repo, err := openSkillRoot(cloneDir)
		if err != nil {
			return err
		}
		selected := repo
		defer func() { selected.Close() }()
		if subpath != "" {
			for part := range strings.SplitSeq(subpath, "/") {
				next, err := openRealDir(part, selected.Lstat, selected.OpenRoot)
				if err != nil {
					return fmt.Errorf("打开仓库子目录 %q: %w", subpath, err)
				}
				selected.Close()
				selected = next
			}
		}
		err = copyTree(selected, stage)
		if subpath == "" && errors.Is(err, errMissingDescriptor) {
			return fmt.Errorf("仓库 %s 根目录%w。多技能仓库请使用 /tree/<branch>/<skill-dir> 指定子目录", cloneURL, err)
		}
		if err != nil {
			return fmt.Errorf("GitHub 技能来源 %s: %w", rawURL, err)
		}
		return nil
	})
}

// installFromLocal 把 src 目录递归拷贝到 root/<basename>/。
// src 必须是个含 SKILL.md 的目录;同名已装则报错。
func installFromLocal(rawSrc, root string) (string, error) {
	src := rawSrc
	if strings.HasPrefix(src, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("解析 ~ 失败: %w", err)
		}
		src = filepath.Join(home, strings.TrimPrefix(src, "~"))
	}
	abs, err := filepath.Abs(src)
	if err != nil {
		return "", fmt.Errorf("解析路径失败: %w", err)
	}
	name := filepath.Base(abs)
	if err := validateSkillName(name); err != nil {
		return "", err
	}
	source, err := openSkillRoot(abs)
	if err != nil {
		return "", fmt.Errorf("源目录不存在或不可访问: %w", err)
	}
	defer source.Close()
	return installSkill(root, name, func(stage *os.Root) error {
		if err := copyTree(source, stage); err != nil {
			return fmt.Errorf("源目录 %q: %w", abs, err)
		}
		return nil
	})
}

// copyTree 只复制普通文件和目录，避免通过源链接读取其他目录。
func copyTree(src, dst *os.Root) error {
	if err := checkDescriptor(src); err != nil {
		return err
	}
	destInfo, err := dst.Stat(".")
	if err != nil {
		return err
	}
	return fs.WalkDir(src.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Localize(path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			if os.SameFile(info, destInfo) {
				return fmt.Errorf("源目录不能包含安装目标")
			}
			return dst.MkdirAll(rel, 0755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("技能文件 %q 是符号链接", path)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("技能文件 %q 不是普通文件", path)
		}
		in, err := src.Open(rel)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := dst.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Close())
	})
}
