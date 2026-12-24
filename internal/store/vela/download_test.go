package vela

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.xchunk.org/vela/api"

	"go.xchunk.org/velafs/internal/store"
)

// readAll opens p at off and returns its content and metadata.
func readAll(t *testing.T, s *Store, p string, off int64) (string, store.Content) {
	t.Helper()
	c, err := s.OpenAt(context.Background(), p, off, 0)
	if err != nil {
		t.Fatalf("OpenAt(%q, %d): %v", p, off, err)
	}
	defer c.Close()
	b, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), c
}

func TestDownloadRangePartial(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Range"); got != "bytes=2-" {
			t.Errorf("Range = %q, want bytes=2-", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test" {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("ETag", `"sha256:`+testSHA+`"`)
		w.Header().Set("Content-Range", "bytes 2-4/5")
		w.WriteHeader(http.StatusPartialContent)
		io.WriteString(w, "llo")
	})
	s, _ := newTestStore(t, mux)

	got, c := readAll(t, s, "a.txt", 2)
	if got != "llo" || c.Version != "sha256:"+testSHA || c.Size != 5 {
		t.Fatalf("got %q, version %q, size %d; want llo, sha256:<hex>, 5", got, c.Version, c.Size)
	}
}

func TestDownloadRangeFromStartSendsNoRange(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Range"); got != "" {
			t.Errorf("Range = %q, want none", got)
		}
		w.Header().Set("Content-Length", "5")
		io.WriteString(w, "hello")
	})
	s, _ := newTestStore(t, mux)
	if got, c := readAll(t, s, "a.txt", 0); got != "hello" || c.Size != 5 {
		t.Fatalf("got %q, size %d", got, c.Size)
	}
}

func TestDownloadRangeServerIgnoresRange(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "5")
		io.WriteString(w, "hello")
	})
	s, _ := newTestStore(t, mux)
	if got, c := readAll(t, s, "a.txt", 2); got != "llo" || c.Size != 5 {
		t.Fatalf("got %q, size %d; want llo, 5", got, c.Size)
	}
}

func TestDownloadRangePastEnd(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes */5")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	})
	s, _ := newTestStore(t, mux)
	if got, c := readAll(t, s, "a.txt", 5); got != "" || c.Size != 5 {
		t.Fatalf("got %q, size %d; want empty, 5", got, c.Size)
	}
}

func TestDownloadRangeError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, api.CodeNotFound)
	})
	s, _ := newTestStore(t, mux)
	if _, err := s.OpenAt(context.Background(), "nope", 0, 0); !errors.Is(err, store.ErrNotExist) {
		t.Fatalf("OpenAt error = %v, want ErrNotExist", err)
	}
}

func TestDownloadRangeRedirectDropsKey(t *testing.T) {
	// Vela may redirect content to R2; the API key must not follow.
	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("redirect target got Authorization %q", got)
		}
		w.Header().Set("ETag", `"r2etag"`)
		io.WriteString(w, "hello")
	}))
	defer r2.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r2.URL+"/obj", http.StatusFound)
	})
	s, _ := newTestStore(t, mux)
	if got, c := readAll(t, s, "a.txt", 0); got != "hello" || c.Version != `"r2etag"` {
		t.Fatalf("got %q, version %q", got, c.Version)
	}
}

func TestDownloadRangePastEndWithoutContentRange(t *testing.T) {
	// A 416 proves the file ends at or before off even without a size, so
	// the stream must still read as being at the end.
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	})
	s, _ := newTestStore(t, mux)
	if got, c := readAll(t, s, "a.txt", 7); got != "" || c.Size < 0 || c.Size > 7 {
		t.Fatalf("got %q, size %d; want empty with a size at most 7", got, c.Size)
	}
}

func TestDownloadRangeAsksForIdentityEncoding(t *testing.T) {
	// With gzip, nginx turns the ETag weak and drops the length; a later
	// Range reopen (never gzipped) would then never match the first version.
	for _, off := range []int64{0, 2} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Accept-Encoding"); got != "identity" {
				t.Errorf("off %d: Accept-Encoding = %q, want identity", off, got)
			}
			w.Header().Set("Content-Length", "5")
			io.WriteString(w, "hello")
		})
		s, _ := newTestStore(t, mux)
		readAll(t, s, "a.txt", off)
	}
}

func TestDownloadRangeNormalizesSHAETag(t *testing.T) {
	for _, tc := range []struct{ etag, want string }{
		{`"sha256:` + testSHA + `"`, "sha256:" + testSHA},
		{`"r2etag"`, `"r2etag"`},
		{`"sha256:short"`, `"sha256:short"`},
		{`W/"sha256:` + testSHA + `"`, `W/"sha256:` + testSHA + `"`},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", tc.etag)
			io.WriteString(w, "hello")
		})
		s, _ := newTestStore(t, mux)
		if _, c := readAll(t, s, "a.txt", 0); c.Version != tc.want {
			t.Errorf("ETag %s: Version = %q, want %q", tc.etag, c.Version, tc.want)
		}
	}
}

// redirectTo returns a Store whose server redirects content to target.
func redirectTo(t *testing.T, target string) *Store {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	})
	s, _ := newTestStore(t, mux)
	return s
}

// A presigned URL grants access to the file, and errors end up in the log.
func TestTransportErrorHidesPresignedQuery(t *testing.T) {
	r2 := httptest.NewServer(http.NotFoundHandler())
	r2.Close() // refuses connections
	s := redirectTo(t, r2.URL+"/obj?X-Amz-Signature=secret")
	_, err := s.OpenAt(context.Background(), "a.txt", 0, 0)
	if !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("OpenAt error = %v, want ErrUnavailable", err)
	}
	if strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), r2.URL+"/obj") {
		t.Fatalf("error = %q, want the URL without its query", err)
	}
}

// An error from the redirect target, such as an expired presigned URL, says
// nothing about the key's permissions or whether the file exists in Vela.
func TestRedirectTargetErrorIsUnavailable(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
		}))
		defer r2.Close()
		_, err := redirectTo(t, r2.URL+"/obj").OpenAt(context.Background(), "a.txt", 0, 0)
		if !errors.Is(err, store.ErrUnavailable) {
			t.Errorf("status %d: error = %v, want ErrUnavailable", status, err)
		}
	}
}

func TestDownloadRangeLimited(t *testing.T) {
	for _, tc := range []struct {
		off, n int64
		want   string
	}{{0, 3, "bytes=0-2"}, {2, 3, "bytes=2-4"}, {2, 0, "bytes=2-"}, {0, 0, ""}} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET "+api.RouteCont+"/{path...}", func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Range"); got != tc.want {
				t.Errorf("off %d, n %d: Range = %q, want %q", tc.off, tc.n, got, tc.want)
			}
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader("0123456789"))
		})
		s, _ := newTestStore(t, mux)
		c, err := s.OpenAt(context.Background(), "a.txt", tc.off, tc.n)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if c.Size != 10 {
			t.Errorf("off %d, n %d: Size = %d, want the file's 10", tc.off, tc.n, c.Size)
		}
	}
}
