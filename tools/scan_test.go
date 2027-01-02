package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanCancellation(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("match"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	err := scanFiles(ctx, dir, func(string, os.FileInfo) error { n++; cancel(); return nil })
	if n != 1 || err != context.Canceled {
		t.Fatal(n, err)
	}
	for _, name := range []string{"List", "Tree", "Glob", "Grep"} {
		tool := Find(name)
		args := map[string]any{"path": dir, "pattern": "*"}
		if name == "Grep" {
			args["pattern"] = "match"
		}
		if r := tool.ExecuteContext(ctx, args); r.Success || !strings.Contains(r.Output, "canceled") {
			t.Fatal(name, r)
		}
		if r := tool.ExecuteContext(t.Context(), args); !r.Success || !strings.Contains(r.Output, "a") {
			t.Fatal(name, r)
		}
	}
	b := scanBudget{entries: maxScanEntries - 1}
	if _, e := b.readDir(t.Context(), dir); e != errScanLimit {
		t.Fatal(e)
	}
}

func TestScanRootAlias(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "dir")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "a.txt")
	if err := os.WriteFile(p, []byte("match"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skip(err)
	}
	link := filepath.Join(root, "copy.txt")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "loop")); err != nil {
		t.Fatal(err)
	}
	for name, pat := range map[string]string{"Glob": "*.txt", "Grep": "match"} {
		r := Find(name).ExecuteContext(t.Context(), map[string]any{"path": alias, "pattern": pat})
		if !r.Success || !strings.Contains(r.Output, "a.txt") || strings.Contains(r.Output, "copy.txt") || strings.Contains(r.Output, "loop") {
			t.Error(name, r)
		}
	}
	if r := GrepFile(map[string]any{"path": link, "pattern": "match"}); !r.Success || !strings.Contains(r.Output, "match") {
		t.Fatal(r)
	}
}
func TestScanExactLimit(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(strings.Repeat("a", maxScanOutput))
	if got := scanResult(t.Context(), &sb, nil); got.Output != sb.String() {
		t.Fatal("incorrect truncation notice")
	}
}

func TestScanSkipsDeepSubtree(t *testing.T) {
	root := t.TempDir()
	dir := root
	for range maxScanDepth + 1 {
		dir = filepath.Join(dir, "a")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "z.txt"), []byte("match"), 0600); err != nil {
		t.Fatal(err)
	}
	r := GrepFile(map[string]any{"path": root, "pattern": "match"})
	if !r.Success || !strings.Contains(r.Output, "z.txt") || !strings.Contains(r.Output, errScanDepth.Error()) {
		t.Fatal(r)
	}
}
