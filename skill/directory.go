package skill

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var skillNamePattern = regexp.MustCompile("^[a-zA-Z0-9._-]{1,64}$")

// 技能名必须是单个目录项。拒绝 Windows 会折叠的尾点和本机保留名。
func validateSkillName(name string) error {
	if !skillNamePattern.MatchString(name) {
		return fmt.Errorf("非法 skill 名 %q：仅允许 1~64 个英文字母、数字、点、下划线或连字符", name)
	}
	if strings.HasSuffix(name, ".") || !filepath.IsLocal(name) {
		return fmt.Errorf("非法 skill 名 %q：不能使用特殊目录、保留名或以点结尾", name)
	}
	return nil
}

// 先拒绝链接，再比对打开的目录身份。后续操作以目录句柄为边界。
func openSkillRoot(path string) (*os.Root, error) {
	return openRealDir(path, os.Lstat, os.OpenRoot)
}

func openRealDir(path string, lstat func(string) (os.FileInfo, error), open func(string) (*os.Root, error)) (*os.Root, error) {
	info, err := lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("技能目录 %q 是符号链接", path)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("技能路径 %q 不是目录", path)
	}
	dir, err := open(path)
	if err != nil {
		return nil, err
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, fmt.Errorf("技能目录 %q 已变更", path)
	}
	return dir, nil
}

func openSkillDir(root *os.Root, name string) (*os.Root, error) {
	if err := validateSkillName(name); err != nil {
		return nil, err
	}
	return openRealDir(name, root.Lstat, root.OpenRoot)
}

var errMissingDescriptor = errors.New("没有 SKILL.md")

func checkDescriptor(dir *os.Root) error {
	info, err := dir.Lstat("SKILL.md")
	if errors.Is(err, os.ErrNotExist) {
		return errMissingDescriptor
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("SKILL.md 是符号链接")
	}
	if !info.Mode().IsRegular() {
		return errors.New("SKILL.md 不是普通文件")
	}
	return nil
}

func checkAvailable(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("skill %q 的安装目标是符号链接", name)
	}
	return fmt.Errorf("skill 安装目标 %q 已存在", name)
}

// 三种来源均只填充独占的临时目录。名称含 +，扫描器不会将半成品当作技能。
func installSkill(path, name string, populate func(*os.Root) error) (string, error) {
	if err := validateSkillName(name); err != nil {
		return "", err
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		return "", fmt.Errorf("创建技能根目录: %w", err)
	}
	root, err := openSkillRoot(path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := checkAvailable(root, name); err != nil {
		return "", err
	}
	stage := ".staging+" + rand.Text()
	if err := root.Mkdir(stage, 0755); err != nil {
		return "", err
	}
	defer root.RemoveAll(stage)
	dir, err := openRealDir(stage, root.Lstat, root.OpenRoot)
	if err != nil {
		return "", err
	}
	err = populate(dir)
	if err == nil {
		_, err = readDescriptor(dir)
	}
	dir.Close()
	if err != nil {
		return "", fmt.Errorf("安装 skill %q: %w", name, err)
	}
	if err := checkAvailable(root, name); err != nil {
		return "", err
	}
	if err := root.Rename(stage, name); err != nil {
		return "", fmt.Errorf("安装 skill %q: %w", name, err)
	}
	return name, nil
}
