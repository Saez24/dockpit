package updatecheck

import (
	"reflect"
	"testing"
	"time"
)

// CU-T-1: the status rules of spec §5.3 in their order.
func TestStatusRules(t *testing.T) {
	now := time.Now()
	entry := func(digest, code string) *cacheEntry {
		e := &cacheEntry{Canonical: nginx, RemoteDigest: digest, Code: code, AttemptedAt: now}
		if digest != "" {
			e.CheckedAt = now
		}
		return e
	}
	stale := entry(digestOld, "")
	stale.CheckedAt = now.Add(-8 * 24 * time.Hour)
	rd := func(repo string, digests ...string) []string {
		var out []string
		for _, d := range digests {
			out = append(out, repo+"@"+d)
		}
		return out
	}
	registries := []string{"docker.io"}
	proof := map[string]originEntry{nginx: {Source: OriginPulled}}
	tests := []struct {
		name         string
		ref          string
		unmanaged    bool
		disabled     bool
		tag          string
		rdC, rdT     []string
		noProof      bool
		cached       *cacheEntry
		status, code string
		hints        []string
	}{
		{name: "rule 1 wins over pinned", ref: "nginx@" + digestOld, unmanaged: true, status: StatusUnmanagedCompose},
		{name: "rule 2 local id", ref: imgOld, status: StatusLocal},
		{name: "rule 2 pinned", ref: "nginx@" + digestOld, disabled: true, status: StatusPinned},
		{name: "rule 2 tag and digest", ref: "nginx:1@" + digestOld, status: StatusPinned, hints: []string{HintTagIgnored}},
		{name: "rule 2 not allowed", ref: "quay.io/a/b:1", status: StatusNotAllowed},
		{name: "rule 2 unsupported", ref: "nginx:Latest", status: StatusUnsupportedRef},
		{name: "rule 3 off", disabled: true, rdC: rd("nginx", digestOld), status: StatusUnknown},
		{name: "rule 4 no digests", tag: imgOld, status: StatusLocal},
		{name: "rule 4 other repo only", tag: imgOld, rdC: rd("ghcr.io/a/nginx", digestOld), status: StatusLocal},
		{name: "rule 4 before 7", tag: imgNew, status: StatusLocal},
		{name: "rule 4 tag missing", tag: "", status: StatusLocal},
		{name: "rule 5 before 7", rdC: rd("nginx", digestOld), noProof: true, cached: entry(digestNew, ""),
			status: StatusUnknown, code: CodeOriginUnconfirmed},
		{name: "rule 6", rdC: rd("nginx", digestOld), cached: entry("", CodeTimeout), status: StatusError, code: CodeTimeout},
		{name: "rule 7", rdC: rd("nginx", digestOld), status: StatusUnknown},
		{name: "rule 8 second entry", rdC: rd("nginx", digestOld, digestNew), cached: entry(digestNew, ""), status: StatusCurrent},
		{name: "rule 8 long hub spelling", rdC: rd("index.docker.io/library/nginx", digestOld), cached: entry(digestOld, ""),
			status: StatusCurrent},
		{name: "rule 8 keeps D after error", rdC: rd("nginx", digestOld), cached: entry(digestOld, CodeTimeout), status: StatusCurrent},
		{name: "rule 8 tag moved", tag: imgNew, rdC: rd("nginx", digestOld), cached: entry(digestOld, ""),
			status: StatusCurrent, hints: []string{HintTagMoved}},
		{name: "rule 9", rdC: rd("nginx", digestOld), cached: entry(digestNew, ""), status: StatusUpdateAvailable},
		{name: "rule 9 digests of T only", tag: imgNew, rdT: rd("nginx", digestNew), cached: entry(digestNew, ""),
			status: StatusUpdateAvailable, hints: []string{HintTagMoved}},
		{name: "stale digest", rdC: rd("nginx", digestOld), cached: stale, status: StatusError, code: CodeCheckFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Service{}
			if tt.disabled {
				s.reason = ReasonNotConfigured
			}
			if tt.ref == "" {
				tt.ref = "nginx"
				if tt.tag == "" && tt.name != "rule 4 tag missing" {
					tt.tag = imgOld
				}
			}
			o := observed{unmanaged: tt.unmanaged, ref: classifyRef(tt.ref, registries), imageID: imgOld, tagID: tt.tag}
			o.digestsC, o.digestsT = repoDigests(tt.rdC, o.ref.repo), repoDigests(tt.rdT, o.ref.repo)
			origins := proof
			if tt.noProof {
				origins = nil
			}
			got := s.status(o, origins, tt.cached, now)
			if tt.hints == nil {
				tt.hints = []string{}
			}
			if got.Status != tt.status || got.Code != tt.code || !reflect.DeepEqual(got.Hints, tt.hints) {
				t.Errorf("status = %q %q %v, want %q %q %v", got.Status, got.Code, got.Hints, tt.status, tt.code, tt.hints)
			}
		})
	}
}

// CU-T-2: normalisation of Config.Image (spec §5.2).
func TestClassifyRef(t *testing.T) {
	registries := []string{"docker.io", "ghcr.io"}
	tests := []struct{ in, canonical, status string }{
		{"nginx", nginx, ""},
		{"redis:7", "docker.io/library/redis:7", ""},
		{"index.docker.io/library/nginx:latest", nginx, ""},
		{"ghcr.io/a/b", "ghcr.io/a/b:latest", ""},
		{"a@" + digestOld, "", StatusPinned},
		{"a:1@" + digestOld, "", StatusPinned},
		{imgOld, "", StatusLocal},
		{"quay.io/a/b:1", "", StatusNotAllowed},
		{"localhost:5000/a", "", StatusNotAllowed},
		{"ghcr.io:443/a/b:1", "", StatusNotAllowed},
		{"nginx:Alpine", "", StatusUnsupportedRef},
		{"Foo/bar:1", "", StatusUnsupportedRef},
		{"", "", StatusUnsupportedRef},
	}
	for _, tt := range tests {
		got := classifyRef(tt.in, registries)
		if got.canonical != tt.canonical || got.status != tt.status {
			t.Errorf("classifyRef(%q) = %q %q, want %q %q", tt.in, got.canonical, got.status, tt.canonical, tt.status)
		}
	}
}

func FuzzClassifyRef(f *testing.F) {
	for _, s := range []string{"nginx", "a:1@" + digestOld, imgOld, "localhost:5000/a", "a/..:1", "A/b"} {
		f.Add(s)
	}
	registries := []string{"docker.io"}
	f.Fuzz(func(t *testing.T, in string) {
		r := classifyRef(in, registries)
		if (r.status == "") != (r.canonical != "") {
			t.Fatalf("classifyRef(%q) = %+v", in, r)
		}
		if r.canonical == "" {
			return
		}
		again := classifyRef(r.canonical, registries)
		if again.canonical != r.canonical || r.domain != "docker.io" {
			t.Fatalf("classifyRef(%q) not stable: %+v then %+v", in, r, again)
		}
	})
}
