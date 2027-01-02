package tools

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/aymanbagabas/go-udiff"
)

const maxEditCandidates = 3

// EditTarget 的行号和原文来自同一份 LF 快照。失败时只有说明，没有可写区间。
type EditTarget struct {
	Line            int
	Actual, Message string
	edits           []udiff.Edit
}

// PreviewEditFile 仅预览可访问的普通文件。定位失败也返回写入时的诊断。
func PreviewEditFile(path, old string, all bool) (EditTarget, bool) {
	return previewEditFile(&standalone, path, old, all)
}

// DisplayEditFile is for UI redraws, which must not advance any agent's version.
func DisplayEditFile(path, old string, all bool) (EditTarget, bool) {
	return previewEditFile(nil, path, old, all)
}

func previewEditFile(v *FileVersions, path, old string, all bool) (EditTarget, bool) {
	target, err := confineToWorkspace(path)
	if err != nil {
		return EditTarget{}, false
	}
	defer target.close()
	defer lockUpdate(target.abs)()
	info, data, err := target.snapshot(-1)
	if err != nil {
		return EditTarget{}, false
	}
	lf, _ := toLF(string(data))
	match := resolveEditTarget(lf, old, all)
	if v != nil && match.Line > 0 {
		v.record(context.Background(), path, target.abs, fingerprint(info, data))
	}
	return match, true
}

// LocateEditTargetLine 仅返回唯一命中的首行，歧义或未命中返回 0。
func LocateEditTargetLine(content, old string) int {
	lf, _ := toLF(content)
	return resolveEditTarget(lf, old, false).Line
}

type editHits struct {
	count int
	edits []udiff.Edit
}

func (h *editHits) add(start, end int, all bool) {
	h.count++
	if all || len(h.edits) < maxEditCandidates {
		h.edits = append(h.edits, udiff.Edit{Start: start, End: end})
	}
}

// 唯一性检查包含重叠命中。显式全部替换沿用 strings.ReplaceAll 的非重叠语义。
func exactEditHits(content, search string, all bool) (h editHits) {
	if search == "" {
		return
	}
	for pos := 0; pos < len(content); {
		i := strings.Index(content[pos:], search)
		if i < 0 {
			break
		}
		start := pos + i
		h.add(start, start+len(search), all)
		if all && h.count > maxEditMatches {
			return
		}
		pos = start + 1
		if all {
			pos = start + len(search)
		}
	}
	return
}

func resolveEditTarget(content, old string, all bool) EditTarget {
	search, _ := toLF(old)
	if search == "" {
		return EditTarget{Message: "old_string 不能为空"}
	}
	mode := "精确匹配"
	hits := exactEditHits(content, search, all)
	if hits.count == 0 {
		if u, _ := toLF(unescapeLiteralControls(search)); u != search {
			hits = exactEditHits(content, u, all)
			mode = "已还原字面量转义"
		}
	}
	// 空白容差只能定位唯一完整行，不能据此批量改写不同缩进的代码块。
	tolerant := hits.count == 0
	if tolerant && strings.TrimSpace(search) != "" {
		hits = alignedEditHits(content, search, false)
		mode = "行尾空白容差匹配"
		if hits.count == 0 {
			hits = alignedEditHits(content, search, true)
			mode = "空白/缩进容差匹配"
			if hits.count == 1 {
				e := hits.edits[0]
				if !sameIndentStructure(content[e.Start:e.End], search) {
					return EditTarget{Message: "缩进层级不一致，拒绝替换" + candidateHints(content, []int{e.Start})}
				}
			}
		}
	}
	if hits.count == 0 || hits.count > 1 && (!all || tolerant) {
		return EditTarget{Message: hits.failure(content, search, !tolerant)}
	}
	if all && hits.count > maxEditMatches {
		return EditTarget{Message: fmt.Sprintf("替换次数超过 %d 处上限，请缩小匹配范围", maxEditMatches)}
	}
	first := hits.edits[0]
	line := 1 + strings.Count(content[:first.Start], "\n")
	return EditTarget{Line: line, Actual: content[first.Start:first.End], edits: hits.edits,
		Message: fmt.Sprintf("%s，起始第 %d 行", mode, line)}
}

