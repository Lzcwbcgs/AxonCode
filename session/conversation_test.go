package session

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func conversationManager(t *testing.T) *Manager {
	t.Helper()
	root := t.TempDir()
	return &Manager{rootDir: root, convDir: root}
}

func newConversation(t *testing.T, m *Manager) string {
	t.Helper()
	id, err := m.NewConversation()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestConversationManagement(t *testing.T) {
	m := conversationManager(t)
	m.SetConvTitle("original")
	if err := os.WriteFile(filepath.Join(m.rootDir, historyGob), nil, 0600); err != nil {
		t.Fatal(err)
	}
	first := newConversation(t, m)
	if err := m.SwitchConversation(defaultConvID); err != nil || m.ConvTitle() != "original" {
		t.Fatalf("default: %v", err)
	}
	second := newConversation(t, m)
	m.SetConvTitle("active")
	parent := filepath.Join(m.rootDir, conversationsDir)
	if err := os.Mkdir(filepath.Join(parent, "unmanaged"), 0700); err != nil {
		t.Fatal(err)
	}
	const fileID = "20010101-000000"
	if err := os.WriteFile(filepath.Join(parent, fileID), nil, 0600); err != nil {
		t.Fatal(err)
	}
	before := m.ListConversations()
	if len(before) != 3 {
		t.Fatalf("unexpected list: %+v", before)
	}
	snapshot := func() []string {
		files := []string{m.convDir}
		for _, name := range []string{
			currentFile, convMetaFile,
			filepath.Join(conversationsDir, first, convMetaFile),
			filepath.Join(conversationsDir, second, convMetaFile),
		} {
			b, err := os.ReadFile(filepath.Join(m.rootDir, name))
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, string(b))
		}
		return files
	}
	original := snapshot()
	unexpected := func(path string) error { t.Fatalf("unexpected removal %q", path); return nil }
	for _, id := range []string{
		"", ".", "..", "../default", "../conversations/" + first, first + "/.", first + "\\..",
		m.rootDir, "C:\\tmp", " " + first, first + " ", "unmanaged", fileID,
		"20010101-000001", "20010230-000000", "20010101-000000-0", "20010101-000000-01",
	} {
		if m.SwitchConversation(id) == nil || m.RenameConversation(id, "bad") == nil || m.deleteConversation(id, unexpected) == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	if m.deleteConversation(defaultConvID, unexpected) == nil {
		t.Fatal("deleted default")
	}
	if !reflect.DeepEqual(original, snapshot()) || !reflect.DeepEqual(before, m.ListConversations()) {
		t.Fatal("rejection changed state")
	}

	if err := m.RenameConversation(first, " renamed "); err != nil {
		t.Fatal(err)
	}
	if readConvMeta(filepath.Join(parent, first)).Title != "renamed" || m.ConvTitle() != "active" {
		t.Fatal("wrong rename target")
	}
	if err := m.DeleteConversation(first); err != nil {
		t.Fatal(err)
	}
	if dirExists(filepath.Join(parent, first)) || m.CurrentConversation() != second || m.ConvTitle() != "active" {
		t.Fatal("inactive deletion changed current")
	}
	if m.SwitchConversation(first) == nil || m.RenameConversation(first, "bad") == nil || m.deleteConversation(first, unexpected) == nil {
		t.Fatal("accepted stale ID")
	}

	failure := errors.New("remove failed")
	err := m.deleteConversation(second, func(path string) error {
		if path != filepath.Join(conversationsDir, second) {
			t.Fatalf("wrong removal %q", path)
		}
		return failure
	})
	if !errors.Is(err, failure) || m.CurrentConversation() != second || m.ConvTitle() != "active" {
		t.Fatalf("rollback failed: %v", err)
	}
	if err := m.DeleteConversation(second); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(m.rootDir, currentFile)); err != nil || string(data) != defaultConvID {
		t.Fatalf("default pointer not persisted: %q, %v", data, err)
	}
	if !m.OnDefaultConversation() || m.convDir != m.rootDir || m.ConvTitle() != "original" || dirExists(filepath.Join(parent, second)) {
		t.Fatal("default not restored")
	}
}

func TestConversationPointer(t *testing.T) {
	m := conversationManager(t)
	const valid = "20240229-235959-12"
	target := filepath.Join(m.rootDir, conversationsDir, valid)
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.rootDir, currentFile)
	for _, raw := range []string{"..", ".", "", valid + "-1", "20240229-235959", " " + valid, valid + "\r\n"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		id, dir := m.currentConversation()
		if raw == valid+"\r\n" {
			if id != valid || dir != target {
				t.Fatalf("lost valid conversation %q", raw)
			}
		} else if id != defaultConvID || dir != m.rootDir {
			t.Fatalf("unsafe fallback for %q", raw)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != raw {
			t.Fatal("read modified current")
		}
	}
}

func TestConversationWriteFailure(t *testing.T) {
	m := conversationManager(t)
	id := newConversation(t, m)
	dir := m.convDir
	path := filepath.Join(m.rootDir, currentFile)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if m.SwitchConversation(defaultConvID) == nil {
		t.Fatal("ignored failed switch")
	}
	if _, err := m.NewConversation(); err == nil {
		t.Fatal("ignored failed creation")
	}
	if m.convDir != dir || len(m.ListConversations()) != 1 {
		t.Fatal("partial update")
	}
	meta := filepath.Join(dir, convMetaFile)
	if err := os.WriteFile(meta, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if m.RenameConversation(id, "bad") == nil {
		t.Fatal("overwrote malformed metadata")
	}
	if b, err := os.ReadFile(meta); err != nil || string(b) != "{" {
		t.Fatal("metadata changed")
	}
}

func TestConversationLinks(t *testing.T) {
	for _, kind := range []string{"parent", "child"} {
		t.Run(kind, func(t *testing.T) {
			m := conversationManager(t)
			const id = "20240101-010101"
			parent := filepath.Join(m.rootDir, conversationsDir)
			outside := t.TempDir()
			link := parent
			if kind == "parent" {
				if err := os.Mkdir(filepath.Join(outside, id), 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(parent, 0700); err != nil {
					t.Fatal(err)
				}
				link = filepath.Join(parent, id)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Skip(err)
			}
			if err := os.WriteFile(filepath.Join(m.rootDir, currentFile), []byte(id), 0600); err != nil {
				t.Fatal(err)
			}
			if !m.OnDefaultConversation() || len(m.ListConversations()) != 0 || m.SwitchConversation(id) == nil || m.RenameConversation(id, "bad") == nil || m.DeleteConversation(id) == nil {
				t.Fatal("accepted linked directory")
			}
			if kind == "parent" {
				if _, err := m.NewConversation(); err == nil {
					t.Fatal("created through linked parent")
				}
			}
		})
	}
}
