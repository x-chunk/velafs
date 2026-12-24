package vela

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"go.xchunk.org/vela/api"
)

// downloadRange fetches n bytes of the content of p from byte off, or the
// rest of the file if n is 0, with a Range request
// to the Vela content route. It returns the body, the ETag (see normalizeETag), and the
// total size of the file (-1 if unknown).
//
// vela/client v0.11 has no ranged download, so this builds the request by
// hand. It mirrors what a client.Client.DownloadRange method would do and
// should move into vela/client when velafs lands in mainline Vela; nothing
// else in velafs builds content requests.
//
// A server that ignores Range (200) is handled by discarding off bytes; the
// stream then goes on past n. An
// off at or past the end (416) gives an empty body and no error.
func (s *Store) downloadRange(ctx context.Context, p string, off, n int64) (io.ReadCloser, string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.base+api.RouteCont+"/"+api.EscapePath(strings.TrimLeft(p, "/")), nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("User-Agent", s.userAgent)
	// Without this Go asks for gzip whenever no Range is sent. A gzipping
	// proxy then makes the ETag weak and the length unknown, so a later
	// Range reopen, which is never gzipped, would not match the first
	// version. Byte offsets also only make sense in the identity encoding.
	req.Header.Set("Accept-Encoding", "identity")
	switch {
	case n > 0:
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+n-1))
	case off > 0:
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", off))
	}
	res, err := s.hc.Do(req)
	if err != nil {
		return nil, "", 0, redactQuery(err)
	}
	etag := normalizeETag(res.Header.Get("ETag"))

	switch res.StatusCode {
	case http.StatusPartialContent:
		start, size, err := parseContentRange(res.Header.Get("Content-Range"))
		if err != nil || start != off {
			_ = res.Body.Close()
			return nil, "", 0, fmt.Errorf("unexpected Content-Range %q for offset %d", res.Header.Get("Content-Range"), off)
		}
		return res.Body, etag, size, nil
	case http.StatusOK:
		if off > 0 {
			if _, err := io.CopyN(io.Discard, res.Body, off); err != nil && err != io.EOF { //nolint:errorlint // a wrapped EOF is a failure
				_ = res.Body.Close()
				return nil, "", 0, err
			}
		}
		return res.Body, etag, res.ContentLength, nil
	case http.StatusRequestedRangeNotSatisfiable:
		_ = res.Body.Close()
		_, size, err := parseContentRange(res.Header.Get("Content-Range"))
		if err != nil || size < 0 {
			// 416 alone proves the file ends at or before off; reporting off
			// keeps the stream recognizable as being at the end.
			size = off
		}
		return http.NoBody, etag, size, nil
	default:
		// After a redirect res.Request is the last request sent, not req.
		return nil, "", 0, decodeError(res, res.Request != req)
	}
}

// redactQuery removes the query from the URL that an http.Client error
// quotes. After a redirect to R2 it is a presigned URL, whose query grants
// access to the file.
func redactQuery(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	bare, _, _ := strings.Cut(ue.URL, "?")
	return &url.Error{Op: ue.Op, URL: bare, Err: ue.Err}
}

// parseContentRange parses "bytes a-b/size" and "bytes */size". The start
// is -1 for the latter; the size is -1 when it is "*".
func parseContentRange(h string) (start, size int64, err error) {
	spec, ok := strings.CutPrefix(h, "bytes ")
	if !ok {
		return 0, 0, fmt.Errorf("bad Content-Range %q", h)
	}
	rng, total, ok := strings.Cut(spec, "/")
	if !ok {
		return 0, 0, fmt.Errorf("bad Content-Range %q", h)
	}
	size = -1
	if total != "*" {
		if size, err = strconv.ParseInt(total, 10, 64); err != nil {
			return 0, 0, fmt.Errorf("bad Content-Range %q", h)
		}
	}
	if rng == "*" {
		return -1, size, nil
	}
	a, _, ok := strings.Cut(rng, "-")
	if !ok {
		return 0, 0, fmt.Errorf("bad Content-Range %q", h)
	}
	if start, err = strconv.ParseInt(a, 10, 64); err != nil {
		return 0, 0, fmt.Errorf("bad Content-Range %q", h)
	}
	return start, size, nil
}

// decodeError turns a non-2xx response into an *api.Error the way vela/client
// does, so mapErr treats both alike. It closes the body.
//
// redirected tells that res did not come from the content route itself. An
// error without a Vela body then comes from the storage behind Vela: it is
// a delivery failure, not an answer about the file or the API key.
func decodeError(res *http.Response, redirected bool) error {
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var er api.ErrorResponse
	ae := &api.Error{}
	if json.Unmarshal(b, &er) == nil && er.Error != nil && er.Error.Code != "" {
		ae = er.Error
	} else {
		ae.Code = codeForStatus(res.StatusCode)
		if redirected {
			ae.Code = api.CodeUnavailable
		}
		ae.Message = res.Status
	}
	ae.HTTPStatus = res.StatusCode
	return ae
}

// codeForStatus picks an error code for a response without a Vela error
// body, for example one produced by a proxy.
func codeForStatus(status int) api.ErrorCode {
	switch status {
	case http.StatusUnauthorized:
		return api.CodeUnauthorized
	case http.StatusForbidden:
		return api.CodeForbidden
	case http.StatusNotFound:
		return api.CodeNotFound
	case http.StatusTooManyRequests:
		return api.CodeRateLimited
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return api.CodeUnavailable
	default:
		return api.CodeInternal
	}
}

// normalizeETag turns Vela's strong content ETag, "sha256:<hex>" in quotes,
// into the unquoted form used by store.Entry.Digest, so a stream can be
// compared with a cached copy of the same content. Any other ETag, weak ones
// included, is returned unchanged.
func normalizeETag(etag string) string {
	inner, ok := strings.CutPrefix(etag, `"sha256:`)
	if !ok {
		return etag
	}
	hex, ok := strings.CutSuffix(inner, `"`)
	if !ok || !isSHA256Hex(hex) {
		return etag
	}
	return "sha256:" + hex
}

// isSHA256Hex reports whether s is a SHA-256 digest in lowercase hex, the
// form Vela uses.
func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
