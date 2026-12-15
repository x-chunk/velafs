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
		{Content{SHA256: "a", Size: 1}, Content{SHA256: "a", Size: 2}, true},
		{Content{SHA256: "a", Size: 1}, Content{SHA256: "b", Size: 1}, false},
		{Content{Size: 3}, Content{SHA256: "a", Size: 3}, true},
		{Content{Size: 3}, Content{Size: 4}, false},
	}
	for _, tt := range tests {
		if got := tt.a.SameVersion(tt.b); got != tt.want {
			t.Errorf("%+v.SameVersion(%+v) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestSameVersionWithoutDigest(t *testing.T) {
	// Behind nginx there is no digest; a same-size change must still be
	// detected through the revision, and unknown sizes prove nothing.
	tests := []struct {
		a, b Content
		want bool
	}{
		{Content{Size: 3, Revision: 1}, Content{Size: 3, Revision: 2}, false},
		{Content{Size: 3, Revision: 2}, Content{Size: 3, Revision: 2}, true},
		{Content{Size: -1}, Content{Size: -1}, false},
	}
	for _, tt := range tests {
		if got := tt.a.SameVersion(tt.b); got != tt.want {
			t.Errorf("%+v.SameVersion(%+v) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}
