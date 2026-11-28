package dockeredit

import (
	"strings"
	"testing"
)

var testRegistries = []string{"docker.io", "ghcr.io", "lscr.io", "quay.io"}

func TestNormalizePullRef(t *testing.T) {
	d64 := "sha256:" + strings.Repeat("a", 64)
	tests := []struct {
		name, ref string
		canonical string
		fromImage string
		dockerTag string
		pinned    bool
		violation string
	}{
		{"hub official", "nginx:1.27", "docker.io/library/nginx:1.27", "docker.io/library/nginx", "1.27", false, ""},
		{"hub user", "linuxserver/jellyfin:10.10.3", "docker.io/linuxserver/jellyfin:10.10.3", "docker.io/linuxserver/jellyfin", "10.10.3", false, ""},
		{"index alias digest", "Index.Docker.io/library/redis@" + d64, "docker.io/library/redis@" + d64, "docker.io/library/redis", d64, true, ""},
		{"ghcr unchanged", "ghcr.io/home-assistant/home-assistant:stable", "ghcr.io/home-assistant/home-assistant:stable", "ghcr.io/home-assistant/home-assistant", "stable", false, ""},
		{"explicit latest", "nginx:latest", "docker.io/library/nginx:latest", "docker.io/library/nginx", "latest", false, ""},
		// P-N5
		{"P-N5 index", "index.docker.io/redis:7", "docker.io/library/redis:7", "docker.io/library/redis", "7", false, ""},
		{"P-N5 short", "redis:7", "docker.io/library/redis:7", "docker.io/library/redis", "7", false, ""},
		{"P-N5 docker.io", "docker.io/redis:7", "docker.io/library/redis:7", "docker.io/library/redis", "7", false, ""},
		// P-N6
		{"P-N6 tag and digest", "nginx:1.27@" + d64, "docker.io/library/nginx:1.27@" + d64, "docker.io/library/nginx", d64, true, ""},
		// P-N1
		{"P-N1 no tag", "nginx", "", "", "", false, CodeRefTagRequired},
		{"P-N1 ghcr no tag", "ghcr.io/a/b", "", "", "", false, CodeRefTagRequired},
		// P-N2
		{"P-N2 foreign", "registry.example.com/a:1", "", "", "", false, CodeRegistryNotAllowed},
		{"P-N2 port", "ghcr.io:443/a:1", "", "", "", false, CodeRegistryNotAllowed},
		{"P-N2 port no tag", "registry.example.com:5000/app", "", "", "", false, CodeRegistryNotAllowed},
		{"P-N2 localhost", "localhost/a:1", "", "", "", false, CodeRegistryNotAllowed},
		{"P-N2 ip", "10.0.0.5/a:1", "", "", "", false, CodeRegistryNotAllowed},
		// P-N2a (IP-3, IP-13)
		{"P-N2a upper host", "Foo/app:1", "", "", "", false, CodeRefInvalid},
		{"P-N2a NAS", "NAS/app:1", "", "", "", false, CodeRefInvalid},
		{"P-N2a ipv6", "[::1]/a:1", "", "", "", false, CodeRefInvalid},
		// P-N4
		{"P-N4 image id", "sha256:" + strings.Repeat("f", 64), "", "", "", false, CodeRefInvalid},
		{"P-N4 upper", "NGINX:1", "", "", "", false, CodeRefInvalid},
		{"P-N4 trailing space", "nginx:1 ", "", "", "", false, CodeRefInvalid},
		{"P-N4 tag dash", "nginx:-x", "", "", "", false, CodeRefInvalid},
		{"P-N4 256 bytes", "a/" + strings.Repeat("b", 250) + ":1234", "", "", "", false, CodeRefInvalid},
		{"empty", "", "", "", "", false, CodeRefInvalid},
		// P-N3a (IP-4)
		{"query", "nginx:1?x=1", "", "", "", false, CodeRefInvalid},
		{"amp", "nginx:1&fromSrc=-", "", "", "", false, CodeRefInvalid},
		{"hash", "nginx:1#x", "", "", "", false, CodeRefInvalid},
		{"percent", "nginx%2fx:1", "", "", "", false, CodeRefInvalid},
		{"encoded dots", "%2e%2e/nginx:1", "", "", "", false, CodeRefInvalid},
		{"dotdot path", "ghcr.io/../a:1", "", "", "", false, CodeRefInvalid},
		{"dotdot tag", "nginx:1..2", "", "", "", false, CodeRefInvalid},
		{"upper tag", "nginx:V1", "", "", "", false, CodeRefInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, vs := NormalizePullRef(tc.ref, testRegistries)
			if tc.violation != "" {
				if len(vs) != 1 || vs[0].Code != tc.violation || vs[0].Path != PullRefPath {
					t.Fatalf("NormalizePullRef(%q) violations = %v, want %s", tc.ref, vs, tc.violation)
				}
				if got != (PullRef{}) {
					t.Errorf("NormalizePullRef(%q) = %+v on violation, want zero", tc.ref, got)
				}
				return
			}
			if len(vs) != 0 {
				t.Fatalf("NormalizePullRef(%q) violations = %v", tc.ref, vs)
			}
			if got.Canonical != tc.canonical || got.FromImage != tc.fromImage || got.DockerTag != tc.dockerTag || got.PinnedByDigest != tc.pinned {
				t.Errorf("NormalizePullRef(%q) = %+v, want canonical %q fromImage %q tag %q pinned %v",
					tc.ref, got, tc.canonical, tc.fromImage, tc.dockerTag, tc.pinned)
			}
		})
	}
}

