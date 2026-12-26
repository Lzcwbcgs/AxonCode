package skill

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testSkillRoot(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	root, err := InstalledDir()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func putSkill(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func requireSkillError(t *testing.T, err error, reason string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("want %q, got %v", reason, err)
	}
}

func TestSkillNamesRejectBeforeAccess(t *testing.T) {
	root := testSkillRoot(t)
	putSkill(t, root, "root")
	putSkill(t, filepath.Dir(root), "parent")
	putSkill(t, filepath.Join(root, "other"), "keep")
	l := New(nil, []string{root})
	for _, name := range []string{"", ".", "..", "...", "other.", " other", "other ", "./other", "other/..", "..\\other", strings.Repeat("x", 65)} {
		t.Run(name, func(t *testing.T) {
			_, err := l.Load(name)
			requireSkillError(t, err, "非法")
			requireSkillError(t, Delete(name), "非法")
			_, err = InstallFromSource(t.Context(), SourceIDClawhub, name)
			requireSkillError(t, err, "非法")
		})
	}
	for _, src := range []string{"https://github.com/user/.", "https://github.com/user/..", "https://github.com/user/repo/tree/main/../other"} {
		_, err := Install(src)
		requireSkillError(t, err, "非法")
	}
	for dir, want := range map[string]string{root: "root", filepath.Dir(root): "parent", filepath.Join(root, "other"): "keep"} {
		b, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if err != nil || string(b) != want {
			t.Fatalf("changed %s: %q %v", dir, b, err)
		}
	}
}

func TestSkillDirectoryIdentity(t *testing.T) {
	root := testSkillRoot(t)
	putSkill(t, filepath.Join(root, "other"), "keep")
	src := filepath.Join(t.TempDir(), "demo.v2-1_ok")
	putSkill(t, src, "---\nname: other\ndescription: demo\n---\ninstalled")
	name, err := Install(src)
	if err != nil {
		t.Fatal(err)
	}
	l := New(nil, []string{root})
	list, err := InstalledList()
	if err != nil || len(list) != 2 || list[0].Name != name || list[0].Description != "demo" {
		t.Fatalf("list: %+v %v", list, err)
	}
	got, err := l.Load(name)
	if err != nil || got.Name != name || got.Body != "installed" {
		t.Fatalf("load: %+v %v", got, err)
	}
	if err := Delete(name); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Load(name); err == nil {
		t.Fatal("deleted skill still available")
	}
	if got, err := l.Load("other"); err != nil || got.Body != "keep" {
		t.Fatalf("other skill changed: %+v %v", got, err)
	}
	for builtin := range BuiltinNames() {
		putSkill(t, filepath.Join(root, builtin), "override")
		requireSkillError(t, Delete(builtin), "内置")
		if got, err := l.Load(builtin); err != nil || got.Body != "override" {
			t.Fatalf("lost disk override: %+v %v", got, err)
		}
		break
	}
}

func TestUnmanagedSkillDirectories(t *testing.T) {
	root := testSkillRoot(t)
	l := New(nil, []string{root})
	for _, name := range []string{"empty", "directory", "invalid"} {
		path := filepath.Join(root, name)
		reason := "没有 SKILL.md"
		if name == "directory" {
			path = filepath.Join(path, "SKILL.md")
			reason = "普通文件"
		}
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		if name == "invalid" {
			putSkill(t, path, "---\nname: [\n---\n")
			reason = "frontmatter"
		}
		_, err := l.Load(name)
		requireSkillError(t, err, reason)
		deleteErr := Delete(name)
		requireSkillError(t, deleteErr, reason)
		requireSkillError(t, deleteErr, name)
		if strings.Contains(deleteErr.Error(), "符号链接") {
			t.Fatal(deleteErr)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(t.TempDir(), "broken")
	putSkill(t, src, "---\nname: [\n---\n")
	_, err := Install(src)
	requireSkillError(t, err, "frontmatter")
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 3 {
		t.Fatalf("staging leak: %v %v", entries, err)
	}
	if list, err := InstalledList(); err != nil || len(list) != 0 {
		t.Fatalf("unexpected skills: %+v %v", list, err)
	}
}

func TestSkillRedirects(t *testing.T) {
	for _, kind := range []string{"root", "child", "descriptor", "dangling"} {
		t.Run(kind, func(t *testing.T) {
			root := testSkillRoot(t)
			outside := t.TempDir()
			real := filepath.Join(outside, "demo")
			putSkill(t, real, "outside")
			target, link := real, filepath.Join(root, "demo")
			switch kind {
			case "root":
				target, link = outside, root
			case "descriptor":
				target, link = filepath.Join(real, "SKILL.md"), filepath.Join(link, "SKILL.md")
			case "dangling":
				target = filepath.Join(outside, "missing")
			}
			if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skip(err)
			}
			l := New(nil, []string{root})
			_, err := l.Load("other.")
			requireSkillError(t, err, "非法")
			_, err = l.Load("demo")
			requireSkillError(t, err, "符号链接")
			requireSkillError(t, Delete("demo"), "符号链接")
			if list, _ := InstalledList(); len(list) != 0 {
				t.Fatalf("listed link: %+v", list)
			}
			src := filepath.Join(t.TempDir(), "demo")
			putSkill(t, src, "new")
			if _, err := Install(src); err == nil {
				t.Fatal("installed through link")
			}
			if _, err := os.Lstat(link); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(filepath.Join(real, "SKILL.md")); err != nil || string(b) != "outside" {
				t.Fatalf("changed target %q %v", b, err)
			}
		})
	}
}

// 用本地 Git 仓库替代网络，覆盖整仓和子目录两条实际 clone 路径。
func TestGitHubSkillStaging(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	root := testSkillRoot(t)
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	putSkill(t, repo, "root")
	putSkill(t, filepath.Join(repo, "skills", "demo"), "nested")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgSign=false", "commit", "-m", "fixture")
	const url = "https://github.com/example/test-repo"
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+filepath.ToSlash(repo)+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", url)
	l := New(nil, []string{root})
	for _, tc := range []struct{ suffix, name, body string }{
		{"", "test-repo", "root"}, {"/tree/main/skills/demo", "demo", "nested"},
	} {
		name, err := Install(url + tc.suffix)
		if err != nil || name != tc.name {
			t.Fatalf("install %q: %v", name, err)
		}
		got, err := l.Load(name)
		if err != nil || got.Body != tc.body {
			t.Fatalf("load: %+v %v", got, err)
		}
		if err := Delete(name); err != nil {
			t.Fatal(err)
		}
	}

	git("rm", "SKILL.md")
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgSign=false", "commit", "-m", "multi-skill")
	for _, tc := range []struct{ suffix, hint string }{
		{"", "/tree/<branch>/<skill-dir>"}, {"/tree/main/skills", "/tree/main/skills"},
	} {
		_, err := Install(url + tc.suffix)
		requireSkillError(t, err, "没有 SKILL.md")
		requireSkillError(t, err, url)
		requireSkillError(t, err, tc.hint)
		if strings.Contains(err.Error(), "axoncode-clone-") {
			t.Fatal(err)
		}
	}
}

func TestSkillStagingIsPrivate(t *testing.T) {
	root := testSkillRoot(t)
	const name = ".staging+unfinished"
	dir := filepath.Join(root, name)
	putSkill(t, dir, "partial")
	l := &Loader{GlobalDirs: []string{root}}
	if got := l.List(); len(got) != 0 {
		t.Fatalf("listed staging: %+v", got)
	}
	if got, err := InstalledList(); err != nil || len(got) != 0 {
		t.Fatalf("installed staging: %+v %v", got, err)
	}
	requireSkillError(t, Delete(name), "非法")
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
}

func TestSkillLookupOrder(t *testing.T) {
	dirs := []string{t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()}
	for i, body := range []string{"first", "global", "workspace", "last"} {
		putSkill(t, filepath.Join(dirs[i], "demo"), body)
	}
	l := &Loader{GlobalDirs: dirs[:2], WorkspaceDirs: dirs[2:]}
	for _, want := range []string{"last", "global"} {
		list := l.List()
		s, err := l.Load("demo")
		if err != nil || len(list) != 1 || s.Body != want || s.Path != list[0].Path {
			t.Fatalf("list %+v, loaded %+v: %v", list, s, err)
		}
		l.WorkspaceDirs = nil
	}
}

func TestBuiltinCaseProtection(t *testing.T) {
	root := testSkillRoot(t)
	const name = "OpenSpec"
	putSkill(t, filepath.Join(root, name), "custom")
	want := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	if !IsBuiltin("openspec") || IsBuiltin(name) != want {
		t.Fatal("unexpected builtin classification")
	}
	err := Delete(name)
	if want {
		requireSkillError(t, err, "内置")
	} else if err != nil {
		t.Fatal(err)
	}
}

func TestSkillFileIsNotDirectory(t *testing.T) {
	root := testSkillRoot(t)
	putSkill(t, root, "root")
	l := New(nil, []string{root})
	_, err := l.Load("SKILL.md")
	requireSkillError(t, err, "不是目录")
	if strings.Contains(err.Error(), "符号链接") {
		t.Fatal(err)
	}
}

func TestCleanupSkipsBrokenCopiesOnce(t *testing.T) {
	root := testSkillRoot(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(root, "openspec")
	putSkill(t, broken, "---\nname: [\n---\n")
	marker := filepath.Join(root, manifestFile)
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	CleanupExtractedBuiltins(home)
	if _, err := os.Stat(broken); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker: %v", err)
	}
	putSkill(t, broken, "user replacement")
	CleanupExtractedBuiltins(home)
	if _, err := os.Stat(broken); err != nil {
		t.Fatal(err)
	}
}
