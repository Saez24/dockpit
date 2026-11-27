package dockeredit

import (
	"strings"
	"testing"
)

// imageRefCases is the fixed list derived from distribution/reference tests.
var imageRefCases = []struct {
	ref string
	ok  bool
}{
	{"nginx", true},
	{"nginx:1.27-alpine", true},
	{"library/nginx", true},
	{"docker.io/library/nginx:latest", true},
	{"localhost:5000/foo/bar:tag", true},
	{"ghcr.io/home-assistant/home-assistant:stable", true},
	{"foo_bar.com:8080", true},
	{"foo/foo_bar.com:8080", true},
	{"a__b", true},
	{"a---b", true},
	{"jellyfin/jellyfin@sha256:" + strings.Repeat("a", 64), true},
	{"jellyfin/jellyfin:10.10@sha256:" + strings.Repeat("0", 64), true},
	{"sha256:" + strings.Repeat("f", 64), true},
	{"", false},
	{"Nginx", false},
	{"nginx:", false},
	{":tag", false},
	{"a___b", false},
	{"a_-b", false},
	{"-nginx", false},
	{"nginx/", false},
	{"/nginx", false},
	{"nginx:-tag", false},
	{"nginx:" + strings.Repeat("t", 129), false},
	{"nginx@sha256:abc", false},
	{"nginx@sha512:" + strings.Repeat("a", 64), false},
	{"-host.com/foo", false},
	{"host.com:port/foo", false},
	{"foo bar", false},
	{"nginx;rm -rf /", false},
	{strings.Repeat("a", 256), false},
}

func TestValidImageRef(t *testing.T) {
	for _, tc := range imageRefCases {
		if got := ValidImageRef(tc.ref); got != tc.ok {
			t.Errorf("ValidImageRef(%q) = %v, want %v", tc.ref, got, tc.ok)
		}
		if got := refByHand(tc.ref); got != tc.ok {
			t.Errorf("refByHand(%q) = %v, want %v", tc.ref, got, tc.ok)
		}
	}
}

func FuzzImageRef(f *testing.F) {
	for _, tc := range imageRefCases {
		f.Add(tc.ref)
	}
	f.Fuzz(func(t *testing.T, ref string) {
		if a, b := ValidImageRef(ref), refByHand(ref); a != b {
			t.Fatalf("ValidImageRef(%q) = %v, reference parser = %v", ref, a, b)
		}
	})
}
