package codegraph

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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

func TestAliasRootInvalidation(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "src")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "link")
	if err := os.Symlink(root, alias); err != nil {
		t.Skip(err)
	}
	p := filepath.Join(root, "a.py")
	if err := os.WriteFile(p, []byte("def Old(): pass"), 0600); err != nil {
		t.Fatal(err)
	}
	ix := NewIndex(alias)
	g, err := ix.Graph()
	if err != nil || len(g.Def("Old")) != 1 {
		t.Fatal("alias root not indexed", err)
	}
	if err := os.WriteFile(p, []byte("def New(): pass"), 0600); err != nil {
		t.Fatal(err)
	}
	ix.InvalidateFile(p)
	if ix.Status() != StatusStale {
		t.Fatal("physical path ignored")
	}
	g, err = ix.Graph()
	if err != nil || len(g.Def("New")) != 1 || len(g.Def("Old")) != 0 {
		t.Fatal("stale index", err)
	}
}
func TestUnmappedWriteInvalidatesIndex(t *testing.T) {
	ix := NewIndex(t.TempDir())
	if _, err := ix.Graph(); err != nil {
		t.Fatal(err)
	}
	ix.InvalidateFile(filepath.Join(t.TempDir(), "a.py"))
	if ix.Status() != StatusStale {
		t.Fatal("unmapped write silently ignored")
	}
	if _, err := ix.Graph(); err != nil {
		t.Fatal(err)
	}
}

func TestPreciseBudgetAndCooldown(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.go")
	must(t, path, "package a")
	big := filepath.Join(dir, "large.go")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxPreciseGoBytes + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	ix := NewIndex(dir)
	g, err := ix.Graph()
	if err != nil || g.canAnalyzeGo() || len(g.goSizes) != 2 {
		t.Fatal("missed oversized source", err)
	}
	if err := os.Remove(big); err != nil {
		t.Fatal(err)
	}
	ix.nextPrecise = time.Now().Add(time.Minute)
	ix.InvalidateFile(big)
	g, err = ix.Graph()
	if err != nil || !g.canAnalyzeGo() || ix.preciseTimer == nil || ix.preciseRunning {
		t.Fatal("unexpected analysis", err)
	}
	timer := ix.preciseTimer
	for range 20 {
		ix.Graph()
	}
	if ix.preciseTimer != timer {
		t.Fatal("queries scheduled duplicate timers")
	}
	ix.InvalidateFile(path)
	if ix.preciseTimer != nil {
		t.Fatal("stale analysis queued")
	}
	ix.mu.Lock()
	ix.rebuildTimer.Stop()
	ix.mu.Unlock()
}

func TestPreciseReusesSyntaxGraph(t *testing.T) {
	g := newGraph()
	g.addSymbol(Symbol{Name: "Keep"})
	g.addEdge(Edge{Kind: EdgeCall, File: "a.go", To: "Call"})
	g.addEdge(Edge{Kind: EdgeCall, File: "b.py", To: "Other"})
	typed := g.withGoEdges([]Edge{{Kind: EdgeCall, File: "a.go", To: "Call", ToQual: "T.Call"}})
	if &typed.Symbols[0] != &g.Symbols[0] || len(typed.RawEdges) != 2 || typed.RawEdges[1].ToQual != "T.Call" {
		t.Fatal("wrong precision overlay")
	}
	quick := mergeFiles(typed, newGraph(), map[string]bool{"b.py": true})
	if len(quick.RawEdges) != 1 || quick.RawEdges[0].ToQual != "" {
		t.Fatal("stale types carried into quick graph")
	}
}
