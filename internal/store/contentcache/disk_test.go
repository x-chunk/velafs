package contentcache

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// digestOf returns the store digest of s.
func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func newTestDisk(t *testing.T, max int64) (*disk, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := openDisk(dir, max)
	if err != nil {
		t.Fatal(err)
	}
	return d, dir
}

func mustPut(t *testing.T, d *disk, content string) {
	t.Helper()
	if err := d.put(digestOf(content), strings.NewReader(content), nil); err != nil {
		t.Fatalf("put(%q): %v", content, err)
	}
}

// has reports whether d serves content.
func has(t *testing.T, d *disk, content string) bool {
	t.Helper()
	f, err := d.open(digestOf(content))
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil || string(b) != content {
		t.Fatalf("blob for %q holds %q, %v", content, b, err)
	}
	return true
}

// age sets the mtime of the blob holding content to ago in the past.
func age(t *testing.T, d *disk, content string, ago time.Duration) {
	t.Helper()
	at := time.Now().Add(-ago)
	if err := os.Chtimes(d.blobPath(digestOf(content)), at, at); err != nil {
		t.Fatal(err)
	}
}

func TestPutThenOpen(t *testing.T) {
	d, dir := newTestDisk(t, 1<<20)
	mustPut(t, d, "hello")
	if !has(t, d, "hello") {
		t.Fatal("blob missing after put")
	}
	fi, err := os.Stat(d.blobPath(digestOf("hello")))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("blob mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
	for _, sub := range []string{"blobs", "tmp"} {
		fi, err := os.Stat(filepath.Join(dir, sub))
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s mode = %v, %v; want 0700", sub, fi.Mode().Perm(), err)
		}
	}
}

func TestFillDiscardsMismatchedDigest(t *testing.T) {
	d, dir := newTestDisk(t, 1<<20)
	if err := d.put(digestOf("world"), strings.NewReader("hello"), nil); !errors.Is(err, errDigestMismatch) {
		t.Fatalf("put error = %v, want errDigestMismatch", err)
	}
	if _, err := d.open(digestOf("world")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("open after mismatch = %v, want ErrNotExist", err)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "tmp")); len(left) != 0 {
		t.Fatalf("tmp holds %d files after a failed put", len(left))
	}
}

func TestEvictsLeastRecentlyUsed(t *testing.T) {
	d, _ := newTestDisk(t, 10)
	mustPut(t, d, "AAAAAA")
	age(t, d, "AAAAAA", time.Hour)
	mustPut(t, d, "BBBBBB")
	if has(t, d, "AAAAAA") || !has(t, d, "BBBBBB") {
		t.Fatal("want the older blob evicted and the newer kept")
	}
}

func TestOpenTouchesMtime(t *testing.T) {
	d, _ := newTestDisk(t, 12)
	mustPut(t, d, "AAAAAA")
	age(t, d, "AAAAAA", 2*time.Hour)
	mustPut(t, d, "BBBBBB")
	age(t, d, "BBBBBB", time.Hour)
	has(t, d, "AAAAAA") // a hit makes A the most recently used
	mustPut(t, d, "CCCCCC")
	if !has(t, d, "AAAAAA") || has(t, d, "BBBBBB") || !has(t, d, "CCCCCC") {
		t.Fatal("want B evicted, A and C kept")
	}
}

func TestBlobLargerThanMaxNotKept(t *testing.T) {
	d, _ := newTestDisk(t, 4)
	mustPut(t, d, "toolarge")
	if has(t, d, "toolarge") {
		t.Fatal("blob larger than the limit was kept")
	}
}

func TestOpenDiskRemovesStaleTemp(t *testing.T) {
	dir := t.TempDir()
	if _, err := openDisk(dir, 1<<20); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "tmp", "stale")
	fresh := filepath.Join(dir, "tmp", "fresh")
	for p, ago := range map[string]time.Duration{stale: 2 * time.Hour, fresh: time.Minute} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-ago)
		os.Chtimes(p, at, at)
	}
	if _, err := openDisk(dir, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Error("stale temp file survived openDisk")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("fresh temp file was removed; it may belong to another mount")
	}
}

func TestPutRejectsBadDigest(t *testing.T) {
	d, _ := newTestDisk(t, 1<<20)
	for _, dg := range []string{"md5:x", "sha256:XYZ", "sha256:../../etc", ""} {
		if err := d.put(dg, strings.NewReader("x"), nil); err == nil {
			t.Errorf("put(%q) succeeded", dg)
		}
		if _, err := d.open(dg); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("open(%q) = %v, want ErrNotExist", dg, err)
		}
	}
}

// A put below the limit must not rescan the cache: with many blobs that
// would make every fill cost a walk of the whole directory.
func TestPutBelowLimitDoesNotScan(t *testing.T) {
	d, dir := newTestDisk(t, 1<<20)
	mustPut(t, d, "AAAAAA")
	mustPut(t, d, "AAAAAA") // already cached: not counted twice
	mustPut(t, d, "BBBBBB")
	if d.scans != 1 || d.total != 12 {
		t.Fatalf("scans = %d, total = %d; want 1 scan (openDisk) and 12 bytes", d.scans, d.total)
	}
	// Blobs written by an earlier run count against a smaller limit.
	d2, err := openDisk(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	age(t, d2, "AAAAAA", time.Hour)
	age(t, d2, "BBBBBB", time.Hour)
	mustPut(t, d2, "CCCCCC")
	if !has(t, d2, "CCCCCC") || has(t, d2, "AAAAAA") && has(t, d2, "BBBBBB") {
		t.Fatal("blobs from an earlier run were not evicted")
	}
}

// When the file system is full, the cache gives up old blobs for a new one
// instead of no longer caching anything.
func TestFullDiskEvictsAndRetries(t *testing.T) {
	d, dir := newTestDisk(t, 1<<20)
	mustPut(t, d, "AAAAAA")
	age(t, d, "AAAAAA", time.Hour)
	// A file system with room for the old blob plus two bytes.
	d.write = func(f *os.File, p []byte) (int, error) {
		if _, err := os.Stat(d.blobPath(digestOf("AAAAAA"))); err == nil {
			n, _ := f.Write(p[:2])
			return n, &fs.PathError{Op: "write", Path: f.Name(), Err: syscall.ENOSPC}
		}
		return f.Write(p)
	}
	mustPut(t, d, "BBBBBB")
	if has(t, d, "AAAAAA") || !has(t, d, "BBBBBB") {
		t.Fatal("want the old blob evicted and the new one kept")
	}

	// Nothing left to give up helps: the put fails and leaves no file.
	d.write = func(*os.File, []byte) (int, error) { return 0, syscall.ENOSPC }
	if err := d.put(digestOf("C"), strings.NewReader("C"), nil); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("put on a full disk = %v, want ENOSPC", err)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "tmp")); len(left) != 0 {
		t.Fatalf("tmp holds %d files after a failed put", len(left))
	}
}
