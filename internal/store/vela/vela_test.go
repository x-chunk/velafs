package vela

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.xchunk.org/vela/api"
	"go.xchunk.org/vela/client"

	"go.xchunk.org/velafs/internal/store"
)

var mountTime = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

// newTestStore starts a fake Vela server with mux and returns a Store for it.
func newTestStore(t *testing.T, mux *http.ServeMux) (*Store, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := client.New(srv.URL, "test", client.WithRetries(0))
	if err != nil {
		t.Fatal(err)
	}
	return New(c, mountTime), srv
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code api.ErrorCode) {
	writeJSON(w, code.Status(), api.ErrorResponse{Error: &api.Error{Code: code}})
}

func ptr[T any](v T) *T { return &v }

func TestListMapsDirsAndObjects(t *testing.T) {
	updated := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteObject, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("prefix"); got != "docs/" {
			t.Errorf("prefix = %q, want docs/", got)
		}
		writeJSON(w, 200, api.Listing{
			Prefix: "docs/",
			Dirs:   []string{"docs/math/"},
			Objects: []api.Object{
				{Path: "docs/a.txt", Name: "a.txt", Kind: api.KindFile, Size: 5, UpdatedAt: updated, Revision: 3},
				{Path: "docs/l", Name: "l", Kind: api.KindSymlink, UpdatedAt: updated, Revision: 1,
					Target: &api.SymlinkTarget{ID: "x", Path: ptr("docs/a.txt"), State: api.TargetOK}},
				{Path: "docs/d", Name: "d", Kind: api.KindSymlink, UpdatedAt: updated, Revision: 1,
					Target: &api.SymlinkTarget{ID: "y", Path: ptr("old/b.txt"), State: api.TargetTrashed}},
			},
		})
	})
	s, _ := newTestStore(t, mux)

	got, err := s.List(context.Background(), "docs")
	if err != nil {
		t.Fatal(err)
	}
	want := []store.Entry{
		{Path: "docs/a.txt", Name: "a.txt", Kind: store.KindFile, Size: 5, ModTime: updated, Revision: 3},
		{Path: "docs/d", Name: "d", Kind: store.KindSymlink, ModTime: updated, Revision: 1, Dangling: true},
		{Path: "docs/l", Name: "l", Kind: store.KindSymlink, ModTime: updated, Revision: 1, Target: "docs/a.txt"},
		{Path: "docs/math", Name: "math", Kind: store.KindDir, ModTime: mountTime},
	}
	if len(got) != len(want) {
		t.Fatalf("List = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestStatRootWithoutRequest(t *testing.T) {
	s, _ := newTestStore(t, http.NewServeMux())
	e, err := s.Stat(context.Background(), "")
	if err != nil || e.Kind != store.KindDir || !e.ModTime.Equal(mountTime) {
		t.Fatalf("Stat(root) = %+v, %v; want a directory", e, err)
	}
}

func TestStatDirFallback(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteObject+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, api.CodeNotFound)
	})
	mux.HandleFunc("GET "+api.RouteObject, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("prefix") != "docs/" || q.Get("limit") != "1" {
			t.Errorf("query = %v, want prefix=docs/ limit=1", q)
		}
		writeJSON(w, 200, api.Listing{Prefix: "docs/", Dirs: []string{"docs/math/"}, Objects: []api.Object{}})
	})
	s, _ := newTestStore(t, mux)

	e, err := s.Stat(context.Background(), "docs")
	want := store.Entry{Path: "docs", Name: "docs", Kind: store.KindDir, ModTime: mountTime}
	if err != nil || e != want {
		t.Fatalf("Stat(docs) = %+v, %v; want %+v", e, err, want)
	}
}

func TestStatMissing(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteObject+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, api.CodeNotFound)
	})
	mux.HandleFunc("GET "+api.RouteObject, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, api.Listing{Dirs: []string{}, Objects: []api.Object{}})
	})
	s, _ := newTestStore(t, mux)

	if _, err := s.Stat(context.Background(), "nope"); !errors.Is(err, store.ErrNotExist) {
		t.Fatalf("Stat(nope) error = %v, want ErrNotExist", err)
	}
}

