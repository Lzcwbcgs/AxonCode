package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"axoncode/tools"
)

func TestOCRSnapshotLifetime(t *testing.T) {
	dir := t.TempDir()
	tools.SetSandboxWorkspace(dir)
	t.Cleanup(func() { tools.SetSandboxWorkspace("") })
	path := filepath.Join(dir, "shot.png")
	writePNG := func(size int) string {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, size, size))); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(buf.Bytes())
	}
	original := writePNG(2)
	var turn imageTurn
	p, err := turn.reserveOCRImage(`{"path":"shot.png"}`)
	if err != nil || p != path {
		t.Fatalf("reserve %q: %v", p, err)
	}
	history := []ChatMessage{turn.ocrMessage(p)}
	// The file can be replaced by another tool before the very first render.
	writePNG(3)
	out, err := turn.renderConvoImages(history, true)
	if err != nil || !hasImageParts(out[0]) || !strings.HasSuffix(out[0].ContentParts[0].ImageURL.URL, original) {
		t.Fatalf("original observation lost: %v, %v", out, err)
	}
	checkUnavailable := func(images *imageTurn, vision bool) {
		t.Helper()
		out, err := images.renderConvoImages(history, vision)
		if err != nil || hasImageParts(out[0]) || !strings.Contains(out[0].Content, "不可用") || strings.Contains(out[0].Content, path) {
			t.Fatalf("vision=%v: %v, %v", vision, out, err)
		}
	}
	checkUnavailable(&turn, false)
	checkUnavailable(new(imageTurn), true)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	checkUnavailable(&turn, false)
	checkUnavailable(new(imageTurn), true)
	user := ChatMessage{Role: "user", ImagePaths: []string{path}}
	if _, err := turn.renderConvoImages([]ChatMessage{user}, true); err == nil {
		t.Fatal("a fresh user attachment must not reuse an OCR snapshot")
	}
	turn.renderConvoImages(nil, true)
	if len(turn.ocr) != 0 {
		t.Fatal("compacted screenshot retained")
	}
}

func TestStreamContinuesAfterOCRImageCleanup(t *testing.T) {
	dir := t.TempDir()
	tools.SetSandboxWorkspace(dir)
	t.Cleanup(func() { tools.SetSandboxWorkspace("") })
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	want := []byte("data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()))
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		n := requests.Add(1)
		if n >= 2 && bytes.Count(body, want) != 1 {
			t.Errorf("request %d missing original screenshot", n)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"ocr","function":{"name":"OCR","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", `{"path":"shot.png"}`)
		case 2:
			// Simulate cleanup between the visual inspection and the next model request.
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read","function":{"name":"Read","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", `{"file_path":"shot.png"}`)
		default:
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	cfg := ModelConfig{Flash: ModelEntry{BaseURL: srv.URL, Model: "test", Vision: true, ContextWindow: 20000, MaxTokens: 1024}}
	history := []ChatMessage{{Role: "user", Content: "检查截图并收尾"}}
	for event := range StartStream(t.Context(), cfg, history, AgentMode_Auto, dir, "", "", "flash", WorkingModeDefault) {
		if failure, ok := event.(StreamErrMsg); ok {
			t.Error(failure.Err)
		}
	}
	if requests.Load() != 3 {
		t.Fatalf("got %d requests, want 3", requests.Load())
	}
}

// TestOcrImageFilePath 验证 #194 的判定:OCR 的 path 指向真实本地图片文件才命中,
// 不存在 / 目录 / 非图片扩展名 / 坏 JSON 一律不命中。
func TestOcrImageFilePath(t *testing.T) {
	dir := t.TempDir()
	tools.SetSandboxWorkspace(dir)
	t.Cleanup(func() { tools.SetSandboxWorkspace("") })
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(img, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(txt, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	imgDir := filepath.Join(dir, "d.png")
	if err := os.Mkdir(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	args := func(p string) string {
		b, _ := json.Marshal(map[string]string{"path": p})
		return string(b)
	}

	cases := []struct {
		name    string
		argJSON string
		wantOK  bool
		wantAbs string
	}{
		{"真实图片", args(img), true, img},
		{"不存在", args(filepath.Join(dir, "nope.png")), false, ""},
		{"非图片扩展名", args(txt), false, ""},
		{"图片扩展名的目录", args(imgDir), false, ""},
		{"空 path", args(""), false, ""},
		{"坏 JSON", "{not json", false, ""},
	}
	for _, c := range cases {
		got, err := new(imageTurn).reserveOCRImage(c.argJSON)
		ok := err == nil
		if ok != c.wantOK {
			t.Errorf("%s: ok=%v want %v", c.name, ok, c.wantOK)
			continue
		}
		if ok && got != c.wantAbs {
			t.Errorf("%s: abs=%q want %q", c.name, got, c.wantAbs)
		}
	}
}
