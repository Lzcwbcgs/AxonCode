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
)

var errEditSize = errors.New("编辑内容超过 10 MiB 上限，未写入")

// applyFileEdits accepts sorted, disjoint LF ranges. Compute actual on-disk
// size before building the result, including mixed endings and CRLF expansion.
// Keep the original ranges intact for unified diff generation.
func applyFileEdits(raw string, crlf bool, edits []udiff.Edit) (string, error) {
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
