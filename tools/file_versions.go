package tools

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// FileVersions belongs to one agent. Only immutable fingerprints survive a call.
type FileVersions struct {
	reviewOwner *FileVersions // only publish an approved, successful commit
	mu          sync.Mutex
	files       map[string]fileVersion
	aliases     map[string]string
}

type fileVersion struct {
	info   os.FileInfo // nil means observed absent
	digest [sha256.Size]byte
}

type versionsKey struct{}

var standalone FileVersions

func WithFileVersions(ctx context.Context, v *FileVersions) context.Context {
	return context.WithValue(ctx, versionsKey{}, v)
}

// EnsureFileVersions gives standalone streams their own scope across tool calls.
func EnsureFileVersions(ctx context.Context) context.Context {
	if versions(ctx) == &standalone {
		return WithFileVersions(ctx, new(FileVersions))
	}
	return ctx
}

func versions(ctx context.Context) *FileVersions {
	if v, _ := ctx.Value(versionsKey{}).(*FileVersions); v != nil {
		return v
	}
	return &standalone
}

// Keep keys separate from the original spelling used for filesystem calls.
func versionKey(path string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(path)
	}
	return path
}

func fingerprint(info os.FileInfo, data []byte) fileVersion {
	return fileVersion{info, sha256.Sum256(data)}
}

func (v *FileVersions) record(ctx context.Context, path, target string, version fileVersion) error {
	abs, _ := filepath.Abs(path)
	logical, physical := aliasKey(abs), versionKey(target)

	v.mu.Lock()
	defer v.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.files == nil {
		v.files = make(map[string]fileVersion)
		v.aliases = make(map[string]string)
	}
	v.files[physical] = version
	v.aliases[logical] = physical
	return nil
}

func sameFileVersion(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

var errFileConflict = errors.New("文件版本冲突")

func conflict(path string) error {
	return fmt.Errorf("%w (%s)，未写入。请重新 Read，核对最新内容后再提交", errFileConflict, path)
}

// A successful explicit preview may replace an old baseline. Rendering the UI
// or starting a review must never silently rebase an outstanding edit.
func (v *FileVersions) snapshot(path string, target fileTarget, overwrite bool) (fileVersion, []byte, error) {
	// On Windows an open read handle can prevent another agent's rename.
	defer lockUpdate(target.abs)()
	abs, _ := filepath.Abs(path)
	logical, physical := aliasKey(abs), versionKey(target.abs)
	v.mu.Lock()
	prior, known := v.files[physical]
	previous := v.aliases[logical]
	v.mu.Unlock()
	if previous != "" && previous != physical {
		return fileVersion{}, nil, conflict(path)
	}
	if overwrite && (!known || prior.info == nil) {
		// A blind Write is create-only. Do not load an unbounded existing file just to reject it.
		if _, err := target.lstat(target.name); os.IsNotExist(err) {
			return fileVersion{}, nil, nil
		} else if err != nil {
			return fileVersion{}, nil, err
		}
		return fileVersion{}, nil, fmt.Errorf("%w；覆盖已有文件前必须先读取", conflict(path))
	}
	f, info, err := target.openSnapshot()
	if err != nil {
		if known && os.IsNotExist(err) {
			return fileVersion{}, nil, conflict(path)
		}
		return fileVersion{}, nil, err
	}
	defer f.Close()
	if known && !sameFileVersion(prior.info, info) {
		return fileVersion{}, nil, conflict(path)
	}
	if overwrite {
		return prior, nil, prior.verify(f)
	}
	limit := int64(-1)
	if known {
		limit = prior.info.Size()
	}
	data, err := readSnapshot(f, info, limit)
	if known && errors.Is(err, errSnapshotTooLarge) {
		return fileVersion{}, nil, conflict(path)
	}
	if err != nil {
		return fileVersion{}, nil, err
	}
	version := fingerprint(info, data)
	if known && prior.digest != version.digest {
		return fileVersion{}, nil, conflict(path)
	}
	return version, data, nil
}

// The file can grow even after f.Stat. Read at most one extra byte.
func (version fileVersion) verify(f *os.File) error {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, version.info.Size()+1))
	if err != nil {
		return err
	}
	if n != version.info.Size() || version.digest != [sha256.Size]byte(h.Sum(nil)) {
		return conflict(f.Name())
	}
	return nil
}

// PinFileReview runs before sending the approval request, including when
// Update has no prior Read. Never refresh a stale version on approval.
func PinFileReview(ctx context.Context, path string, overwrite bool) (context.Context, error) {
	target, err := confineToWorkspace(path)
	if err != nil {
		return ctx, err
	}
	defer target.close()
	v := versions(ctx)
	version, _, err := v.snapshot(path, target, overwrite)
	if err != nil {
		return ctx, err
	}
	review := &FileVersions{reviewOwner: v}
	if err := review.record(ctx, path, target.abs, version); err != nil {
		return ctx, err
	}
	return WithFileVersions(ctx, review), nil
}

func (v *FileVersions) commit(ctx context.Context, path string, target fileTarget, original fileVersion, updated string) error {
	if len(updated) > maxFileBytes {
		return errEditSize
	}
	defer lockUpdate(target.abs)()
	if err := ctx.Err(); err != nil {
		return err
	}
	if target.root == nil && CurrentSandboxMode() != SandboxOff {
		return errors.New("沙箱已启用隔离，拒绝写入")
	}
	if target.root != nil && target.ws != sbWorkspace.Load() {
		return errors.New("沙箱 workspace 配置已变更，拒绝写入")
	}
	current, err := resolveWritePath(path)
	if err != nil {
		return err
	}
	if current != target.abs {
		return conflict(path)
	}
	var written os.FileInfo
	if original.info == nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := target.mkdirParents(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := target.open(os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if os.IsExist(err) {
			return conflict(path)
		}
		if err != nil {
			return err
		}
		_, err = f.WriteString(updated)
		if err == nil {
			written, err = f.Stat()
		}
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	} else {
		written, err = target.replaceFile(ctx, original, updated)
		if err != nil {
			if os.IsNotExist(err) {
				return conflict(path)
			}
			return err
		}
	}
	// Use the committed handle, never adopt an external change by rereading.
	if v.reviewOwner != nil {
		v = v.reviewOwner
	}
	// The write is already committed. Cancellation can only suppress the new baseline.
	_ = v.record(ctx, path, target.abs, fingerprint(written, []byte(updated)))
	if cgIndex != nil {
		cgIndex.InvalidateFile(target.abs)
	}
	return nil
}
