package codegraph

import (
	"os"
	"path/filepath"
	"testing"
)

// A root alias must produce exactly the same keys as the initial WalkDir,
// even when the changed file no longer exists and cannot be resolved.
func TestIncrementalRootSpellings(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "src")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "link")
	other := filepath.Join(dir, "second")
	for _, link := range []string{alias, other} {
		if err := os.Symlink(real, link); err != nil {
			t.Skipf("directory symlink unavailable: %v", err)
		}
	}
	for _, tc := range []struct{ name, root, write string }{
		{"logical", alias, alias},
		{"physical", alias, real},
		{"alternate", real, other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(tc.write, "a.py")
			keep := filepath.Join(real, "keep.py")
			must(t, p, "def Before(): pass")
			must(t, keep, "def Keep(): pass")
			ix := NewIndex(tc.root)
			if _, err := ix.Graph(); err != nil {
				t.Fatal(err)
			}
			ix.InvalidateFile(filepath.Join(tc.write, "note.txt"))
			ix.InvalidateFile(filepath.Join(tc.write, "vendor", "skip.py"))
			if ix.Status() != StatusReady {
				t.Fatal("unrelated change invalidated graph")
			}
			// This change is deliberately unreported. A full rebuild would drop Keep.
			if err := os.Remove(keep); err != nil {
				t.Fatal(err)
			}
			must(t, p, "def After(): pass")
			ix.InvalidateFile(p)
			g, err := ix.Graph()
			if err != nil || len(g.Def("After")) != 1 || len(g.Def("Before")) != 0 || len(g.Def("Keep")) != 1 {
				t.Fatalf("edit did not use a single-file delta: %v", err)
			}
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			ix.InvalidateFile(p)
			g, err = ix.Graph()
			if err != nil || len(g.Def("After")) != 0 || len(g.Def("Keep")) != 1 {
				t.Fatalf("delete did not use a single-file delta: %v", err)
			}
		})
	}
}
