package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

// errForcedExit reports a second signal that arrived while an unmount was
// still in progress.
var errForcedExit = errors.New("forced exit while unmounting")

// mountedServer is the part of *fuse.Server that serve needs.
type mountedServer interface {
	Unmount() error
	Wait()
}

// serve blocks until the filesystem is unmounted.
//
// Each signal on sig starts an unmount. If it fails, typically with EBUSY
// because a shell or an open file is inside the mount, serve prints a hint
// to stderr and keeps serving: exiting would leave a dead mount that answers
// every call with "Transport endpoint is not connected". A signal that
// arrives while an unmount is still running returns errForcedExit, so a
// stalled server can never make the process immune to Ctrl+C. An unmount
// from outside, such as fusermount3 -u, returns nil.
func serve(sig <-chan os.Signal, srv mountedServer, dir string, stderr io.Writer) error {
	done := make(chan struct{})
	go func() {
		srv.Wait()
		close(done)
	}()

	var unmounting chan error // non-nil while an unmount runs
	for {
		select {
		case <-done:
			return nil
		case err := <-unmounting:
			unmounting = nil
			if err != nil {
				fmt.Fprintf(stderr, "velafs: unmount %s: %v; still serving. Close what uses it and press Ctrl+C again, or run fusermount3 -u -z %s\n", dir, err, dir)
				continue
			}
			<-done
			return nil
		case <-sig:
			if unmounting != nil {
				return fmt.Errorf("%w: the mount may be left behind; run fusermount3 -u -z %s", errForcedExit, dir)
			}
			unmounting = make(chan error, 1)
			go func(c chan<- error) { c <- srv.Unmount() }(unmounting)
		}
	}
}

// newHTTPClient returns the HTTP client for the Vela API. Without these
// timeouts a server that accepts connections but stops answering would
// block filesystem calls forever. There is no overall timeout: a content
// download legitimately streams for as long as the file takes.
func newHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: tr}
}
