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
