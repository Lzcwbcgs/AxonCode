package tools

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestOversizedUpdateSource(t *testing.T) {
	path := batchFixture(t, "start")
	if err := os.Truncate(path, (10<<20)+1); err != nil {
		t.Fatal(err)
	}
	if _, ok := DisplayEditFile(path, "start", false); ok {
		t.Error("oversized preview accepted")
	}
	if _, err := PinFileReview(t.Context(), path, false); !errors.Is(err, errSnapshotTooLarge) {
		t.Errorf("review: %v", err)
	}
	for _, args := range []map[string]any{
		batchPair("start", "x"),
		{"edits": []any{batchPair("start", "x")}, "dry_run": true},
		{"edits": []any{batchPair("start", "x")}},
	} {
		args["path"] = path
		if r := new(FileVersions).EditFile(args); r.Success || !strings.Contains(r.Output, "文件过大") {
			t.Fatalf("unexpected result: %.80s", r.Output)
		}
	}
}

func TestUpdateExpansionBudget(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		args         map[string]any
	}{
		{"many matches", strings.Repeat("x", 65537), map[string]any{"old_string": "x", "new_string": "y", "replace_all": true}},
		{"expanded", strings.Repeat("x", 1025), map[string]any{"old_string": "x", "new_string": strings.Repeat("y", 10240), "replace_all": true}},
		{"crlf", "x\r\n", batchPair("x", strings.Repeat("\n", 5<<20))},
		{"batch", "x\r\n", map[string]any{"edits": []any{batchPair("x", strings.Repeat("\n", 5<<20))}}},
		{"preview", "x\r\n", map[string]any{"edits": []any{batchPair("x", strings.Repeat("\n", 5<<20))}, "dry_run": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := batchFixture(t, tc.source)
			tc.args["path"] = path
			if r := new(FileVersions).EditFile(tc.args); r.Success || !strings.Contains(r.Output, "上限") {
				t.Fatalf("unexpected result: %.80s", r.Output)
			}
			checkBatchFile(t, path, tc.source)
		})
	}
}

func TestEditSizeBoundaries(t *testing.T) {
	path := batchFixture(t, "x\r\nend\n")
	args := batchPair("x", strings.Repeat("a", maxFileBytes-len("\r\nend\n")))
	args["path"] = path
	if r := new(FileVersions).EditFile(args); !r.Success {
		t.Fatal(r.Output)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != maxFileBytes {
		t.Fatalf("expected exact limit, got %v, %v", info, err)
	}
	if r := new(FileVersions).EditFile(map[string]any{"path": path, "edits": make([]any, maxBatchEdits+1)}); r.Success || !strings.Contains(r.Output, "上限") {
		t.Fatal(r.Output)
	}
}
