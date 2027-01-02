package session

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
)

const maxFrames = 128
const maxFrameBytes = 16 << 20

// One cursor per manager, shared by pinned workers. The DXP1 snapshot is
// followed by independent length + CRC + gob frames. Never resume appending
// after a restart, replacement, failed write or change to the saved prefix.
type historyJournal struct {
	sync.Mutex
	file   os.FileInfo
	prefix any
	frames int
}

func SaveHistory[T any](m *Manager, h []T, clone func(T) T) error {
	j := m.journal
	if j == nil {
		return m.SaveGob(historyGob, h)
	}
	j.Lock()
	defer j.Unlock()
	path := filepath.Join(m.convDir, historyGob)
	prior, ok := j.prefix.([]T)
	incremental := false
	if ok && len(h) >= len(prior) && j.matches(path) && reflect.DeepEqual(prior, h[:len(prior)]) {
		if len(h) == len(prior) {
			return nil
		}
		var err error
		incremental, err = j.appendFrame(path, h[len(prior):])
		if err != nil {
			return err
		}
	}
	if !incremental {
		if err := m.SaveGob(historyGob, h); err != nil {
			return err
		}
		prior = make([]T, 0, len(h))
		j.frames = 0
	}
	for _, msg := range h[len(prior):] {
		prior = append(prior, clone(msg))
	}
	j.prefix = prior
	j.file, _ = os.Stat(path)
	return nil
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

// An interrupted last write leaves all preceding records usable.
func replayHistory(r *bufio.Reader, v any) error {
	dst := reflect.ValueOf(v).Elem()
	if dst.Kind() != reflect.Slice {
		return nil
	}
	for i := 0; ; i++ {
		var header [8]byte
		if _, err := io.ReadFull(r, header[:]); err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil
		} else if err != nil {
			return err
		}
		n := binary.LittleEndian.Uint32(header[:])
		if i >= maxFrames || n > maxFrameBytes {
			return fmt.Errorf("invalid history frame %d", i)
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil
		} else if err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(header[4:]) != crc32.ChecksumIEEE(data) {
			return fmt.Errorf("history frame %d checksum mismatch", i)
		}
		delta := reflect.New(dst.Type())
		if err := gob.NewDecoder(bytes.NewReader(data)).Decode(delta.Interface()); err != nil {
			return err
		}
		dst.Set(reflect.AppendSlice(dst, delta.Elem()))
	}
}
