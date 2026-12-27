//go:build !windows

package ocr

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	ort "github.com/getcharzp/onnxruntime_purego"
	"golang.org/x/sys/unix"
)

const testLibrary = "trusted"
const testMember = "runtime/lib/test"

func testORTPackage(t *testing.T) (ortPackage, []byte) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "./" + testMember, Mode: 0755, Size: int64(len(testLibrary))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, testLibrary); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return ortPackage{
		member: testMember, librarySize: int64(len(testLibrary)),
		archiveSHA256: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())),
		librarySHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(testLibrary))),
	}, buf.Bytes()
}

func TestORTPlatformPins(t *testing.T) {
	if err := currentORT.validatePins(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(currentORT.member, strings.TrimSuffix(filepath.Base(currentORT.url), ".tgz")+"/lib/") {
		t.Fatal("archive and member versions differ")
	}
}

func TestOCRCanRetryAfterRuntimeRepair(t *testing.T) {
	oldPackage, oldModels := currentORT, ocrAssets
	t.Cleanup(func() { currentORT, ocrAssets = oldPackage, oldModels })
	currentORT, _ = testORTPackage(t)
	o := New(t.TempDir())
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(o.CacheDir(), name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := range ocrAssets {
		ocrAssets[i].size = currentORT.librarySize
		ocrAssets[i].digest = currentORT.librarySHA256
		write(ocrAssets[i].name, testLibrary)
	}
	write(ortLibName, "altered")
	if o.IsReady() {
		t.Fatal("valid models masked an invalid runtime")
	}
	o.load()
	if o.loaded || o.engine != nil || o.loadErr == nil || !strings.Contains(o.loadErr.Error(), "SHA-256") {
		t.Fatalf("invalid runtime left loaded=%v, err=%v", o.loaded, o.loadErr)
	}
	write(ortLibName, testLibrary)
	if !o.IsReady() {
		t.Fatal("repaired cache is not ready for retry")
	}
}

func TestORTVerifiedInstallAndOfflineReuse(t *testing.T) {
	pkg, archive := testORTPackage(t)
	dir := t.TempDir()
	dest := filepath.Join(dir, ortLibName)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	pkg.url = srv.URL + "/test.tgz"
	for _, tc := range []struct {
		name      string
		change    func(*ortPackage)
		want      string
		downloads int32
	}{
		{"missing digest", func(p *ortPackage) { p.librarySHA256 = "" }, "可信 SHA-256", 0},
		{"missing archive digest", func(p *ortPackage) { p.archiveSHA256 = "" }, "可信 SHA-256", 0},
		{"wrong archive", func(p *ortPackage) { p.archiveSHA256 = p.librarySHA256 }, "SHA-256", 1},
		{"wrong member", func(p *ortPackage) { p.member = "other/lib/test" }, "未找到", 1},
		{"wrong size", func(p *ortPackage) { p.librarySize++ }, "大小不符", 1},
		{"wrong library", func(p *ortPackage) { p.librarySHA256 = p.archiveSHA256 }, "SHA-256", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := requests.Load()
			bad := pkg
			tc.change(&bad)
			if err := bad.ensure(dir, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("install error = %v", err)
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatalf("published invalid cache or leaked staging files: %v %v", files, err)
			}
			if got := requests.Load() - before; got != tc.downloads {
				t.Fatalf("downloads=%d want %d", got, tc.downloads)
			}
		})
	}
	before := requests.Load()
	if err := pkg.ensure(dir, nil); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != before+1 {
		t.Fatal("missing cache should trigger one download")
	}
	if err := os.WriteFile(dest, []byte("altered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := pkg.ensure(dir, nil); err == nil || !strings.Contains(err.Error(), "SHA-256") || !strings.Contains(err.Error(), dest) {
		t.Fatalf("cache error = %v", err)
	}
	if requests.Load() != before+1 {
		t.Fatal("silently downloaded over invalid cache")
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if err := pkg.ensure(dir, nil); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if err := pkg.ensure(dir, nil); err != nil {
		t.Fatalf("offline reuse: %v", err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != testLibrary {
		t.Fatalf("installed bytes = %q, %v", got, err)
	}
}

func TestORTLoadRejectsUnverifiedBytes(t *testing.T) {
	pkg, _ := testORTPackage(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	if err := os.WriteFile(good, []byte(testLibrary), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"missing digest", "bad digest", "missing file", "directory", "symlink", "fifo", "truncated", "modified"} {
		t.Run(name, func(t *testing.T) {
			p := pkg
			path := filepath.Join(dir, name)
			var err error
			switch name {
			case "missing digest":
				path = good
				p.librarySHA256 = ""
			case "bad digest":
				path = good
				p.librarySHA256 = "invalid"
			case "missing file":
			case "directory":
				path = dir
			case "symlink":
				err = os.Symlink(good, path)
			case "fifo":
				err = unix.Mkfifo(path, 0600)
			case "truncated":
				err = os.WriteFile(path, []byte("short"), 0600)
			case "modified":
				err = os.WriteFile(path, []byte("altered"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.load(path, func(string) (*ort.Engine, error) {
				t.Fatal("unverified file reached native loader")
				return nil, nil
			}); err == nil {
				t.Fatal("expected verification error")
			}
		})
	}
}

func TestORTLoadsVerifiedSnapshot(t *testing.T) {
	pkg, _ := testORTPackage(t)
	dir := t.TempDir()
	path := filepath.Join(dir, ortLibName)
	for _, replace := range []bool{false, true} {
		if err := os.WriteFile(path, []byte(testLibrary), 0600); err != nil {
			t.Fatal(err)
		}
		var snapshot string
		var loadErr error
		if replace {
			loadErr = errors.New("test loader")
		}
		_, err := pkg.load(path, func(name string) (*ort.Engine, error) {
			snapshot = name
			if replace {
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, []byte("altered"), 0600); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(name); err != nil || string(got) != testLibrary {
				t.Fatalf("loaded bytes=%q err=%v", got, err)
			}
			return nil, loadErr
		})
		if snapshot == "" || !errors.Is(err, loadErr) {
			t.Fatalf("failed to reach loader: %v", err)
		}
		if _, err := os.Stat(snapshot); !os.IsNotExist(err) {
			t.Fatalf("snapshot leaked after load: %v", err)
		}
	}
}