func TestErrorMapping(t *testing.T) {
	tests := []struct {
		code api.ErrorCode
		want error
	}{
		{api.CodeInvalidPath, store.ErrNotExist},
		{api.CodeUnauthorized, store.ErrPermission},
		{api.CodeForbidden, store.ErrPermission},
		{api.CodeUnavailable, store.ErrUnavailable},
		{api.CodeRateLimited, store.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET "+api.RouteObject, func(w http.ResponseWriter, r *http.Request) {
				writeErr(w, tt.code)
			})
			s, _ := newTestStore(t, mux)
			if _, err := s.List(context.Background(), ""); !errors.Is(err, tt.want) {
				t.Fatalf("List error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestServerDownIsUnavailable(t *testing.T) {
	s, srv := newTestStore(t, http.NewServeMux())
	srv.Close()
	if _, err := s.List(context.Background(), ""); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("List error = %v, want ErrUnavailable", err)
	}
}

func TestCanceledIsNotUnavailable(t *testing.T) {
	s, _ := newTestStore(t, http.NewServeMux())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.List(ctx, "")
	if err == nil || errors.Is(err, store.ErrUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatalf("List error = %v, want context.Canceled only", err)
	}
}

func TestOpenReportsVersion(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("path") != "docs/a.txt" {
			t.Errorf("path = %q", r.PathValue("path"))
		}
		w.Header().Set("ETag", `"sha256:abc"`)
		w.Header().Set("Content-Length", "5")
		io.WriteString(w, "hello")
	})
	s, _ := newTestStore(t, mux)

	c, err := s.Open(context.Background(), "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	b, err := io.ReadAll(c)
	if err != nil || string(b) != "hello" || c.SHA256 != "abc" || c.Size != 5 {
		t.Fatalf("Open = %q, sha %q, size %d, %v", b, c.SHA256, c.Size, err)
	}
}

func TestOpenMissing(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, api.CodeNotFound)
	})
	s, _ := newTestStore(t, mux)
	if _, err := s.Open(context.Background(), "nope"); !errors.Is(err, store.ErrNotExist) {
		t.Fatalf("Open error = %v, want ErrNotExist", err)
	}
}

func TestStatDirAboveKeyPrefix(t *testing.T) {
	// A key limited to "docs/" may not stat "docs" (outside "docs/"), but
	// may list it, as the root listing already shows the directory.
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteObject+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, api.CodeForbidden)
	})
	mux.HandleFunc("GET "+api.RouteObject, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, api.Listing{Prefix: "docs/", Dirs: []string{}, Objects: []api.Object{{Path: "docs/a.txt", Name: "a.txt"}}})
	})
	s, _ := newTestStore(t, mux)

	e, err := s.Stat(context.Background(), "docs")
	if err != nil || e.Kind != store.KindDir {
		t.Fatalf("Stat(docs) = %+v, %v; want a directory", e, err)
	}
}

func TestStatForbiddenEverywhere(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteObject+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, api.CodeForbidden)
	})
	mux.HandleFunc("GET "+api.RouteObject, func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, api.CodeForbidden)
	})
	s, _ := newTestStore(t, mux)
	if _, err := s.Stat(context.Background(), "other"); !errors.Is(err, store.ErrPermission) {
		t.Fatalf("Stat(other) error = %v, want ErrPermission", err)
	}
}

func TestOpenWithoutDigestReportsRevision(t *testing.T) {
	// Behind nginx the ETag is nginx's own, so Open takes the revision from
	// a stat to tell same-size versions apart.
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"6560f-5"`)
		io.WriteString(w, "hello")
	})
	mux.HandleFunc("GET "+api.RouteObject+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, api.Object{Path: "a.txt", Name: "a.txt", Kind: api.KindFile, Size: 5, Revision: 7})
	})
	s, _ := newTestStore(t, mux)

	c, err := s.Open(context.Background(), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.SHA256 != "" || c.Revision != 7 {
		t.Fatalf("Open = sha %q, revision %d; want no digest, revision 7", c.SHA256, c.Revision)
	}
}
