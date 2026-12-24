package main

import (
	"bytes"
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersionOf(t *testing.T) {
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"release", &debug.BuildInfo{Main: debug.Module{Version: "v0.1.0"}}, "v0.1.0"},
		{"go run or go test", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "dev"},
		{"no version", &debug.BuildInfo{}, "dev"},
		{"no build info", nil, "dev"},
	} {
		if got := versionOf(tc.info); got != tc.want {
			t.Errorf("%s: version = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestVersionCommandAndFlag(t *testing.T) {
	for _, arg := range []string{"version", "--version"} {
		cmd := newRootCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{arg})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("velafs %s: %v", arg, err)
		}
		if !strings.HasPrefix(out.String(), "velafs "+version()+" (go") {
			t.Errorf("velafs %s printed %q", arg, out.String())
		}
	}
}