func TestNormalizePullRefNoRegistries(t *testing.T) {
	for _, regs := range [][]string{nil, {}} {
		if _, vs := NormalizePullRef("nginx:1", regs); len(vs) != 1 || vs[0].Code != CodeRegistryNotAllowed {
			t.Errorf("NormalizePullRef with registries %v = %v, want registry_not_allowed", regs, vs)
		}
	}
}

func TestSanitizeRef(t *testing.T) {
	if got := SanitizeRef("Foo/a b:1\n"); got != "?oo/a?b:1?" {
		t.Errorf("SanitizeRef = %q", got)
	}
	if got := SanitizeRef(strings.Repeat("a", 300)); len(got) != 255 {
		t.Errorf("SanitizeRef length = %d, want 255", len(got))
	}
}

// pullRefByHand is an independent implementation of §4.1 on top of the
// hand-written grammar check refByHand. It only exists for FuzzPullRef.
func pullRefByHand(ref string, registries []string) (canonical, code string) {
	if !refByHand(ref) {
		return "", CodeRefInvalid
	}
	if id, ok := strings.CutPrefix(ref, "sha256:"); ok && len(id) == 64 && allOf(id, isLowerHex) {
		return "", CodeRefInvalid // a plain image ID is no pull reference
	}
	name, digest := ref, ""
	if i := strings.IndexByte(ref, '@'); i >= 0 {
		name, digest = ref[:i], ref[i+1:]
	}
	tag := ""
	slash := strings.LastIndexByte(name, '/')
	if i := strings.LastIndexByte(name, ':'); i > slash {
		name, tag = name[:i], name[i+1:]
	}
	parts := strings.Split(name, "/")
	domain := "docker.io"
	if len(parts) > 1 {
		f := parts[0]
		isDomain := f == "localhost"
		for j := 0; j < len(f); j++ {
			if f[j] == '.' || f[j] == ':' {
				isDomain = true
			}
		}
		if isDomain {
			domain, parts = strings.ToLower(f), parts[1:]
		} else {
			for j := 0; j < len(f); j++ {
				if f[j] >= 'A' && f[j] <= 'Z' {
					return "", CodeRefInvalid
				}
			}
		}
	}
	for j := 0; j < len(domain); j++ {
		if domain[j] == ':' {
			return "", CodeRegistryNotAllowed
		}
	}
	if domain == "index.docker.io" {
		domain = "docker.io"
	}
	if domain == "docker.io" && len(parts) == 1 {
		parts = append([]string{"library"}, parts...)
	}
	if tag == "" && digest == "" {
		return "", CodeRefTagRequired
	}
	canonical = domain + "/" + strings.Join(parts, "/")
	if tag != "" {
		canonical += ":" + tag
	}
	if digest != "" {
		canonical += "@" + digest
	}
	for j := 0; j < len(canonical); j++ {
		c := canonical[j]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '/' || c == ':' || c == '@' || c == '-'
		if !ok || (c == '.' && j+1 < len(canonical) && canonical[j+1] == '.') {
			return "", CodeRefInvalid
		}
	}
	allowed := false
	for _, r := range registries {
		allowed = allowed || r == domain
	}
	if !allowed {
		return "", CodeRegistryNotAllowed
	}
	return canonical, ""
}

// FuzzPullRef compares NormalizePullRef with the hand-written reference and
// checks the IP-3 invariant: for every accepted input the domain of the
// re-parsed canonical form is in registries, the result is idempotent, and
// every Docker parameter uses only [a-z0-9._/:@-] without "..".
func FuzzPullRef(f *testing.F) {
	d64 := "sha256:" + strings.Repeat("a", 64)
	for _, s := range []string{
		"nginx:1.27", "linuxserver/jellyfin:10.10.3", "Index.Docker.io/library/redis@" + d64, "nginx:1@" + d64,
		"ghcr.io/a/b", "Foo/app:1", "[::1]/a:1", "localhost/a:1", "10.0.0.5/a:1", "ghcr.io:443/a:1",
		"nginx:1..2", "a__b/c:x", "docker.io/library/nginx:latest", "INDEX.DOCKER.IO/x:1", "docker.io/x/y/z:1",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, ref string) {
		got, vs := NormalizePullRef(ref, testRegistries)
		wantCanonical, wantCode := pullRefByHand(ref, testRegistries)
		gotCode := ""
		if len(vs) > 0 {
			gotCode = vs[0].Code
		}
		if gotCode != wantCode || got.Canonical != wantCanonical {
			t.Fatalf("NormalizePullRef(%q) = %q/%q, reference = %q/%q", ref, got.Canonical, gotCode, wantCanonical, wantCode)
		}
		if gotCode != "" {
			return
		}
		again, code := ParsePullRef(got.Canonical)
		if code != "" || again != got {
			t.Fatalf("re-parse of %q = %+v (%s), want %+v", got.Canonical, again, code, got)
		}
		inPolicy := false
		for _, r := range testRegistries {
			inPolicy = inPolicy || r == again.Domain
		}
		if !inPolicy {
			t.Fatalf("domain %q of %q not in registries", again.Domain, got.Canonical)
		}
		if twice, vs := NormalizePullRef(got.Canonical, testRegistries); len(vs) != 0 || twice != got {
			t.Fatalf("NormalizePullRef not idempotent for %q: %+v %v", got.Canonical, twice, vs)
		}
		for _, v := range []string{got.Canonical, got.FromImage, got.DockerTag} {
			if !SafeDockerParam(v) || v == "" {
				t.Fatalf("unsafe docker parameter %q from %q", v, ref)
			}
		}
		if strings.ContainsAny(got.FromImage[strings.LastIndexByte(got.FromImage, '/'):], ":@") {
			t.Fatalf("fromImage %q carries a tag or digest", got.FromImage)
		}
	})
}
