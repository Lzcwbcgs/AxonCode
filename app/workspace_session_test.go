package app

import (
	"os"
	"path/filepath"
	"testing"

	"axoncode/agent"
	"axoncode/session"
)

func TestOpenPreservesMovedWorkspaceHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	loaded, state := metaLoaded, metaState
	metaLoaded = false
	t.Cleanup(func() { metaLoaded, metaState = loaded, state })
	parent := t.TempDir()
	old, next := filepath.Join(parent, "before"), filepath.Join(parent, "after")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	m, err := session.New(old)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.SaveSummary("previous summary"); err != nil {
		t.Fatal(err)
	}
	if err = m.SaveGob("history.gob", "previous history"); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(old, next); err != nil {
		t.Fatal(err)
	}
	t.Chdir(next)
	w, err := Open(agent.ModelConfig{})
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	var history string
	if err := m.LoadGob("history.gob", &history); err != nil || history != "previous history" || m.LoadSummary() != "previous summary" {
		t.Fatalf("startup changed another workspace's history: %q, %v", history, err)
	}
}
