package tools

import (
	"strings"
	"testing"
)

func TestCommandOutputRing(t *testing.T) {
	var b lockedBuffer
	for _, sizes := range [][]int{{12, maxBgOutput - 10, 51, maxBgOutput - 1}, {1, maxBgOutput + 5, 3}, {13}} {
		var want string
		for i, n := range sizes {
			chunk := strings.Repeat(string(rune('a'+i)), n)
			want += chunk
			b.Write([]byte(chunk))
		}
		if b.drain() != want[max(0, len(want)-maxBgOutput):] || b.drain() != "" {
			t.Fatal("wrong output tail")
		}
	}
	block := make([]byte, 4096)
	b.Write(make([]byte, maxBgOutput))
	if n := testing.AllocsPerRun(128, func() { b.Write(block) }); n != 0 {
		t.Fatalf("allocations per write: %v", n)
	}
}
