package tools

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestImageValidatorRechecksAccessAndContent(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ws")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	old := sbWorkspace.Load()
	SetSandboxWorkspace(root)
	t.Cleanup(func() { sbWorkspace.Store(old) })
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "test.png")
	put := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(buf.Bytes())
	var validator ImageValidator
	for _, name := range []string{"test.png", path} {
		if _, err := validator.ReadImage(name); err != nil {
			t.Fatal(err)
		}
	}
	if len(validator.verified) != 1 {
		t.Fatal("expected one verified digest")
	}
	// The header and length still match, but the pixels can no longer be decoded.
	data := bytes.Clone(buf.Bytes())
	data[len(data)-1] ^= 1
	put(data)
	if _, err := validator.ReadImage(path); !errors.Is(err, ErrImageParse) {
		t.Fatalf("corrupt image: %v", err)
	}
	if _, err := ReadImage("missing.png"); !errors.Is(err, ErrImageRead) {
		t.Fatalf("missing image: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir.png"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadImage("dir.png"); !errors.Is(err, ErrImageDenied) {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	put(buf.Bytes())
	if _, err := validator.ReadImage(path); !errors.Is(err, ErrImageDenied) {
		t.Fatalf("replaced workspace: %v", err)
	}
}

func TestPasteCacheAccess(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	path, err := SaveAttachedImage(buf.Bytes(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !InPasteCache(path) {
		t.Fatal(path)
	}
	if _, err := ReadImage(path); err != nil {
		t.Fatal(err)
	}
	SweepPasteCache(-time.Second)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sweep: %v", err)
	}
	dirs := []string{".axoncode", "ocr", "cache"}
	for i, component := range dirs {
		t.Run(component, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			parent := filepath.Join(home, filepath.Join(dirs[:i]...))
			if err := os.MkdirAll(parent, 0700); err != nil {
				t.Fatal(err)
			}
			target := t.TempDir()
			redirected := filepath.Join(target, filepath.Join(dirs[i+1:]...))
			if err := os.MkdirAll(redirected, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(parent, component)); err != nil {
				t.Skip(err)
			}
			if err := os.WriteFile(filepath.Join(redirected, "existing.png"), buf.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := SaveAttachedImage(buf.Bytes(), 2); !errors.Is(err, ErrImageDenied) {
				t.Fatalf("save: %v", err)
			}
			if _, err := ReadImage(filepath.Join(PasteCacheDir(), "existing.png")); !errors.Is(err, ErrImageDenied) {
				t.Fatalf("read: %v", err)
			}
			SweepPasteCache(-time.Second)
			entries, err := os.ReadDir(redirected)
			if err != nil || len(entries) != 1 || entries[0].Name() != "existing.png" {
				t.Fatalf("redirected cache modified: %v %v", entries, err)
			}
		})
	}
}
