package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"
)

// fakeServer scripts Unmount results and lets tests end Wait.
type fakeServer struct {
	unmount  func(call int) error
	calls    int
	unmounts chan struct{}
	done     chan struct{}
}

func newFakeServer(unmount func(call int) error) *fakeServer {
	return &fakeServer{unmount: unmount, unmounts: make(chan struct{}, 10), done: make(chan struct{})}
}

func (f *fakeServer) Unmount() error {
	f.calls++
	err := f.unmount(f.calls)
	if err == nil {
		close(f.done)
	}
	f.unmounts <- struct{}{}
	return err
}

func (f *fakeServer) Wait() { <-f.done }

// serveAsync runs serve and returns its result channel.
func serveAsync(sig <-chan os.Signal, srv *fakeServer) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- serve(sig, srv, "/mnt", io.Discard) }()
	return ch
}

func waitErr(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("serve did not return")
		return nil
	}
}

func TestServeExternalUnmount(t *testing.T) {
	srv := newFakeServer(func(int) error { return nil })
	ch := serveAsync(make(chan os.Signal), srv)
	close(srv.done)
	if err := waitErr(t, ch); err != nil {
		t.Fatalf("serve = %v, want nil", err)
	}
}

func TestServeKeepsServingWhenBusy(t *testing.T) {
	// Exiting after a failed unmount would leave a dead mount behind.
	srv := newFakeServer(func(call int) error {
		if call == 1 {
			return syscall.EBUSY
		}
		return nil
	})
	sig := make(chan os.Signal, 1)
	ch := serveAsync(sig, srv)

	sig <- syscall.SIGINT
	<-srv.unmounts
	select {
	case err := <-ch:
		t.Fatalf("serve returned %v after a busy unmount, want it to keep serving", err)
	case <-time.After(50 * time.Millisecond):
	}

	sig <- syscall.SIGINT
	if err := waitErr(t, ch); err != nil {
		t.Fatalf("serve = %v after the second unmount succeeded, want nil", err)
	}
}

func TestServeSecondSignalForcesExit(t *testing.T) {
	// An unmount that hangs (requests stuck on a stalled server) must not
	// make the process unkillable by Ctrl+C.
	block := make(chan struct{})
	defer close(block)
	srv := newFakeServer(func(int) error { <-block; return nil })
	sig := make(chan os.Signal, 2)
	ch := serveAsync(sig, srv)

	sig <- syscall.SIGINT
	time.Sleep(20 * time.Millisecond)
	sig <- syscall.SIGINT
	if err := waitErr(t, ch); !errors.Is(err, errForcedExit) {
		t.Fatalf("serve = %v, want errForcedExit", err)
	}
}

func TestHTTPClientHasTimeouts(t *testing.T) {
	tr, ok := newHTTPClient().Transport.(*http.Transport)
	if !ok {
		t.Fatal("transport is not an *http.Transport")
	}
	if tr.TLSHandshakeTimeout <= 0 || tr.ResponseHeaderTimeout <= 0 || tr.DialContext == nil {
		t.Fatalf("transport lacks timeouts: tls %v, header %v", tr.TLSHandshakeTimeout, tr.ResponseHeaderTimeout)
	}
}
