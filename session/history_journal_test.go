package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestHistoryJournal(t *testing.T) {
	m := &Manager{convDir: t.TempDir(), journal: new(historyJournal)}
	path := filepath.Join(m.convDir, historyGob)
	h := []string{strings.Repeat("a", 1<<20)}
	save := func() {
		if err := SaveHistory(m.PinConversation(), h, func(s string) string { return s }); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want []string) {
		var got []string
		if err := m.LoadGob(historyGob, &got); err != nil || !slices.Equal(got, want) {
			t.Fatalf("restored %d, want %d: %v", len(got), len(want), err)
		}
	}
	save()
	for range 100 {
		h = append(h, "small")
		save()
	}
	check(h)
	info, _ := os.Stat(path)
	if info.Size() > 1100000 || m.journal.frames != 100 {
		t.Fatal("unexpected write amplification", info.Size(), m.journal.frames)
	}
	if err := os.Truncate(path, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	check(h[:len(h)-1])
	save()
	check(h)
	h[0] = "edited"
	save()
	check(h)
	h = h[:1]
	save()
	check(h)
}

func TestJournalCorruptTail(t *testing.T) {
	m := &Manager{convDir: t.TempDir(), journal: new(historyJournal)}
	path := filepath.Join(m.convDir, historyGob)
	h := []string{"base", "valid", "damaged"}
	for i := 1; i <= len(h); i++ {
		if err := SaveHistory(m, h[:i], func(s string) string { return s }); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	clear(b[len(b)-6:])
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := m.LoadGob(historyGob, &got); err != nil || !slices.Equal(got, h[:2]) {
		t.Fatalf("%v %v", got, err)
	}
}

func TestJournalReplacedSameSize(t *testing.T) {
	dir := t.TempDir()
	a := &Manager{convDir: dir, journal: new(historyJournal)}
	b := &Manager{convDir: dir, journal: new(historyJournal)}
	clone := func(s string) string { return s }
	if err := SaveHistory(a, []string{"a"}, clone); err != nil {
		t.Fatal(err)
	}
	at := a.journal.file.ModTime()
	if err := b.SaveGob(historyGob, []string{"b"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, historyGob), at, at); err != nil {
		t.Fatal(err)
	}
	want := []string{"a", "new"}
	if err := SaveHistory(a, want, clone); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := b.LoadGob(historyGob, &got); err != nil || !slices.Equal(got, want) {
		t.Fatal(err, got)
	}
}

func TestJournalProcesses(t *testing.T) {
	if dir := os.Getenv("AXON_TEST_JOURNAL_DIR"); dir != "" {
		m := &Manager{convDir: dir, journal: new(historyJournal)}
		var h []string
		for range 30 {
			h = append(h, os.Getenv("AXON_TEST_WRITER"))
			if err := SaveHistory(m, h, func(s string) string { return s }); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		wg.Go(func() {
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestJournalProcesses$")
			cmd.Env = append(os.Environ(), "AXON_TEST_JOURNAL_DIR="+dir, "AXON_TEST_WRITER="+id)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s: %s %v", id, out, err)
			}
		})
	}
	wg.Wait()
	var got []string
	m := &Manager{convDir: dir}
	if err := m.LoadGob(historyGob, &got); err != nil || len(got) != 30 {
		t.Fatal(err, got)
	}
	for _, s := range got {
		if s != got[0] {
			t.Fatal("mixed writers", got)
		}
	}
}

func TestVersionedAppend(t *testing.T) {
	m := &Manager{convDir: t.TempDir(), journal: new(historyJournal)}
	comparisons := 0
	save := func(h []string, v *HistoryVersion) *HistoryVersion {
		next, err := SaveHistoryUpdate(m, h, func(s string) string { return s }, func(a, b []string) bool { comparisons++; return slices.Equal(a, b) }, v, 1)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	h := make([]string, 10000)
	base := save(h, nil)
	h = append(h, "new")
	save(h, base)
	if comparisons != 0 || m.journal.frames != 1 {
		t.Fatal("append rechecked the prefix")
	}
	h[0] = "replacement"
	h = append(h, "last")
	save(h, base)
	var got []string
	if err := m.LoadGob(historyGob, &got); err != nil || comparisons != 1 || !slices.Equal(h, got) {
		t.Fatal("stale version accepted", err)
	}
}
