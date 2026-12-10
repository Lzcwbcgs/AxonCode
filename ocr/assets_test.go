package ocr

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOCRAssetVerifiesDownloadsAndCache(t *testing.T) {
	const valid = "trusted"
	const invalid = "altered"
	var serveValid atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveValid.Load() {
			_, _ = io.WriteString(w, valid)
			return
		}
		_, _ = io.WriteString(w, invalid)
	}))
	defer server.Close()

	dir := t.TempDir()
	asset := ocrAsset{
		name: "model.onnx", url: server.URL, size: int64(len(valid)),
		digest: fmt.Sprintf("%x", sha256.Sum256([]byte(valid))),
	}
	dest := filepath.Join(dir, asset.name)
	if err := asset.ensure(dir, nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected a digest failure for the same-size download, got %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("invalid download was published: %v", err)
	}
	if err := os.WriteFile(dest, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	serveValid.Store(true)
	if err := asset.ensure(dir, nil); err != nil {
		t.Fatal(err)
	}
	if err := asset.verify(dest); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if err := asset.ensure(dir, nil); err != nil {
		t.Fatalf("expected to reuse a verified cache without a request: %v", err)
	}
}

func TestOCRLegacyReadyMarkerDoesNotBypassVerification(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".ready", ortLibName, detModelFile, recModelFile, dictFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("legacy"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if isReady(dir) {
		t.Fatal("legacy marker allowed unverified assets")
	}
}
