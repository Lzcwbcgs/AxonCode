package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func useWorkspace(t *testing.T, dir string) {
	t.Helper()
	prev := sbWorkspace.Load()
	t.Cleanup(func() { sbWorkspace.Store(prev) })
	SetSandboxWorkspace(dir)
}

func testTarget(t *testing.T, path string) fileTarget {
	t.Helper()
	target, err := confineToWorkspace(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(target.close)
	return target
}

func batchFixture(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	useWorkspace(t, dir)
	path := filepath.Join(dir, "batch.txt")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	target, err := physicalExistingPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return target
}
func checkBatchFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("got %q, %v; want %q", data, err, want)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected files %v: %v", entries, err)
	}
}
func batchPair(old, new string) map[string]any {
	return map[string]any{"old_string": old, "new_string": new}
}

func TestBatchUpdateSnapshot(t *testing.T) {
	const original = "头\r\n中文🐈甲乙\r\n末尾"
	path := batchFixture(t, original)
	args := map[string]any{"path": path, "dry_run": true, "edits": []any{
		batchPair("乙", "丙"), batchPair("头\n", "开\n头\n"), batchPair("甲", "乙"), batchPair("末尾", ""),
	}}
	for _, preview := range []bool{true, false} {
		args["dry_run"] = preview
		r := Find("Update").Executor(args)
		if !r.Success {
			t.Fatal(r.Output)
		}
		for _, part := range []string{"edits[0] 原文第 2 行第 5 列", "edits[3] 原文第 3 行第 1 列", "-中文🐈甲乙", "+中文🐈乙丙", "-末尾", "@@ "} {
			if !strings.Contains(r.Output, part) {
				t.Fatalf("missing %q in %s", part, r.Output)
			}
		}
		if preview {
			checkBatchFile(t, path, original)
		} else {
			checkBatchFile(t, path, "开\r\n头\r\n中文🐈乙丙\r\n")
		}
	}
}

func TestBatchUpdateRejectsDirectory(t *testing.T) {
	path := t.TempDir()
	useWorkspace(t, path)
	if _, _, err := testTarget(t, path).snapshot(-1); err == nil {
		t.Fatal("accepted directory snapshot")
	}
	if f, _, err := testTarget(t, path).openBatchFile(os.O_RDONLY); err == nil {
		f.Close()
		t.Fatal("accepted directory handle")
	}
}

func TestBatchUpdateFileSymlink(t *testing.T) {
	path := batchFixture(t, "old")
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	for _, args := range []map[string]any{
		{"path": link, "old_string": "old", "new_string": "single"},
		{"path": link, "edits": []any{batchPair("single", "batch")}},
	} {
		if r := EditFile(args); !r.Success {
			t.Fatal(r.Output)
		}
		if target, err := os.Readlink(link); err != nil || target != path {
			t.Fatalf("link changed: %q %v", target, err)
		}
	}
	checkBatchFile(t, path, "batch")
}

func TestBatchUpdateRejectsWholeBatch(t *testing.T) {
	const src = "abc aaa"
	path := batchFixture(t, src)
	for _, tc := range []struct {
		item   any
		reason string
	}{
		{batchPair("inserted", "x"), "未找到"},
		{batchPair("aa", "x"), "多处"},
		{batchPair("a", "x"), "多处"},
		{batchPair("bc", "x"), "重叠"},
		{batchPair("abc", "x"), "重叠"},
		{map[string]any{"old_string": "aaa"}, "new_string"},
		{map[string]any{"old_string": "aaa", "new_string": "", "path": "other"}, "仅允许"},
		{map[string]any{"old_string": "aaa", "new_string": "", "replace_all": false}, "仅允许"},
	} {
		r := EditFile(map[string]any{"path": path, "edits": []any{batchPair("abc", "inserted"), tc.item}})
		if r.Success || !strings.Contains(r.Output, "edits[1]") || !strings.Contains(r.Output, tc.reason) {
			t.Errorf("%s: %s", tc.reason, r.Output)
		}
		checkBatchFile(t, path, src)
	}
}
func TestBatchUpdateReadOnly(t *testing.T) {
	path := batchFixture(t, "abc")
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0600)
	r := EditFile(map[string]any{"path": path, "edits": []any{batchPair("a", "b"), batchPair("c", "d")}})
	if r.Success || !strings.Contains(r.Output, "写入失败") || !strings.Contains(r.Output, path) || !strings.Contains(r.Output, "本批次未提交") {
		t.Fatal(r.Output)
	}
	checkBatchFile(t, path, "abc")
}
func TestBatchUpdateConcurrentChange(t *testing.T) {
	path := batchFixture(t, "old")
	target := testTarget(t, path)
	info, _, err := target.snapshot(-1)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = new(FileVersions).commit(t.Context(), path, target, fingerprint(info, []byte("old")), "bad"); err == nil {
		t.Fatal("accepted stale snapshot")
	}
	checkBatchFile(t, path, "new")
}

func TestBatchUpdateCompetingCommits(t *testing.T) {
	path := batchFixture(t, "old")
	target := testTarget(t, path)
	info, _, err := target.snapshot(-1)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan string, 2)
	for _, next := range []string{"first", "second"} {
		go func() {
			if new(FileVersions).commit(t.Context(), path, target, fingerprint(info, []byte("old")), next) != nil {
				results <- ""
				return
			}
			results <- next
		}()
	}
	a, b := <-results, <-results
	if (a == "") == (b == "") {
		t.Fatalf("expected one successful commit, got %q and %q", a, b)
	}
	checkBatchFile(t, path, a+b)
}

