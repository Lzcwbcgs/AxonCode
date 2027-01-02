package session

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// A single bounded cache shared with pinned workers, protected by stateMu.
// Always validate the file identity before reuse, including after a switch.
type writeCache struct {
	state         stateFile
	info          os.FileInfo
	prompt, tools prefixStamp
}
type prefixStamp struct {
	digest [sha256.Size]byte
	info   os.FileInfo
}

func (m *Manager) writeCache() *writeCache {
	if m.writes == nil {
		return new(writeCache)
	}
	return m.writes
}

func sameSavedFile(path string, prev os.FileInfo) bool {
	if prev == nil {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == prev.Size() && info.ModTime().Equal(prev.ModTime()) && os.SameFile(prev, info)
}

// Use handle-based identity on Windows, where os.Stat can resolve it lazily.
func fileIdentity(path string) os.FileInfo {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, _ := f.Stat()
	return info
}

func (m *Manager) savePrefixFile(name, text string, stamp *prefixStamp, touch bool) bool {
	path := filepath.Join(m.convDir, name)
	digest := sha256.Sum256([]byte(text))
	known := sameSavedFile(path, stamp.info)
	same := known && digest == stamp.digest
	if !known {
		if fi, e := os.Lstat(path); e == nil && fi.Mode().IsRegular() && fi.Size() == int64(len(text)) {
			b, e := os.ReadFile(path)
			same = e == nil && string(b) == text
		}
	}
	if same {
		if !touch {
			if !known {
				*stamp = prefixStamp{digest: digest, info: fileIdentity(path)}
			}
			return true
		}
		if err := os.Chtimes(path, time.Time{}, time.Now()); err != nil {
			return false
		}
	} else if err := m.writeRaw(name, text); err != nil {
		return false
	}
	*stamp = prefixStamp{digest: digest, info: fileIdentity(path)}
	return true
}

func (m *Manager) updateStateLocked(fn func(*stateFile)) {
	cache := m.writeCache()
	path := filepath.Join(m.convDir, "state.json")
	if !sameSavedFile(path, cache.info) {
		cache.info = nil
		cache.state = stateFile{}
		if b, err := os.ReadFile(path); err == nil {
			var st stateFile
			if json.Unmarshal(b, &st) != nil {
				return
			}
			cache.state = st
			cache.info = fileIdentity(path)
		} else if !os.IsNotExist(err) {
			return
		}
	}
	next := cache.state
	fn(&next)
	if next == cache.state && cache.info != nil {
		return
	}
	b, err := json.MarshalIndent(&next, "", "")
	if err == nil && m.writeRaw("state.json", string(b)) == nil {
		cache.state = next
		cache.info = fileIdentity(path)
	}
}
