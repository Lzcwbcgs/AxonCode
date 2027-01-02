package tools

import (
	"errors"
	"strings"

	"github.com/aymanbagabas/go-udiff"
)

// Keep every committed version readable by Read. Bound match metadata
// separately: a short repeating pattern can produce millions of ranges.
const (
	maxFileBytes   = 10 << 20
	maxEditMatches = 65536
	maxBatchEdits  = 256
	maxDiffLines   = 256 * 1024
)

var (
	errSnapshotTooLarge = errors.New("文件过大，超过 10 MiB 上限")
	errEditSize         = errors.New("编辑内容超过 10 MiB 上限，未写入")
	errDiffLines        = errors.New("文件行数超过批量差异预览上限，请改用单项编辑")
)

// udiff builds per-line records for each version, ignoring a final empty line.
func exceedsDiffLines(text string) bool {
	return text != "" && strings.Count(strings.TrimSuffix(text, "\n"), "\n") >= maxDiffLines
}

// applyFileEdits accepts sorted, disjoint LF ranges. Compute actual on-disk
// size before building the result, including mixed endings and CRLF expansion.
// Keep the original ranges intact for unified diff generation.
func applyFileEdits(raw string, crlf bool, edits []udiff.Edit) (string, error) {
	// udiff can reorder edits, but the CRLF cursor only moves forward.
	// Validate in normalized coordinates before computing any physical offsets.
	endLimit := len(raw)
	if crlf {
		endLimit -= strings.Count(raw, "\r\n")
	}
	prevEnd := 0
	for _, e := range edits {
		if e.Start < prevEnd || e.End < e.Start || e.End > endLimit {
			return "", errors.New("编辑范围无序、重叠或越界，未写入")
		}
		prevEnd = e.End
	}
	physical := edits
	if crlf {
		physical = make([]udiff.Edit, len(edits))
	}
	pos, lf := 0, 0
	offset := func(end int) int {
		if !crlf {
			return end
		}
		for lf < end {
			if strings.HasPrefix(raw[pos:], "\r\n") {
				pos++
			}
			pos++
			lf++
		}
		return pos
	}
	size, last := 0, 0
	for i, e := range edits {
		start, end := offset(e.Start), offset(e.End)
		size += start - last
		if len(e.New) > maxFileBytes-size {
			return "", errEditSize
		}
		size += len(e.New)
		if crlf {
			size += strings.Count(e.New, "\n")
			if size > maxFileBytes {
				return "", errEditSize
			}
			physical[i] = udiff.Edit{Start: start, End: end, New: strings.ReplaceAll(e.New, "\n", "\r\n")}
		}
		last = end
	}
	if len(raw)-last > maxFileBytes-size {
		return "", errEditSize
	}
	return udiff.Apply(raw, physical)
}

// DisplayBatchFile reads a bounded snapshot without changing editing baselines.
func DisplayBatchFile(path string) string {
	_, data, err := (fileTarget{name: path}).snapshot(maxFileBytes)
	if err != nil {
		return ""
	}
	text, _ := toLF(string(data))
	return text
}
