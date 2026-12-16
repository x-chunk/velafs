package fusefs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/storetest"
)

func TestLinkTarget(t *testing.T) {
	tests := []struct {
		link string
		e    store.Entry
		want string
	}{
		{"a/l", store.Entry{Target: "b/c"}, "../b/c"},
		{"l", store.Entry{Target: "b/c"}, "b/c"},
		{"a/b/l", store.Entry{Target: "a/x"}, "../x"},
		{"l", store.Entry{Dangling: true}, "_vela/dangling/l"},
		{"a/l", store.Entry{Dangling: true}, "../_vela/dangling/a/l"},
	}
	for _, tt := range tests {
		if got := linkTarget(tt.link, tt.e); got != tt.want {
			t.Errorf("linkTarget(%q, %+v) = %q, want %q", tt.link, tt.e, got, tt.want)
		}
	}
}

// mountMem mounts s without kernel caching in a temporary directory and unmounts it on cleanup. It
// skips the test where FUSE is not available.
func mountMem(t *testing.T, s store.Store) string {
	t.Helper()
	return mountMemWith(t, s, Options{})
}

// mountMemWith is mountMem with options; UID and GID are always the
// caller's.
func mountMemWith(t *testing.T, s store.Store, o Options) string {
	t.Helper()
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("FUSE not available: /dev/fuse missing")
	}
	if _, err := exec.LookPath("fusermount3"); err != nil {
		t.Skip("FUSE not available: fusermount3 missing")
	}
	dir := t.TempDir()
	o.UID, o.GID = uint32(os.Getuid()), uint32(os.Getgid())
	srv, err := Mount(dir, s, o)
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	t.Cleanup(func() {
		if err := srv.Unmount(); err != nil {
			t.Errorf("Unmount: %v", err)
		}
	})
	return dir
}

func TestMount(t *testing.T) {
	m := storetest.NewMem()
	m.File("docs/a.txt", "hello")
	m.File("docs/sub/b.txt", "b")
	m.Symlink("l", "docs/a.txt")
	m.DanglingSymlink("d")
	mnt := mountMem(t, m)

	ents, err := os.ReadDir(mnt)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"d", "docs", "l"}) {
		t.Errorf("ReadDir(root) = %v, want [d docs l]", names)
	}

	if b, err := os.ReadFile(filepath.Join(mnt, "docs/a.txt")); err != nil || string(b) != "hello" {
		t.Errorf("ReadFile(docs/a.txt) = %q, %v; want hello", b, err)
	}
	if fi, err := os.Stat(filepath.Join(mnt, "docs/a.txt")); err != nil || fi.Mode().Perm() != 0o444 || fi.Size() != 5 {
		t.Errorf("Stat(docs/a.txt) = %v, %v; want mode 0444 size 5", fi, err)
	}
	if fi, err := os.Stat(filepath.Join(mnt, "docs")); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o555 {
		t.Errorf("Stat(docs) = %v, %v; want dir mode 0555", fi, err)
	}
	if got, err := os.Readlink(filepath.Join(mnt, "l")); err != nil || got != "docs/a.txt" {
		t.Errorf("Readlink(l) = %q, %v; want docs/a.txt", got, err)
	}
	if b, err := os.ReadFile(filepath.Join(mnt, "l")); err != nil || string(b) != "hello" {
		t.Errorf("ReadFile(l) = %q, %v; want hello through the symlink", b, err)
	}
	if _, err := os.ReadFile(filepath.Join(mnt, "d")); !errors.Is(err, syscall.ENOENT) {
		t.Errorf("ReadFile(dangling d) error = %v, want ENOENT", err)
	}
	if _, err := os.Stat(filepath.Join(mnt, "nope")); !errors.Is(err, syscall.ENOENT) {
		t.Errorf("Stat(nope) error = %v, want ENOENT", err)
	}
	if err := os.Mkdir(filepath.Join(mnt, "x"), 0o755); !errors.Is(err, syscall.EROFS) {
		t.Errorf("Mkdir error = %v, want EROFS", err)
	}
	if err := os.WriteFile(filepath.Join(mnt, "docs/a.txt"), []byte("x"), 0o644); !errors.Is(err, syscall.EROFS) {
		t.Errorf("WriteFile error = %v, want EROFS", err)
	}
}
