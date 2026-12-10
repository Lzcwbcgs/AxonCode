package ocr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyORTLibraryRejectsUnsignedFile(t *testing.T) {
	dll := filepath.Join(t.TempDir(), "onnx [unsigned].dll")
	if err := os.WriteFile(dll, []byte("unsigned content"), 0600); err != nil {
		t.Fatal(err)
	}
	release, err := verifyORTLibrary(dll)
	if err == nil {
		release()
		t.Fatal("accepted unsigned DLL")
	}
	if !strings.Contains(err.Error(), "签名验证失败") {
		t.Fatalf("expected Authenticode rejection, got %v", err)
	}
}
