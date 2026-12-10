package router

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchAssetRejectsSameSizeTampering(t *testing.T) {
	const content = "trusted"
	const tampered = "altered"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/good" {
			_, _ = io.WriteString(w, content)
			return
		}
		_, _ = io.WriteString(w, tampered)
	}))
	defer server.Close()

	dir := t.TempDir()
	name := "model.onnx"
	dest := filepath.Join(dir, name)
	if err := os.WriteFile(dest, []byte(tampered), 0600); err != nil {
		t.Fatal(err)
	}
	if err := fetchAsset(dir, []string{server.URL + "/bad"}, name, int64(len(content)), digest); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected digest failure, got %v", err)
	}
	if err := fetchAsset(dir, []string{server.URL + "/bad", server.URL + "/good"}, name, int64(len(content)), digest); err != nil {
		t.Fatal(err)
	}
	if err := verifyAsset(dest, int64(len(content)), digest); err != nil {
		t.Fatal(err)
	}
	if err := fetchAsset(dir, nil, name, int64(len(content)), digest); err != nil {
		t.Fatalf("verified cache should be usable without a download: %v", err)
	}
}