func TestBatchUpdateMixedEndings(t *testing.T) {
	path := batchFixture(t, "a\n中\r\nb\nc\r\nd\n")
	r := EditFile(map[string]any{"path": path, "edits": []any{batchPair("b", "B\n2"), batchPair("c\nd", "D")}})
	if !r.Success {
		t.Fatal(r.Output)
	}
	checkBatchFile(t, path, "a\n中\r\nB\r\n2\nD\n")
}

func TestBatchUpdateNoNetChange(t *testing.T) {
	path := batchFixture(t, "ab")
	r := EditFile(map[string]any{"path": path, "edits": []any{batchPair("a", ""), batchPair("b", "ab")}})
	if r.Success || !strings.Contains(r.Output, "内容未变") {
		t.Fatal(r.Output)
	}
	checkBatchFile(t, path, "ab")
}

func TestBatchUpdateExactOnly(t *testing.T) {
	path := batchFixture(t, "\tfoo\nbar")
	for _, old := range []string{"  foo", "foo\\nbar"} {
		r := EditFile(map[string]any{"path": path, "edits": []any{batchPair(old, "X")}})
		if r.Success || !strings.Contains(r.Output, "缩进") {
			t.Fatal(r.Output)
		}
	}
	checkBatchFile(t, path, "\tfoo\nbar")
}

func TestBatchUpdateSameContentReplacement(t *testing.T) {
	path := batchFixture(t, "old")
	target := testTarget(t, path)
	info, _, err := target.snapshot(-1)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path+".new", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	if err = new(FileVersions).commit(t.Context(), path, target, fingerprint(info, []byte("old")), "bad"); err == nil {
		t.Fatal("accepted replaced file")
	}
	checkBatchFile(t, path, "old")
}

func TestBatchUpdateHardLink(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("platform metadata checks unavailable")
	}
	path := batchFixture(t, "old")
	link := filepath.Join(t.TempDir(), "other")
	if err := os.Link(path, link); err != nil {
		t.Skip(err)
	}
	r := EditFile(map[string]any{"path": path, "edits": []any{batchPair("old", "new")}})
	if r.Success || !strings.Contains(r.Output, "硬链接") {
		t.Fatal(r.Output)
	}
	checkBatchFile(t, path, "old")
	checkBatchFile(t, link, "old")
}

func TestBatchUpdateTempPermission(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires unprivileged Unix user")
	}
	path := batchFixture(t, "old")
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	r := EditFile(map[string]any{"path": path, "edits": []any{batchPair("old", "new")}})
	if r.Success || !strings.Contains(r.Output, "本批次未提交") {
		t.Fatal(r.Output)
	}
	checkBatchFile(t, path, "old")
}

func batchDirectoryLink(t *testing.T, dir, link string) {
	t.Helper()
	if err := os.Symlink(dir, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// Windows 未开开发者模式时使用无需管理员权限的目录联接。
		cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
}

func TestBatchUpdateLinkedWorkspace(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "workspace")
	batchDirectoryLink(t, root, alias)
	useWorkspace(t, alias)
	path := filepath.Join(alias, "nested", "demo")
	real := filepath.Join(root, "nested", "demo")
	if r := WriteFile(map[string]any{"path": path, "content": "abc"}); !r.Success {
		t.Fatal(r.Output)
	}
	a, b := testTarget(t, path), testTarget(t, real)
	if a.abs != b.abs {
		t.Fatalf("different lock paths %q %q", a.abs, b.abs)
	}
	if r := EditFile(map[string]any{"path": path, "edits": []any{batchPair("a", "A")}}); !r.Success {
		t.Fatal(r.Output)
	}

	// 同一个片段只能被一个提交成功替换。
	results := make(chan ToolResult, 2)
	go func() { results <- EditFile(map[string]any{"path": path, "old_string": "Abc", "new_string": "single"}) }()
	go func() { results <- EditFile(map[string]any{"path": real, "edits": []any{batchPair("Abc", "batch")}}) }()
	first, second := <-results, <-results
	if first.Success == second.Success {
		t.Fatalf("%+v %+v", first, second)
	}
	data, err := os.ReadFile(real)
	if err != nil || string(data) != "single" && string(data) != "batch" {
		t.Fatalf("%q: %v", data, err)
	}

	outside := batchFixture(t, "old")
	SetSandboxWorkspace(alias)
	batchDirectoryLink(t, filepath.Dir(outside), filepath.Join(root, "escape"))
	escape := filepath.Join(alias, "escape", filepath.Base(outside))
	for _, r := range []ToolResult{
		WriteFile(map[string]any{"path": escape, "content": "bad"}),
		EditFile(map[string]any{"path": escape, "old_string": "old", "new_string": "bad"}),
		EditFile(map[string]any{"path": escape, "edits": []any{batchPair("old", "bad")}}),
	} {
		if r.Success || !strings.Contains(r.Output, "workspace 外") {
			t.Fatal(r.Output)
		}
	}
	checkBatchFile(t, outside, "old")
}
