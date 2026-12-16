package fusefs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.xchunk.org/velafs/internal/store/cache"
	"go.xchunk.org/velafs/internal/store/storetest"
)

func TestReadAfterServerGrowthIsComplete(t *testing.T) {
	// The kernel stops reading at the size it has cached. A file that grew
	// on the server since must still be read in full, not cut silently.
	m := storetest.NewMem()
	m.File("d/a", "a")
	mnt := mountMemWith(t, cache.New(m, 5*time.Second), Options{CacheTTL: 5 * time.Second})

	if _, err := os.ReadDir(filepath.Join(mnt, "d")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mnt, "d/a")); err != nil {
		t.Fatal(err)
	}
	m.File("d/a", "abcdefgh")
	got, err := os.ReadFile(filepath.Join(mnt, "d/a"))
	if err != nil || string(got) != "abcdefgh" {
		t.Fatalf("ReadFile = %q, %v; want the grown content", got, err)
	}
}
