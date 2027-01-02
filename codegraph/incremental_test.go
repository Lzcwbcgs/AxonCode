package codegraph

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIncrementalSnapshot(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if e := os.WriteFile(p, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		return p
	}
	a := write("a.py", "def Before(): pass")
	b := write("b.py", "def Keep(): pass")
	ix := NewIndex(dir)
	first, err := ix.Graph()
	if err != nil || len(first.Def("Before")) != 1 {
		t.Fatal(err)
	}
	ix.InvalidateFile(filepath.Join(dir, "note.txt"))
	if ix.Status() != StatusReady {
		t.Fatal("unrelated change")
	}
	// If a full scan occurred it would lose the unreported file.
	if err = os.Remove(b); err != nil {
		t.Fatal(err)
	}
	write("a.py", "def After(): pass")
	ix.InvalidateFile(a)
	ix.InvalidateFile(write("c.py", "def Added(): pass"))
	next, err := ix.Graph()
	if err != nil || len(next.Def("Before")) != 0 || len(next.Def("Keep")) != 1 || len(next.Def("Added")) != 1 || len(next.Def("After")) != 1 || len(first.Def("Before")) != 1 {
		t.Fatal(err, next.Symbols)
	}
	ix.InvalidateFile(b)
	next, err = ix.Graph()
	if err != nil || len(next.Def("Keep")) != 0 {
		t.Fatal("deleted symbol retained", err)
	}
}
