package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrefixAndStateDedup(t *testing.T) {
	m := &Manager{convDir: t.TempDir(), writes: new(writeCache)}
	prompt := filepath.Join(m.convDir, lastPromptFile)
	tools := filepath.Join(m.convDir, lastToolsFile)
	state := filepath.Join(m.convDir, "state.json")
	m.SavePrefixSnapshot("a", "model", "system", "specs")
	m.SaveUsage(1, 2, 3, 4)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(prompt, old, old); err != nil {
		t.Fatal(err)
	}
	p, q, s := fileIdentity(prompt), fileIdentity(tools), fileIdentity(state)
	pinned := m.PinConversation()
	for range 10 {
		pinned.SavePrefixSnapshot("a", "model", "system", "specs")
		pinned.SaveUsage(1, 2, 3, 4)
	}
	if now, ok := m.PrefixSnapshotTime(); !ok || !now.After(old.Add(time.Hour)) {
		t.Fatal("stale request time")
	}
	if !os.SameFile(p, fileIdentity(prompt)) || !sameSavedFile(tools, q) || !sameSavedFile(state, s) {
		t.Fatal("duplicate rewrite")
	}
	m.SavePrefixSnapshot("b", "model", "system", "other")
	if _, _, sys, specs := m.LoadPrefixSnapshot(); sys != "system" || specs != "other" {
		t.Fatal("changed data missed")
	}
	other := &Manager{convDir: m.convDir, writes: new(writeCache)}
	other.SaveModelPin("pro")
	m.SaveUsage(5, 6, 7, 8)
	if m.LoadModelPin() != "pro" || m.LoadUsage().PromptTokens != 5 {
		t.Fatal("stale metadata")
	}
	if err := os.Remove(tools); err != nil {
		t.Fatal(err)
	}
	m.SavePrefixSnapshot("b", "model", "system", "other")
	if m.readRaw(lastToolsFile) != "other" {
		t.Fatal("missing file not restored")
	}
}