// 只允许整段统一改变基础缩进，保留每行相对于首行的缩进。
func sameIndentStructure(actual, search string) bool {
	a, b := strings.Split(actual, "\n"), strings.Split(search, "\n")
	var from, to string
	initialized := false
	for i, line := range a {
		if strings.TrimSpace(line) == "" {
			continue
		}
		x := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		y := b[i][:len(b[i])-len(strings.TrimLeft(b[i], " \t"))]
		if !initialized {
			from, to = x, y
			initialized = true
		}
		if from == to {
			if x != y {
				return false
			}
			continue
		}
		if !strings.HasPrefix(x, from) || !strings.HasPrefix(y, to) || x[len(from):] != y[len(to):] {
			return false
		}
	}
	return true
}

func alignedEditHits(content, search string, indent bool) (h editHits) {
	trim := func(s string) string { return strings.TrimRight(s, " \t") }
	if indent {
		trim = func(s string) string { return strings.Trim(s, " \t") }
	}
	lines := strings.Split(content, "\n")
	want := strings.Split(strings.TrimSuffix(search, "\n"), "\n")
	for i, start := 0, 0; i+len(want) <= len(lines); i, start = i+1, start+len(lines[i])+1 {
		end := start
		ok := true
		for j, w := range want {
			got := lines[i+j]
			if trim(got) != trim(w) {
				ok = false
				break
			}
			if j > 0 {
				end++
			}
			end += len(got)
		}
		if !ok {
			continue
		}
		if strings.HasSuffix(search, "\n") {
			if end == len(content) {
				continue
			}
			end++
		}
		if end > start {
			h.add(start, end, false)
		}
	}
	return
}

// 诊断只引用有限的原文，不把相似行升级为可写区间。
func (h editHits) failure(content, search string, allowAll bool) string {
	if h.count > 0 {
		reason := fmt.Sprintf("old_string 匹配多处（%d 处），请增加唯一上下文", h.count)
		if allowAll {
			reason += "，确认全部替换时可设置 replace_all=true"
		}
		var positions []int
		for _, e := range h.edits {
			positions = append(positions, e.Start)
		}
		return reason + candidateHints(content, positions)
	}
	const missing = "未找到 old_string："
	// CRLF 已归一化。孤立 CR、缺少末尾换行仅用于解释，不自动放宽匹配。
	if strings.HasSuffix(search, "\n") {
		if body := strings.TrimSuffix(search, "\n"); body != "" && strings.HasSuffix(content, body) {
			return missing + "换行差异，文件末尾没有换行" + candidateHints(content, []int{len(content) - len(body)})
		}
	}
	if strings.ContainsAny(search, "\r\n") && (strings.Contains(content, "\r") || strings.Contains(search, "\r")) {
		if pos := strings.Index(strings.ReplaceAll(content, "\r", "\n"), strings.ReplaceAll(search, "\r", "\n")); pos >= 0 {
			return missing + "换行差异，请核对孤立的 CR" + candidateHints(content, []int{pos})
		}
	}
	anchors := map[string]bool{}
	for s := range strings.SplitSeq(search, "\n") {
		if t := strings.TrimSpace(s); t != "" {
			anchors[t] = true
		}
	}
	var positions []int
	pos := 0
	for s := range strings.SplitSeq(content, "\n") {
		if anchors[strings.TrimSpace(s)] {
			positions = append(positions, pos)
			if len(positions) == maxEditCandidates {
				break
			}
		}
		pos += len(s) + 1
	}
	if len(positions) == 0 {
		return missing + "无匹配，无候选行。请先 Read(offset=1, limit=40)，根据当前原文重写 old_string"
	}
	return missing + "部分行匹配，上下文可能已过期，请核对缩进和相邻行" + candidateHints(content, positions)
}

func candidateHints(content string, positions []int) string {
	var b strings.Builder
	b.WriteString("。请重新 Read 并逐字复制 old_string：")
	for _, pos := range positions {
		line := 1 + strings.Count(content[:pos], "\n")
		start := strings.LastIndexByte(content[:pos], '\n') + 1
		snippet, _, _ := strings.Cut(content[start:], "\n")
		if len(snippet) > 120 {
			n := 120
			for n > 0 && !utf8.RuneStart(snippet[n]) {
				n--
			}
			snippet = snippet[:n] + "…"
		}
		fmt.Fprintf(&b, "\n候选第 %d 行 %q Read(offset=%d, limit=7)", line, snippet, max(1, line-3))
	}
	return b.String()
}
