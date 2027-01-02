package agent

import (
	"axoncode/tools"
	"testing"
)

func TestOCRSnapshotBudget(t *testing.T) {
	turn := imageTurn{ocr: map[string]*tools.ImageSnapshot{}}
	data := make([]byte, ocrSnapshotBytes/2)
	turn.ocr["a"] = &tools.ImageSnapshot{Data: data}
	turn.ocr["b"] = &tools.ImageSnapshot{Data: data}
	if turn.canRetain(&tools.ImageSnapshot{Path: "c", Data: []byte{1}}) || !turn.canRetain(&tools.ImageSnapshot{Path: "b", Data: data}) {
		t.Fatal("incorrect OCR budget")
	}
}
