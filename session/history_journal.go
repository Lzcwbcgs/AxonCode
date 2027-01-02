package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

const maxFrames = 128
const maxFrameBytes = 16 << 20

// One cursor per manager, shared by pinned workers. The DXP1 snapshot is
// followed by independent length + CRC + gob frames. Never resume appending
// after a restart, replacement, failed write or change to the saved prefix.
type historyJournal struct {
	sync.Mutex
	file    os.FileInfo
	prefix  any
	frames  int
	version *HistoryVersion
}

// Lock a stable sidecar: checkpoint renames replace the history inode.
// Hold through cursor publication so another instance cannot interleave a
// checkpoint or a second append between prefix validation and the final stat.
func lockHistory(path string) (*flock.Flock, error) {
	lock := flock.New(path + ".lock")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ok, err := lock.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("history lock unavailable")
	}
	return lock, nil
}

// HistoryVersion identifies one successfully saved prefix. Its identity,
// length and backing file must all match before skipping comparison.
type HistoryVersion struct{ count int }

func SaveHistory[T any](m *Manager, h []T, clone func(T) T) error {
	_, err := SaveHistoryUpdate(m, h, clone, func(a, b []T) bool { return reflect.DeepEqual(a, b) }, nil, 0)
	return err
}

// SaveHistoryUpdate accepts a suffix count only from an append-only producer.
// A replacement, stale version or external writer requires revalidation.
func SaveHistoryUpdate[T any](m *Manager, h []T, clone func(T) T, equal func([]T, []T) bool, base *HistoryVersion, appended int) (*HistoryVersion, error) {
	j := m.journal
	if j == nil {
		return nil, m.SaveGob(historyGob, h)
	}
	j.Lock()
	defer j.Unlock()
	path := filepath.Join(m.convDir, historyGob)
	lock, err := lockHistory(path)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	prior, ok := j.prefix.([]T)
	incremental := false
	trusted := base != nil && base == j.version && appended > 0 && base.count == len(prior) && len(h)-len(prior) == appended
	if ok && len(h) >= len(prior) && j.matches(path) && (trusted || equal(prior, h[:len(prior)])) {
		if len(h) == len(prior) {
			return j.version, nil
		}
		var err error
		incremental, err = j.appendFrame(path, h[len(prior):])
		if err != nil {
			return nil, err
		}
	}
	if !incremental {
		if err := saveGobFile(path, h); err != nil {
			return nil, err
		}
		prior = make([]T, 0, len(h))
		j.frames = 0
	}
	for _, msg := range h[len(prior):] {
		prior = append(prior, clone(msg))
	}
	j.prefix = prior
	j.version = &HistoryVersion{count: len(prior)}
	// On Windows os.Stat may resolve file identity lazily by path. Pin
	// the identity now, before another process can replace the checkpoint.
	j.file = nil
	if f, e := os.Open(path); e == nil {
		j.file, _ = f.Stat()
		f.Close()
	}
	return j.version, nil
}

func (j *historyJournal) matches(path string) bool {
	if j.file == nil {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && os.SameFile(info, j.file) &&
		info.Size() == j.file.Size() && info.ModTime() == j.file.ModTime()
}

func (j *historyJournal) appendFrame(path string, delta any) (bool, error) {
	if j.frames >= maxFrames {
		return false, nil
	}
	var frame bytes.Buffer
	frame.Write(make([]byte, 8))
	if err := gob.NewEncoder(&frame).Encode(delta); err != nil {
		return false, err
	}
	if frame.Len()-8 > maxFrameBytes {
		return false, nil
	}
	data := frame.Bytes()
	binary.LittleEndian.PutUint32(data, uint32(len(data)-8))
	binary.LittleEndian.PutUint32(data[4:], crc32.ChecksumIEEE(data[8:]))
	j.file = nil
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return false, err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, closeErr
	}
	j.frames++
	return true, nil
}

// Never apply a suffix after a broken frame. Keep the validated prefix,
// but propagate actual filesystem errors rather than treating them as EOF.
var errJournalTail = errors.New("incomplete history journal")

func replayHistory(r *bufio.Reader, v any) error {
	dst := reflect.ValueOf(v).Elem()
	if dst.Kind() != reflect.Slice {
		return nil
	}
	for i := 0; ; i++ {
		var header [8]byte
		if _, err := io.ReadFull(r, header[:]); err == io.EOF {
			return nil
		} else if err == io.ErrUnexpectedEOF {
			return errJournalTail
		} else if err != nil {
			return err
		}
		n := binary.LittleEndian.Uint32(header[:])
		if i >= maxFrames || n > maxFrameBytes {
			return errJournalTail
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err == io.EOF || err == io.ErrUnexpectedEOF {
			return errJournalTail
		} else if err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(header[4:]) != crc32.ChecksumIEEE(data) {
			return errJournalTail
		}
		delta := reflect.New(dst.Type())
		if err := gob.NewDecoder(bytes.NewReader(data)).Decode(delta.Interface()); err != nil {
			return errJournalTail
		}
		dst.Set(reflect.AppendSlice(dst, delta.Elem()))
	}
}
