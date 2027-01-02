package tools

import (
	"strconv"
	"testing"
)

func TestEditLineCacheLimit(t *testing.T) {
	var c lineCache
	for i := 0; i <= editLineCapacity; i++ {
		c.Store(editLineKey("p", strconv.Itoa(i)), i+1)
	}
	if len(c.lines) != editLineCapacity || c.lines[editLineKey("p", "0")] != 0 || c.lines[editLineKey("p", "1")] != 2 {
		t.Fatal("incorrect eviction")
	}
}
