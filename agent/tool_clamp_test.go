package agent

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClampToolOutput_SmallPassthrough(t *testing.T) {
	in := "ok: 3 files changed"
	if got := clampToolOutput("Bash", in); got != in {
		t.Fatalf("small output should pass through unchanged, got %q", got)
	}
}

func TestStripBase64Blobs_RemovesScreenshot(t *testing.T) {
	// 模拟 browser_screenshot:短前缀 + 一大段单行 base64。
	blob := strings.Repeat("A", 200000)
	in := "data:image/png;base64," + blob
	got := stripBase64Blobs(in)
	if strings.Contains(got, blob) {
		t.Fatalf("base64 blob should be stripped")
	}
	if !strings.Contains(got, "已省略") {
		t.Fatalf("expected placeholder, got %q", got)
	}
	if len(got) > 1024 {
		t.Fatalf("stripped output too large: %d bytes", len(got))
	}
}

func TestStripBase64Blobs_KeepsNormalText(t *testing.T) {
	// 正常代码 / 文本含空白和标点,不应被当作 base64 误删。
	in := strings.Repeat("func foo(x int) int { return x + 1 }\n", 500)
	if got := stripBase64Blobs(in); got != in {
		t.Fatalf("normal text must be preserved")
	}
}

func TestClampToolOutput_TruncatesHuge(t *testing.T) {
	// 巨大的纯文本(非 base64,因含空格不构成连续 base64 串)应被字节上限截断。
	in := strings.Repeat("word ", 500000) // ~2.5MB
	got := clampToolOutput("Read", in)
	if len(got) > maxToolOutputBytes {
		t.Fatalf("output not clamped: %d bytes", len(got))
	}
	if !strings.Contains(got, "已截断") {
		t.Fatalf("expected truncation notice")
	}
	if !utf8.ValidString(got) {
		t.Fatalf("clamped output must be valid UTF-8")
	}
}

func TestClampToolOutput_PreservesTextAfterInvalidUTF8(t *testing.T) {
	for _, suffix := range []string{"", strings.Repeat(" word", maxToolOutputBytes)} {
		got := clampToolOutput("Read", "before \xff after"+suffix)
		if !utf8.ValidString(got) || !strings.Contains(got, "before � after") {
			t.Fatalf("expected valid output preserving text after the invalid byte, got %q", got)
		}
	}
}

func TestClampTurnToolOutput_PreservesTextAfterInvalidUTF8(t *testing.T) {
	for _, suffix := range []string{"", strings.Repeat(" word", 100)} {
		spent := maxToolOutputBytesPerTurn - 256
		before := spent
		got := clampTurnToolOutput("Read", "before \xff after"+suffix, &spent)
		if !utf8.ValidString(got) || !strings.Contains(got, "before � after") {
			t.Fatalf("expected valid output preserving text after the invalid byte, got %q", got)
		}
		if spent-before != len(got) || spent > maxToolOutputBytesPerTurn {
			t.Fatalf("returned %d bytes, but spent changed from %d to %d", len(got), before, spent)
		}
	}
}

func TestClampToolOutput_UTF8Boundary(t *testing.T) {
	// 多字节字符正好跨越截断点时,不能截出半个 rune。
	in := strings.Repeat("中", maxToolOutputBytes) // 每个 3 字节,远超上限
	got := clampToolOutput("Read", in)
	if !utf8.ValidString(got) {
		t.Fatalf("clamped multibyte output must remain valid UTF-8")
	}
}

func TestClampTurnToolOutput_TightBudget(t *testing.T) {
	const notice = "\n\n[…Bash 的工具输出已截断。请缩小范围或分批重试。]"
	long := strings.Repeat("x", len(notice)+1)
	for _, tc := range []struct {
		remaining   int
		input, want string
	}{
		{0, long, ""},
		{1, long, "."},
		{2, long, ".."},
		{3, long, "…"},
		{6, "0 errors in module A, 3 errors in module B", "0 e…"},
		{10, long, "xxxxxxx…"},
		{len(notice), long, notice},
		{6, "中文", "中文"},
		{6, "🙂🙂", "   …"},
	} {
		spent := maxToolOutputBytesPerTurn - tc.remaining
		before := spent
		got := clampTurnToolOutput("Bash", tc.input, &spent)
		if got != tc.want || spent-before != len(got) || spent > maxToolOutputBytesPerTurn {
			t.Errorf("remaining=%d: got %q (charged %d), want %q", tc.remaining, got, spent-before, tc.want)
		}
		if next := clampTurnToolOutput("Bash", long, &spent); next != "" {
			t.Errorf("remaining=%d: unexpected additional result %q", tc.remaining, next)
		}
	}
}

func TestClampTurnToolOutput_AggregateCap(t *testing.T) {
	// 模拟一轮里并发多条工具结果:单条都 ≤96KB(过了 clampToolOutput),
	// 但合计要被「本轮合计上限」收口。
	spent := 0
	chunk := strings.Repeat("x", maxToolOutputBytes) // 单条 96KB,符合单条上限

	var output strings.Builder
	for round := 1; round <= 10; round++ { // 10×96KB = 960KB,远超 256KB 合计上限
		before := spent
		out := clampTurnToolOutput("Read", chunk, &spent)
		output.WriteString(out)
		if !utf8.ValidString(out) {
			t.Fatalf("第 %d 条结果应为合法 UTF-8", round)
		}
		if spent-before != len(out) || spent > maxToolOutputBytesPerTurn {
			t.Fatalf("第 %d 条结果 %d 字节,但 spent 从 %d 变为 %d", round, len(out), before, spent)
		}
	}
	if got := strings.Count(output.String(), "已截断"); got != 1 {
		t.Fatalf("expected one truncation notice across all results, got %d", got)
	}
}

func TestClampTurnToolOutput_SmallPassthrough(t *testing.T) {
	// 预算充足时,单条小结果原样通过并正确累加 spent。
	spent := 0
	in := "ok: 3 files changed"
	if got := clampTurnToolOutput("Bash", in, &spent); got != in {
		t.Fatalf("预算充足的小结果应原样通过,got %q", got)
	}
	if spent != len(in) {
		t.Fatalf("spent 应累加为 %d,got %d", len(in), spent)
	}
}
