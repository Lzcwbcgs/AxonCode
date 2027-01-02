package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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
