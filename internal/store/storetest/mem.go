// Package storetest provides an in-memory store.Store for tests.
package storetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"go.xchunk.org/velafs/internal/store"
)

// Mem is an in-memory store.Store. Directories are implicit: a directory
// exists while some file or symlink lives below it. It is safe for
// concurrent use, and its contents may change while handles read from it,
// which tests use to simulate server-side changes.
type Mem struct {
	mu      sync.Mutex
	entries map[string]memEntry
	now     time.Time
}

type memEntry struct {
	store.Entry
	data []byte
	sum  string
}

// NewMem returns an empty store.
func NewMem() *Mem {
	return &Mem{entries: map[string]memEntry{}, now: time.Unix(1_700_000_000, 0).UTC()}
}

// tick returns a strictly increasing time, so each change is observable.
func (m *Mem) tick() time.Time {
	m.now = m.now.Add(time.Second)
	return m.now
}

// File creates or replaces the file at p with content and bumps its revision.
func (m *Mem) File(p, content string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := sha256.Sum256([]byte(content))
	rev := m.entries[p].Revision + 1
	m.entries[p] = memEntry{
		Entry: store.Entry{
			Path: p, Name: path.Base(p), Kind: store.KindFile, Size: int64(len(content)),
			ModTime: m.tick(), Revision: rev, Digest: "sha256:" + hex.EncodeToString(sum[:]),
		},
		data: []byte(content),
		sum:  hex.EncodeToString(sum[:]),
	}
}

// Symlink creates a live symlink at p that refers to target.
func (m *Mem) Symlink(p, target string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[p] = memEntry{Entry: store.Entry{
		Path: p, Name: path.Base(p), Kind: store.KindSymlink, ModTime: m.tick(), Revision: 1, Target: target,
	}}
}

// DanglingSymlink creates a symlink at p whose target is not reachable.
func (m *Mem) DanglingSymlink(p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[p] = memEntry{Entry: store.Entry{
		Path: p, Name: path.Base(p), Kind: store.KindSymlink, ModTime: m.tick(), Revision: 1, Dangling: true,
	}}
}

// isDir reports whether some entry lives below dir. Callers hold m.mu.
func (m *Mem) isDir(dir string) bool {
	if dir == "" {
		return true
	}
	for p := range m.entries {
		if strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

func dirEntry(p string) store.Entry {
	name := path.Base(p)
	if p == "" {
		name = ""
	}
	return store.Entry{Path: p, Name: name, Kind: store.KindDir}
}

// Stat implements store.Store.
func (m *Mem) Stat(_ context.Context, p string) (store.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[p]; ok {
		return e.Entry, nil
	}
	if m.isDir(p) {
		return dirEntry(p), nil
	}
	return store.Entry{}, fmt.Errorf("%w: %s", store.ErrNotExist, p)
}

// List implements store.Store.
func (m *Mem) List(_ context.Context, dir string) ([]store.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.isDir(dir) {
		return nil, fmt.Errorf("%w: %s", store.ErrNotExist, dir)
	}
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	seen := map[string]store.Entry{}
	for p, e := range m.entries {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		if name, _, nested := strings.Cut(rest, "/"); nested {
			seen[name] = dirEntry(prefix + name)
		} else {
			seen[rest] = e.Entry
		}
	}
	out := make([]store.Entry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// OpenAt implements store.Store. The stream reads a snapshot taken at open
// time, like an HTTP response body would, and ends after n bytes if n is
// positive.
func (m *Mem) OpenAt(_ context.Context, p string, off, n int64) (store.Content, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[p]
	if !ok || e.Kind != store.KindFile {
		return store.Content{}, fmt.Errorf("%w: %s", store.ErrNotExist, p)
	}
	data := e.data[min(off, int64(len(e.data))):]
	if n > 0 {
		data = data[:min(n, int64(len(data)))]
	}
	return store.Content{
		ReadCloser: io.NopCloser(bytes.NewReader(data)),
		Version:    "sha256:" + e.sum,
		Size:       e.Size,
	}, nil
}
