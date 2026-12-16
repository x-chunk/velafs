package store

import "testing"

func TestJoin(t *testing.T) {
	if got := Join("", "a"); got != "a" {
		t.Errorf(`Join("", "a") = %q, want "a"`, got)
	}
	if got := Join("a", "b"); got != "a/b" {
		t.Errorf(`Join("a", "b") = %q, want "a/b"`, got)
	}
}

func TestSameVersion(t *testing.T) {
	tests := []struct {
		a, b Content
		want bool
	}{
		{Content{Version: "a", Size: 1}, Content{Version: "a", Size: 1}, true},
		{Content{Version: "a"}, Content{Version: "b"}, false},
		// Unknown versions never match, so a reopen fails safe instead of
		// possibly splicing two versions.
		{Content{Size: 3}, Content{Size: 3}, false},
		{Content{Version: "a"}, Content{}, false},
	}
	for _, tt := range tests {
		if got := tt.a.SameVersion(tt.b); got != tt.want {
			t.Errorf("%+v.SameVersion(%+v) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}
