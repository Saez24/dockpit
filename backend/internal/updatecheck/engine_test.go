package updatecheck

import (
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/registryauth"
)

// CU-T-4: the distribution call and its bounds (CU-2, CU-4).
func TestHTTPEngine(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var status int
	var body, gotPath string
	var gotAuth bool
	var gotHeader string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		gotHeader = r.Header.Get("X-Registry-Auth")
		gotAuth = gotHeader != ""
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	e := NewHTTPEngine(sock)

	ok := `{"Descriptor":{"digest":"` + digestNew + `"},"Platforms":[]}`
	for name, tt := range map[string]struct {
		status int
		body   string
		digest string
	}{
		"ok":        {200, ok, digestNew},
		"empty":     {200, "", ""},
		"too large": {200, ok + strings.Repeat(" ", maxDistribution), ""},
		"bad":       {200, `{"Descriptor":{"digest":"sha256:XY"}}`, ""},
		"redirect":  {302, "", ""},
	} {
		status, body = tt.status, tt.body
		got, err := e.DistributionInspect(t.Context(), nginx, registryauth.Secret{})
		if got != tt.digest || (err == nil) != (tt.digest != "") {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if gotPath != "/v1.44/distribution/docker.io%2Flibrary%2Fnginx:latest/json" || gotAuth {
		t.Errorf("path %q, auth %t", gotPath, gotAuth)
	}
	status, body = 401, `{"message":"unauthorized"}`
	var he *HTTPError
	if _, err := e.DistributionInspect(t.Context(), nginx, registryauth.Secret{}); !errors.As(err, &he) || he.Status != 401 || he.Message != "unauthorized" {
		t.Errorf("401: %v", err)
	}
	if _, err := e.DistributionInspect(t.Context(), "a/../b", registryauth.Secret{}); err == nil {
		t.Error("unsafe name accepted")
	}

	// The credential goes with the distribution call only, unchanged.
	status, body = 200, ok
	if _, err := e.DistributionInspect(t.Context(), nginx, registryauth.NewSecret("aGVhZGVy")); err != nil || gotHeader != "aGVhZGVy" {
		t.Errorf("header %q, %v", gotHeader, err)
	}

	status, body = 200, `{"RegistryConfig":{"Mirrors":["https://m/"],"InsecureRegistryCIDRs":["127.0.0.0/8"],"IndexConfigs":{"docker.io":{"Secure":true}}}}`
	cfg, err := e.RegistryInfo(t.Context())
	if gotHeader != "" {
		t.Errorf("/info with a credential")
	}
	if err != nil || len(cfg.Mirrors) != 1 || len(cfg.InsecureRegistryCIDRs) != 1 || !cfg.IndexConfigs["docker.io"].Secure {
		t.Errorf("info = %+v, %v", cfg, err)
	}
	body = `{}`
	if _, err := e.RegistryInfo(t.Context()); err == nil {
		t.Error("info without RegistryConfig accepted")
	}
}

// CU-T-21 (CU-13).
func TestInsecureRegistry(t *testing.T) {
	cfg := func(mirrors ...string) RegistryConfig {
		c := RegistryConfig{Mirrors: mirrors, InsecureRegistryCIDRs: []string{"127.0.0.0/8", "10.0.0.0/8"}}
		c.IndexConfigs = map[string]struct {
			Secure bool `json:"Secure"`
		}{"docker.io": {Secure: true}, "unsafe.lan:5000": {}, "plain.example.com": {}}
		return c
	}
	for mirror, want := range map[string]bool{
		"https://mirror.example.com/": false, "https://192.0.2.1/": false,
		"http://mirror.example.com/": true, "https://unsafe.lan:5000/": true, "https://localhost/": true,
		"https://LOCALHOST.:5000": true, "https://10.1.2.3:5000/": true, "https://[::1]/": true,
		"https://[::ffff:10.0.0.1]/": true, "mirror.example.com": true, "": true,
	} {
		if got := insecureRegistry(cfg(mirror), "docker.io"); got != want {
			t.Errorf("mirror %q insecure = %t, want %t", mirror, got, want)
		}
		if insecureRegistry(cfg(mirror), "ghcr.io") {
			t.Errorf("mirror %q affects ghcr.io", mirror)
		}
	}
	if !insecureRegistry(cfg(), "plain.example.com") {
		t.Error("insecure index config accepted")
	}
}

func FuzzParseDistribution(f *testing.F) {
	f.Add([]byte(`{"Descriptor":{"digest":"` + digestNew + `"}}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		d, err := parseDistribution(data)
		if (err == nil) != reDigest.MatchString(d) {
			t.Fatalf("parseDistribution = %q, %v", d, err)
		}
	})
}
