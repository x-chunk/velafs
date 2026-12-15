package main

import (
	"io"
	"strings"
	"testing"
)

// execMount executes "velafs mount" with args and returns its error.
func execMount(t *testing.T, args ...string) error {
	t.Helper()
	cmd := newRootCmd()
	cmd.SetArgs(append([]string{"mount"}, args...))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd.Execute()
}

func TestMountRequiresURL(t *testing.T) {
	t.Setenv("VELA_URL", "")
	t.Setenv("VELA_KEY", "k")
	err := execMount(t, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "--url or VELA_URL is required") {
		t.Fatalf("error = %v, want missing URL", err)
	}
}

func TestMountRequiresKey(t *testing.T) {
	t.Setenv("VELA_URL", "http://127.0.0.1:1")
	t.Setenv("VELA_KEY", "")
	err := execMount(t, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "VELA_KEY is required") {
		t.Fatalf("error = %v, want missing key", err)
	}
}

func TestMountRequiresMountpoint(t *testing.T) {
	if err := execMount(t); err == nil {
		t.Fatal("mount without a mountpoint succeeded")
	}
}
