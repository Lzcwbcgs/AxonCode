package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"axoncode/tools"
)

func TestImageAccessAtRender(t *testing.T) {
	dir := t.TempDir()
	tools.SetSandboxWorkspace(dir)
	t.Cleanup(func() { tools.SetSandboxWorkspace("") })
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cache := tools.PasteCacheDir()
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	put := func(dir, name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pic := put(dir, "a.png", buf.Bytes())
	paste := put(cache, "paste.png", buf.Bytes())
	outside := put(t.TempDir(), "secret.png", buf.Bytes())
	large := put(dir, "large.png", buf.Bytes())
	if err := os.Truncate(large, tools.MaxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	invalid := put(dir, "fake.png", []byte("not a picture"))
	mismatch := put(dir, "fake.jpg", buf.Bytes())
	checkDenied := func(path string, denied bool) {
		t.Helper()
		for _, vision := range []bool{true, false} {
			m := ChatMessage{Role: "user", Content: "查看 [Image #1]", ImagePaths: []string{path}}
			out, err := renderConvoImages([]ChatMessage{m}, vision)
			if err == nil || errors.Is(err, tools.ErrImageDenied) != denied || hasImageParts(out[0]) || strings.Contains(out[0].Content, path) {
				t.Fatalf("vision=%v path=%s err=%v", vision, path, err)
			}
			if !denied && !strings.Contains(err.Error(), "解析失败") {
				t.Fatal(err)
			}
			history, err := renderConvoImages([]ChatMessage{m, {Role: "user", Content: "next"}}, vision)
			if err != nil || hasImageParts(history[0]) || strings.Contains(history[0].Content, path) {
				t.Fatalf("history forwarded %s", path)
			}
		}
		result := tools.ImgOCR(map[string]any{"path": path})
		if result.Success || strings.Contains(result.Output, "权限拒绝") != denied {
			t.Fatal(result.Output)
		}
	}
	checkDenied(outside, true)
	checkDenied(large, true)
	checkDenied(invalid, false)
	checkDenied(mismatch, false)
	for _, p := range []string{pic, paste} {
		m := ChatMessage{Role: "user", Content: "看[Image #1]和[Image #1]", ImagePaths: []string{p, p}}
		out, err := renderConvoImages([]ChatMessage{m}, true)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(out)
		if err != nil || bytes.Count(wire, []byte("data:image/png;base64,")) != 1 {
			t.Fatalf("wire=%s err=%v", wire, err)
		}
		ocr, err := renderConvoImages([]ChatMessage{m}, false)
		if err != nil || strings.Count(ocr[0].Content, p) != 1 || hasImageParts(ocr[0]) {
			t.Fatalf("OCR render %v %v", ocr, err)
		}
	}
	t.Run("symlink escape", func(t *testing.T) {
		for _, root := range []string{dir, cache} {
			link := filepath.Join(root, "link.png")
			if err := os.Symlink(outside, link); err != nil {
				t.Skip(err)
			}
			checkDenied(link, true)
		}
	})
}

func TestDeniedImageStopsBeforeModelRequest(t *testing.T) {
	dir := t.TempDir()
	tools.SetSandboxWorkspace(dir)
	t.Cleanup(func() { tools.SetSandboxWorkspace("") })
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	for _, vision := range []bool{true, false} {
		cfg := ModelConfig{Flash: ModelEntry{BaseURL: srv.URL, Model: "test", Vision: vision, ContextWindow: 20000, MaxTokens: 1024}}
		history := []ChatMessage{{Role: "user", Content: "[Image #1]", ImagePaths: []string{filepath.Join(t.TempDir(), "denied.png")}}}
		var got error
		for event := range StartStream(t.Context(), cfg, history, AgentMode_Auto, dir, "", "", "flash", WorkingModeDefault) {
			if failure, ok := event.(StreamErrMsg); ok {
				got = failure.Err
			}
		}
		if !errors.Is(got, tools.ErrImageDenied) || requests.Load() != 0 {
			t.Fatalf("vision=%v requests=%d error=%v", vision, requests.Load(), got)
		}
	}
}
