package tools

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/aymanbagabas/go-udiff"
)

func TestOversizedUpdateSource(t *testing.T) {
	path := batchFixture(t, "start")
	if err := os.Truncate(path, maxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if r := new(FileVersions).ReadFile(map[string]any{"path": path}); r.Success || r.Output != errSnapshotTooLarge.Error() {
		t.Errorf("Read: %s", r.Output)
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
		{"many matches", strings.Repeat("x", maxEditMatches+1), map[string]any{"old_string": "x", "new_string": "y", "replace_all": true}},
		{"expanded", strings.Repeat("x", 1025), map[string]any{"old_string": "x", "new_string": strings.Repeat("y", 10240), "replace_all": true}},
		{"crlf", "x\r\n", batchPair("x", strings.Repeat("\n", maxFileBytes/2))},
		{"batch", "x\r\n", map[string]any{"edits": []any{batchPair("x", strings.Repeat("\n", maxFileBytes/2))}}},
		{"preview", "x\r\n", map[string]any{"edits": []any{batchPair("x", strings.Repeat("\n", maxFileBytes/2))}, "dry_run": true}},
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

func TestInvalidEditRanges(t *testing.T) {
	for _, raw := range []string{"a\nbc", "a\r\nbc"} {
		for name, edits := range map[string][]udiff.Edit{
			"unordered":   {{Start: 2, End: 3}, {Start: 0, End: 1}},
			"overlap":     {{Start: 0, End: 3}, {Start: 2, End: 4}},
			"negative":    {{Start: -1, End: 0}},
			"reversed":    {{Start: 2, End: 1}},
			"past LF end": {{Start: 3, End: 5}},
		} {
			if got, err := applyFileEdits(raw, strings.Contains(raw, "\r"), edits); err == nil || got != "" {
				t.Errorf("%s on %q: got %q, %v", name, raw, got, err)
			}
		}
	}
}

func TestNonPositiveReadLimit(t *testing.T) {
	for _, limit := range []int{-1, 0} {
		if out := formatReadOutput([]byte("a\nb"), map[string]any{"offset": 2, "limit": limit}); out != "(空范围)" {
			t.Errorf("limit %d: %s", limit, out)
		}
	}
}

func TestBatchDiffLineBudget(t *testing.T) {
	full := strings.Repeat("x\n", maxDiffLines)
	if exceedsDiffLines(full) || exceedsDiffLines(strings.TrimSuffix(full, "\n")) || !exceedsDiffLines(full+"x") {
		t.Fatal("incorrect diff line counting")
	}
	for _, tc := range []struct{ source, text string }{{"a", full + "x"}, {full + "a", "b"}} {
		path := batchFixture(t, tc.source)
		args := map[string]any{"path": path, "edits": []any{batchPair("a", tc.text)}}
		if r := new(FileVersions).EditFile(args); r.Success || r.Output != errDiffLines.Error() {
			t.Fatalf("unexpected response %.80s", r.Output)
		}
		checkBatchFile(t, path, tc.source)
	}
}
