// Package vela implements store.Store over a Vela server through
// go.xchunk.org/vela/client.
package vela

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"go.xchunk.org/vela/api"
	"go.xchunk.org/vela/client"

	"go.xchunk.org/velafs/internal/store"
)

// Store is a read-only store.Store backed by a Vela server. It is safe for
// concurrent use as long as the underlying clients are.
type Store struct {
	c         *client.Client
	base      string
	key       string
	userAgent string
	hc        *http.Client
	mountTime time.Time
}

// Config configures a Store.
type Config struct {
	// Client serves metadata requests.
	Client *client.Client
	// BaseURL, Key and UserAgent are what Client was created with. Content
	// ranges are fetched without Client (see downloadRange), so they are
	// needed again.
	BaseURL, Key, UserAgent string
	// HTTP sends content requests; nil means http.DefaultClient. New copies
	// it; the caller's client is not modified.
	HTTP *http.Client
	// MountTime is the modification time of every directory: Vela has no
	// directory objects.
	MountTime time.Time
}

// New returns a Store for cfg. Its content requests never forward the API
// key on a redirect, since Vela may redirect content to R2 or another host.
func New(cfg Config) *Store {
	if cfg.HTTP == nil {
		cfg.HTTP = http.DefaultClient
	}
	hc := *cfg.HTTP
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Authorization")
		req.Header.Del("Referer")
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &Store{
		c: cfg.Client, base: strings.TrimRight(cfg.BaseURL, "/"), key: cfg.Key,
		userAgent: cfg.UserAgent, hc: &hc, mountTime: cfg.MountTime,
	}
}

var _ store.Store = (*Store)(nil)

// prefix turns a store directory into a Vela listing prefix.
func prefix(dir string) string {
	if dir == "" {
		return ""
	}
	return dir + "/"
}

func (s *Store) dirEntry(p string) store.Entry {
	return store.Entry{Path: p, Name: p[strings.LastIndex(p, "/")+1:], Kind: store.KindDir, ModTime: s.mountTime}
}

// objectEntry converts a Vela object. Expired objects are kept: the
// authenticated API still serves them.
func objectEntry(o api.Object) store.Entry {
	e := store.Entry{Path: o.Path, Name: o.Name, Kind: store.KindFile, Size: o.Size, ModTime: o.UpdatedAt, Revision: o.Revision}
	if o.Kind == api.KindFile && isSHA256Hex(o.SHA256) {
		e.Digest = "sha256:" + o.SHA256
	}
	if o.Kind == api.KindSymlink {
		e.Kind = store.KindSymlink
		e.Size = 0
		// A trashed target still reports its original path, which may since
		// hold another object, so only a live target is followed.
		if t := o.Target; t != nil && t.State == api.TargetOK && t.Path != nil {
			e.Target = *t.Path
		} else {
			e.Dangling = true
		}
	}
	return e
}

// Stat implements store.Store. A path that is not an object, or that the key
// may not stat, is checked as a directory prefix, which costs a second
// request.
func (s *Store) Stat(ctx context.Context, p string) (store.Entry, error) {
	if p == "" {
		return s.dirEntry(""), nil
	}
	o, err := s.c.Stat(ctx, p)
	if err == nil {
		return objectEntry(*o), nil
	}
	// A key limited to "docs/" may not stat "docs" itself, which lies
	// outside its prefix, yet may list it: the directories above a key's
	// prefix only exist as listings. Fall back to the prefix check for
	// forbidden as well as not_found.
	if !api.IsCode(err, api.CodeNotFound, api.CodeForbidden) {
		return store.Entry{}, mapErr(err)
	}
	l, err := s.c.List(ctx, client.ListOptions{Prefix: prefix(p), Limit: 1})
	if err != nil {
		return store.Entry{}, mapErr(err)
	}
	if len(l.Dirs) == 0 && len(l.Objects) == 0 {
		return store.Entry{}, fmt.Errorf("%w: %s", store.ErrNotExist, p)
	}
	return s.dirEntry(p), nil
}

// List implements store.Store. Vela answers an empty listing for a prefix
// that does not exist, so List does not report ErrNotExist for it.
func (s *Store) List(ctx context.Context, dir string) ([]store.Entry, error) {
	l, err := s.c.ListAll(ctx, client.ListOptions{Prefix: prefix(dir)})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]store.Entry, 0, len(l.Dirs)+len(l.Objects))
	for _, d := range l.Dirs {
		out = append(out, s.dirEntry(strings.TrimSuffix(d, "/")))
	}
	for _, o := range l.Objects {
		out = append(out, objectEntry(o))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// OpenAt implements store.Store. Version is "sha256:<hex>", equal to the
// entry's Digest, when Vela serves the bytes (its ETag is the content
// SHA-256); after a redirect it is the raw ETag of whatever serves them.
func (s *Store) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	body, etag, size, err := s.downloadRange(ctx, p, off, n)
	if err != nil {
		return store.Content{}, mapErr(err)
	}
	return store.Content{ReadCloser: body, Version: etag, Size: size}, nil
}

// mapErr wraps err in the store sentinel that matches it. Context errors
// pass through unchanged so cancellation is not reported as an outage.
func mapErr(err error) error {
	var ae *api.Error
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case api.IsCode(err, api.CodeNotFound, api.CodeInvalidPath):
		// A path Vela cannot hold, such as one under the reserved _vela/
		// segment used for dangling symlinks, does not exist either.
		return fmt.Errorf("%w: %v", store.ErrNotExist, err)
	case api.IsCode(err, api.CodeUnauthorized, api.CodeForbidden):
		return fmt.Errorf("%w: %v", store.ErrPermission, err)
	case api.IsCode(err, api.CodeUnavailable, api.CodeRateLimited):
		return fmt.Errorf("%w: %v", store.ErrUnavailable, err)
	case errors.As(err, &ae):
		return err
	default:
		// Anything that is not an API error failed before a response was
		// decoded: DNS, connection, TLS or a truncated body.
		return fmt.Errorf("%w: %v", store.ErrUnavailable, err)
	}
}
