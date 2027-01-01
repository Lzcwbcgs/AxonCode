package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func requireConflict(t *testing.T, result ToolResult) {
	t.Helper()
	if result.Success || !strings.Contains(result.Output, "冲突") || !strings.Contains(result.Output, "Read") {
		t.Fatal(result)
	}
}

func TestFileVersionsStaleRead(t *testing.T) {
	path := batchFixture(t, "target\nold")
	t.Chdir(filepath.Dir(path))
	alias := filepath.Join(t.TempDir(), "alias")
	batchDirectoryLink(t, filepath.Dir(path), alias)
	var v FileVersions
	read := map[string]any{"path": filepath.Base(path), "limit": 1}
	if r := v.ReadFile(read); !r.Success {
		t.Fatal(r)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("target\nnew"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	write := map[string]any{"path": filepath.Join(alias, filepath.Base(path)), "content": "done"}
	single := map[string]any{"path": path, "old_string": "target", "new_string": "next"}
	batch := map[string]any{"path": path, "edits": []any{batchPair("target", "next")}}
	requireConflict(t, v.WriteFile(write))
	result := v.EditFile(single)
	requireConflict(t, result)
	if strings.Contains(result.Output, "读取失败") {
		t.Fatal(result.Output)
	}
	requireConflict(t, v.EditFile(batch))
	checkBatchFile(t, path, "target\nnew")
	if _, ok := RecordedEditLine(path, "target"); ok {
		t.Fatal("conflict cached a line")
	}
	if r := v.ReadFile(read); !r.Success {
		t.Fatal(r)
	}
	if r := v.EditFile(single); !r.Success {
		t.Fatal(r)
	}
	if r := v.WriteFile(write); !r.Success {
		t.Fatal(r)
	}
	checkBatchFile(t, path, "done")
}

func TestFileVersionsCreationAndReplacement(t *testing.T) {
	path := batchFixture(t, "old")
	var v FileVersions
	args := map[string]any{"path": path, "content": "mine"}
	requireConflict(t, v.WriteFile(args))
	if r := v.ReadFile(args); !r.Success {
		t.Fatal(r)
	}
	if err := os.WriteFile(path+".new", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	requireConflict(t, v.WriteFile(args))
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	requireConflict(t, v.WriteFile(args))
	checkBatchFile(t, path, "old")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if v.ReadFile(args).Success {
		t.Fatal("expected missing")
	}
	if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	requireConflict(t, v.WriteFile(args))
	if err := v.commit(t.Context(), path, testTarget(t, path), fileVersion{}, "mine"); err == nil {
		t.Fatal("exclusive creation overwrote a file")
	}
	checkBatchFile(t, path, "external")
}

func TestFileVersionsPreview(t *testing.T) {
	path := batchFixture(t, "abc")
	var v FileVersions
	args := map[string]any{"path": path, "edits": []any{batchPair("a", "A")}, "dry_run": true}
	if r := v.EditFile(args); !r.Success {
		t.Fatal(r)
	}
	if err := os.WriteFile(path, []byte("abx"), 0600); err != nil {
		t.Fatal(err)
	}
	args["dry_run"] = false
	requireConflict(t, v.EditFile(args))
	checkBatchFile(t, path, "abx")
	args["dry_run"] = true
	if r := v.EditFile(args); !r.Success {
		t.Fatal(r)
	}
	args["dry_run"] = false
	if r := v.EditFile(args); !r.Success {
		t.Fatal(r)
	}
	checkBatchFile(t, path, "Abx")
}

func TestFileVersionsCompetingAgents(t *testing.T) {
	path := batchFixture(t, "abc")
	var a, b FileVersions
	for _, v := range []*FileVersions{&a, &b} {
		if r := v.ReadFile(map[string]any{"path": path}); !r.Success {
			t.Fatal(r)
		}
	}
	results := make(chan ToolResult, 2)
	go func() { results <- a.WriteFile(map[string]any{"path": path, "content": "abC"}) }()
	go func() { results <- b.EditFile(map[string]any{"path": path, "old_string": "a", "new_string": "A"}) }()
	x, y := <-results, <-results
	if x.Success == y.Success {
		t.Fatal(x, y)
	}
	if x.Success {
		x = y
	}
	if !strings.Contains(x.Output, "冲突") {
		t.Fatal(x)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "abC" && string(data) != "Abc" {
		t.Fatal(string(data), err)
	}
}

func TestFileVersionsDisplayDoesNotRefreshPreview(t *testing.T) {
	path := batchFixture(t, "abc")
	if match, ok := PreviewEditFile(path, "a", false); !ok || match.Line == 0 {
		t.Fatal(match)
	}
	if err := os.WriteFile(path, []byte("axy"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := DisplayEditFile(path, "a", false); !ok {
		t.Fatal("display failed")
	}
	requireConflict(t, EditFile(map[string]any{"path": path, "old_string": "a", "new_string": "A"}))
	checkBatchFile(t, path, "axy")
}

func TestFileVersionsAliasRetarget(t *testing.T) {
	first, second := batchFixture(t, "abc"), batchFixture(t, "abc")
	alias := filepath.Join(t.TempDir(), "link")
	batchDirectoryLink(t, filepath.Dir(first), alias)
	args := map[string]any{"path": filepath.Join(alias, filepath.Base(first)), "old_string": "a", "new_string": "A"}
	var v FileVersions
	if r := v.ReadFile(args); !r.Success {
		t.Fatal(r)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	batchDirectoryLink(t, filepath.Dir(second), alias)
	requireConflict(t, v.EditFile(args))
	upper := filepath.Join(filepath.Dir(alias), "LINK", "BATCH.TXT")
	if _, err := os.Stat(upper); err == nil {
		args["path"] = upper
		requireConflict(t, v.EditFile(args))
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	checkBatchFile(t, second, "abc")
}

func TestFileVersionsCreateThenOverwrite(t *testing.T) {
	var v FileVersions
	path := filepath.Join(t.TempDir(), "new")
	useWorkspace(t, filepath.Dir(path))
	args := map[string]any{"path": path}
	if v.ReadFile(args).Success {
		t.Fatal("expected missing")
	}
	for _, content := range []string{"first", "second"} {
		args["content"] = content
		if r := v.WriteFile(args); !r.Success {
			t.Fatal(r)
		}
		checkBatchFile(t, path, content)
	}
}

func TestFileVersionsReadLimit(t *testing.T) {
	path := batchFixture(t, "abc")
	info, data, err := testTarget(t, path).snapshot(3)
	if err != nil || string(data) != "abc" {
		t.Fatal(string(data), err)
	}
	if _, _, err := testTarget(t, path).snapshot(2); !errors.Is(err, errSnapshotTooLarge) {
		t.Fatal(err)
	}
	// The stream grew after f.Stat. Stop on the first byte past the limit.
	r := strings.NewReader("abcde")
	if _, err := readSnapshot(r, info, 3); !errors.Is(err, errSnapshotTooLarge) || r.Len() != 1 {
		t.Fatal(err, r.Len())
	}
	var v FileVersions
	args := map[string]any{"path": path, "content": "new"}
	if res := v.ReadFile(args); !res.Success {
		t.Fatal(res)
	}
	if err := os.Truncate(path, 10*1024*1024+1); err != nil {
		t.Fatal(err)
	}
	if res := v.ReadFile(args); res.Success || !strings.Contains(res.Output, "文件过大") {
		t.Fatal(res)
	}
	requireConflict(t, v.WriteFile(args))
}

func TestFileVersionsOverwriteUsesDigest(t *testing.T) {
	path := batchFixture(t, "abc")
	var v FileVersions
	if r := v.ReadFile(map[string]any{"path": path}); !r.Success {
		t.Fatal(r)
	}
	target := testTarget(t, path)
	version, data, err := v.snapshot(path, target, true)
	if err != nil || data != nil {
		t.Fatal("overwrite should not buffer the original", err)
	}
	if err := os.WriteFile(path, []byte("xyz"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, version.info.ModTime(), version.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := v.commit(t.Context(), path, target, version, "bad"); !errors.Is(err, errFileConflict) {
		t.Fatal(err)
	}
	checkBatchFile(t, path, "xyz")
}

func TestCanceledFileToolsDoNotPublish(t *testing.T) {
	path := batchFixture(t, "old")
	created := filepath.Join(filepath.Dir(path), "new.txt")
	var v FileVersions
	ctx, cancel := context.WithCancel(WithFileVersions(t.Context(), &v))
	cancel()
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"Read", map[string]any{"path": path}},
		{"Update", map[string]any{"path": path, "edits": []any{batchPair("old", "new")}, "dry_run": true}},
		{"Update", map[string]any{"path": path, "old_string": "old", "new_string": "new"}},
		{"Update", map[string]any{"path": path, "edits": []any{batchPair("old", "new")}}},
		{"Write", map[string]any{"path": created, "content": "new"}},
	} {
		got := Find(tc.name).ExecuteContext(ctx, tc.args)
		if got.Success || !strings.Contains(got.Output, context.Canceled.Error()) {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
	checkBatchFile(t, path, "old")
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatalf("unexpected create: %v", err)
	}
	if len(v.files) != 0 || len(v.aliases) != 0 {
		t.Fatal("canceled operation changed the baseline")
	}
}
