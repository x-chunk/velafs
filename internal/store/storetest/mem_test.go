package storetest

import (
	"context"
	"errors"
	"io"
	"testing"

	"go.xchunk.org/velafs/internal/store"
)

func TestMemStatList(t *testing.T) {
	ctx := context.Background()
	m := NewMem()
	m.File("docs/a.txt", "hi")
	m.File("docs/sub/b.txt", "x")
	m.Symlink("l", "docs/a.txt")

	for _, p := range []string{"", "docs"} {
		e, err := m.Stat(ctx, p)
		if err != nil || e.Kind != store.KindDir {
			t.Fatalf("Stat(%q) = %+v, %v; want a directory", p, e, err)
		}
	}
	if e, err := m.Stat(ctx, "docs/a.txt"); err != nil || e.Kind != store.KindFile || e.Size != 2 {
		t.Fatalf("Stat(docs/a.txt) = %+v, %v; want a 2-byte file", e, err)
	}
	if _, err := m.Stat(ctx, "nope"); !errors.Is(err, store.ErrNotExist) {
		t.Fatalf("Stat(nope) error = %v, want ErrNotExist", err)
	}
	if e, err := m.Stat(ctx, "l"); err != nil || e.Kind != store.KindSymlink || e.Target != "docs/a.txt" {
		t.Fatalf("Stat(l) = %+v, %v; want a symlink to docs/a.txt", e, err)
	}

	got, err := m.List(ctx, "docs")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "a.txt" || got[0].Kind != store.KindFile ||
		got[1].Name != "sub" || got[1].Kind != store.KindDir {
		t.Fatalf("List(docs) = %+v; want a.txt (file), sub (dir)", got)
	}
}

func TestMemOpen(t *testing.T) {
	ctx := context.Background()
	m := NewMem()
	m.File("docs/a.txt", "hi")

	c, err := m.Open(ctx, "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(c)
	c.Close()
	if err != nil || string(b) != "hi" {
		t.Fatalf("read %q, %v; want %q", b, err, "hi")
	}

	m.File("docs/a.txt", "hey")
	c2, err := m.Open(ctx, "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	c2.Close()
	if c.SHA256 == c2.SHA256 {
		t.Fatalf("SHA256 did not change after the content changed: %q", c.SHA256)
	}
}
