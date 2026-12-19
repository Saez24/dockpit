package updatecheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// start runs the runner for the test; it is stopped and waited for at the end.
func start(t *testing.T, v env) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	v.Start(ctx)
	t.Cleanup(func() { cancel(); v.Wait() })
	return cancel
}

// runNow requests a manual run and lets it finish (inside synctest).
func runNow(t *testing.T, v env) {
	t.Helper()
	if err := v.Check("admin"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Minute / 2)
	synctest.Wait()
}

// CU-T-3 (CU-3): without a positive proof of origin the registry is never
// asked.
func TestNoProofNoRegistryCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		e.add("built", "myapp", imgOld)
		e.add("rebuilt", "other:1", imgOld)
		e.images["docker.io/library/other:1"] = fakeImage{ID: imgNew} // classic store, rebuilt
		// containerd store: RepoDigests on a never pushed image.
		e.add("containerd", "secret-app", "sha256:"+hex64("3"), "secret-app@"+digestOld)
		e.add("compose", "nginx", imgNew, "nginx@"+digestOld)
		e.containers[3].labels = map[string]string{composeProjectLabel: "foreign"}
		e.add("swarm", "redis", "sha256:"+hex64("4"), "redis@"+digestOld)
		e.containers[4].labels = map[string]string{"com.docker.swarm.service.id": "x"}
		e.add("pinned", "alpine@"+digestOld, imgNew, "alpine@"+digestOld)
		e.add("foreignreg", "quay.io/a/b:1", "sha256:"+hex64("5"), "quay.io/a/b@"+digestOld)
		v := newEnv(t, e, defaultPolicy(), "")
		start(t, v)
		time.Sleep(48 * time.Hour)
		runNow(t, v)
		if got := e.asked(); len(got) != 0 {
			t.Errorf("registry asked for %v", got)
		}
		want := map[string][2]string{
			"built": {StatusLocal, ""}, "rebuilt": {StatusLocal, ""},
			"containerd": {StatusUnknown, CodeOriginUnconfirmed},
			"compose":    {StatusUnmanagedCompose, ""}, "swarm": {StatusUnmanagedCompose, ""},
			"pinned": {StatusPinned, ""}, "foreignreg": {StatusNotAllowed, ""},
		}
		for name, w := range want {
			if c := v.one(t, name); c.Status != w[0] || c.Code != w[1] {
				t.Errorf("%s = %q %q, want %q %q", name, c.Status, c.Code, w[0], w[1])
			}
		}
	})
}

func TestDockpitStackIsManaged(t *testing.T) {
	e := newFakeEngine()
	for _, name := range []string{"ours", "nolabel", "gone"} {
		e.add(name, "nginx", imgOld, "nginx@"+digestOld)
	}
	e.containers[0].labels = map[string]string{composeProjectLabel: "media", dockpitStackLabel: "media", composeServiceLabel: "web"}
	e.containers[1].labels = map[string]string{composeProjectLabel: "media"}
	e.containers[2].labels = map[string]string{composeProjectLabel: "old", dockpitStackLabel: "old"}
	v := newEnv(t, e, defaultPolicy(), "")
	v.Stacks = func() map[string]bool { return map[string]bool{"media": true} }
	if c := v.one(t, "ours"); c.Stack != "media" || c.Service != "web" || c.Code != CodeOriginUnconfirmed {
		t.Errorf("ours = %+v", c)
	}
	for _, n := range []string{"nolabel", "gone"} {
		if c := v.one(t, n); c.Status != StatusUnmanagedCompose || c.Stack != "" {
			t.Errorf("%s = %+v", n, c)
		}
	}
}

// proven returns a fake with one container per reference, each with a proof.
func proven(t *testing.T, refs ...string) env {
	t.Helper()
	e := newFakeEngine()
	for i, r := range refs {
		p, code := dockeredit.ParsePullRef(r)
		if code != "" {
			t.Fatal(code)
		}
		e.add(fmt.Sprintf("c%03d", i), r, fmt.Sprintf("sha256:%064x", i+1), p.FromImage+"@"+digestOld)
	}
	v := newEnv(t, e, defaultPolicy(), "")
	for _, r := range refs {
		v.RecordPull(r, "admin")
	}
	return v
}

// CU-T-4: failed queries keep the known digest, except image_not_found.
func TestQueryFailures(t *testing.T) {
	he := func(status int, msg string) func(context.Context, string) (string, error) {
		return func(context.Context, string) (string, error) { return "", &HTTPError{Status: status, Message: msg} }
	}
	tests := []struct {
		name   string
		answer func(context.Context, string) (string, error)
		config RegistryConfig
		code   string
		keeps  bool
	}{
		{name: "empty answer", answer: func(context.Context, string) (string, error) { return "", nil }, code: CodeCheckFailed, keeps: true},
		{name: "bad digest", answer: func(context.Context, string) (string, error) { return "sha256:x", nil }, code: CodeCheckFailed, keeps: true},
		{name: "401", answer: he(401, "x"), code: CodeImageNotFound},
		{name: "manifest unknown", answer: he(500, "manifest unknown"), code: CodeImageNotFound},
		{name: "429", answer: he(429, ""), code: CodeRegistryRateLimited, keeps: true},
		{name: "toomanyrequests", answer: he(500, "toomanyrequests: slow down"), code: CodeRegistryRateLimited, keeps: true},
		{name: "unreachable", answer: he(500, "dial tcp: i/o timeout"), code: CodeRegistryUnreachable, keeps: true},
		{name: "timeout", answer: func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, code: CodeTimeout, keeps: true},
		{name: "insecure", config: RegistryConfig{Mirrors: []string{"http://mirror"}}, code: CodeRegistryInsecure, keeps: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := proven(t, nginx)
				start(t, v)
				runNow(t, v)
				v.engine.mu.Lock()
				v.engine.answer, v.engine.config = tt.answer, tt.config
				v.engine.mu.Unlock()
				time.Sleep(2 * time.Hour)
				runNow(t, v)
				e := v.cache[nginx]
				if e.Code != tt.code || (e.RemoteDigest == digestNew) != tt.keeps {
					t.Errorf("entry = %+v, want code %q, digest kept %t", e, tt.code, tt.keeps)
				}
				c := v.one(t, "c000")
				if tt.keeps && c.Status != StatusUpdateAvailable {
					t.Errorf("status = %q, want update_available", c.Status)
				}
				if !tt.keeps && (c.Status != StatusError || c.Code != tt.code || c.RemoteDigest != "") {
					t.Errorf("container = %+v", c)
				}
				if ev := v.audit.last(OpCheckRun); ev.Errors != 1 || ev.Checked != 1 || len(ev.Refs) != 0 {
					t.Errorf("run audit = %+v", ev)
				}
			})
		})
	}
}

// CU-T-4: after a rate limit the registry is left out until the next
// scheduled run, also on request; other registries go on.
func TestRateLimitPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := proven(t, "docker.io/library/a:1", "docker.io/library/b:1", "ghcr.io/c/d:1")
		v.engine.answer = func(_ context.Context, ref string) (string, error) {
			if strings.HasPrefix(ref, "docker.io/") {
				return "", &HTTPError{Status: 429}
			}
			return digestNew, nil
		}
		start(t, v)
		runNow(t, v)
		want := []string{"docker.io/library/a:1", "ghcr.io/c/d:1"}
		if got := v.engine.asked(); !slices.Equal(got, want) {
			t.Fatalf("asked %v, want %v", got, want)
		}
		time.Sleep(2 * time.Hour) // the first scheduled run lies within
		synctest.Wait()
		// The scheduled run cleared the pause: b was never asked before.
		if got := v.engine.asked(); !slices.Contains(got[2:], "docker.io/library/b:1") {
			t.Errorf("after the scheduled run asked %v", got)
		}
		n := len(v.engine.asked())
		runNow(t, v)
		if got := v.engine.asked()[n:]; slices.ContainsFunc(got, func(r string) bool { return strings.HasPrefix(r, "docker.io/") }) {
			t.Errorf("paused registry asked on request: %v", got)
		}
	})
}

// CU-T-5: schedule and limits of CU-5.
func TestSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		e.add("a", "nginx", imgOld, "nginx@"+digestOld)
		e.add("b", "nginx:latest", imgOld, "nginx@"+digestOld)
		e.add("c", "docker.io/library/nginx:latest", imgOld, "nginx@"+digestOld)
		e.add("d", "redis:7", imgNew, "redis@"+digestOld)
		v := newEnv(t, e, defaultPolicy(), "")
		v.RecordPull(nginx, "admin")
		v.RecordPull("docker.io/library/redis:7", "admin")
		t0 := time.Now()
		cancel := start(t, v)
		time.Sleep(10*time.Minute - time.Second)
		synctest.Wait()
		if got := e.asked(); len(got) != 0 {
			t.Fatalf("asked before the first run: %v", got)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := e.asked(); len(got) != 2 {
			t.Fatalf("first run asked %v, want 2 deduplicated references", got)
		}
		if d := e.queries[1].at.Sub(e.queries[0].at); d != time.Second {
			t.Errorf("pause between queries = %v", d)
		}
		next := v.list(t).NextRunAt.Sub(t0)
		if next < 23*time.Hour+10*time.Minute || next > 25*time.Hour+10*time.Minute+time.Minute {
			t.Errorf("next run after %v", next)
		}
		time.Sleep(26 * time.Hour)
		synctest.Wait()
		if got := len(e.asked()); got != 4 {
			t.Errorf("queries after the second run = %d, want 4", got)
		}

		// A restart with a fresh cache does not start a full run.
		cancel()
		v.Wait()
		r := newEnv(t, e, defaultPolicy(), v.dir)
		start(t, r)
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := len(e.asked()); got != 4 {
			t.Errorf("queries after restart = %d, want 4", got)
		}
		if ev := r.audit.last(OpCheckRun); ev.Skipped != 0 && ev.Checked != 0 {
			t.Errorf("restart run = %+v", ev)
		}
	})
}

func TestCheckOnRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := proven(t, nginx)
		release := make(chan struct{})
		v.engine.answer = func(context.Context, string) (string, error) { <-release; return digestNew, nil }
		start(t, v)
		if err := v.Check("admin"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !v.list(t).Running {
			t.Error("not running")
		}
		if err := v.Check("other"); err != nil || v.audit.last(OpCheckStart).Outcome != "already_running" {
			t.Errorf("second check while running: %v", err)
		}
		close(release)
		synctest.Wait()
		if c := errCode(v.Check("admin")); c != CodeRateLimited {
			t.Errorf("check after run = %q, want rate_limited", c)
		}
		time.Sleep(10 * time.Minute)
		if err := v.Check("admin"); err != nil {
			t.Errorf("after 10 minutes: %v", err)
		}
		synctest.Wait()
		// Younger than one hour: skipped.
		if got := v.engine.asked(); len(got) != 1 {
			t.Errorf("asked %v", got)
		}
	})
}

func TestReferenceLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var refs []string
		for i := range 257 {
			refs = append(refs, fmt.Sprintf("docker.io/library/app:%03d", i))
		}
		v := proven(t, refs...)
		start(t, v)
		runNow(t, v) // 256 queries with one second pause each
		if got := len(v.engine.asked()); got != 256 {
			t.Errorf("queries = %d, want 256", got)
		}
		if c := v.one(t, "c256"); c.Status != StatusUnknown || c.Code != "" {
			t.Errorf("reference above the limit = %+v", c)
		}
		// The next run takes the one left out first, the others are fresh.
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if got := v.engine.asked(); len(got) != 257 || got[256] != refs[256] || len(v.cache) != 256 {
			t.Errorf("queries = %d, cache %d", len(got), len(v.cache))
		}
	})
}

// CU-T-6: without the key the check is off, including on request.
func TestDisabled(t *testing.T) {
	tests := []struct {
		name   string
		policy *dockeredit.Policy
		reason string
	}{
		{"no key", testPolicy(0, "docker.io"), ReasonNotConfigured},
		{"no registries", testPolicy(24), ReasonNoRegistries},
		{"policy rejected", nil, ReasonUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newFakeEngine()
				e.add("a", "nginx", imgOld, "nginx@"+digestOld)
				v := newEnv(t, e, tt.policy, "")
				v.RecordPull(nginx, "admin")
				start(t, v)
				if c := errCode(v.Check("admin")); c != CodeCheckDisabled {
					t.Errorf("Check = %q", c)
				}
				time.Sleep(72 * time.Hour)
				l := v.list(t)
				if l.Enabled || l.Reason != tt.reason || len(e.asked()) != 0 {
					t.Errorf("list = %+v, asked %v", l, e.asked())
				}
				if c := errCode(v.SetOrigins(t.Context(), "admin", consent(true, nginx))); c != CodeCheckDisabled {
					t.Errorf("consent = %q", c)
				}
				// Withdrawing stays possible.
				if err := v.SetOrigins(t.Context(), "admin", consent(false, nginx)); err != nil {
					t.Errorf("withdraw: %v", err)
				}
			})
		})
	}
}

// CU-T-7 and CU-T-22: a broken or manipulated cache is discarded as a whole.
func TestCacheDiscarded(t *testing.T) {
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	entry := func(ref, digest, at, extra string) string {
		return fmt.Sprintf(`{"version":1,"entries":[{"canonical":%q,"remoteDigest":%q,"checkedAt":%q,"attemptedAt":%q,"code":""%s}]}`,
			ref, digest, at, at, extra)
	}
	valid := entry(nginx, digestOld, past, "")
	tests := map[string]string{
		"garbage":        "{",
		"foreign domain": entry("quay.io/a/b:1", digestOld, past, ""),
		"not canonical":  entry("nginx:latest", digestOld, past, ""),
		"bad digest":     entry(nginx, "sha256:abc", past, ""),
		"future time":    entry(nginx, digestOld, future, ""),
		"unknown field":  entry(nginx, digestOld, past, `,"x":1`),
		"bad code":       strings.Replace(valid, `"code":""`, `"code":"boom"`, 1),
		"version":        strings.Replace(valid, `"version":1`, `"version":2`, 1),
		"duplicate": `{"version":1,"entries":[` + strings.TrimSuffix(strings.TrimPrefix(valid, `{"version":1,"entries":[`), `]}`) +
			"," + strings.TrimPrefix(valid, `{"version":1,"entries":[`),
		"too large": valid + strings.Repeat(" ", maxCacheSize),
	}
	e := newFakeEngine()
	e.add("a", "nginx", imgOld, "nginx@"+digestOld)
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			v := newEnv(t, e, defaultPolicy(), "")
			v.write(t, cacheFile, content)
			v = newEnv(t, e, defaultPolicy(), v.dir)
			if len(v.cache) != 0 || !v.enabled() {
				t.Errorf("cache = %v, enabled %t", v.cache, v.enabled())
			}
		})
	}
	v := newEnv(t, e, defaultPolicy(), "")
	v.write(t, cacheFile, valid)
	v = newEnv(t, e, defaultPolicy(), v.dir)
	v.RecordPull(nginx, "admin")
	if c := v.one(t, "a"); c.Status != StatusCurrent {
		t.Fatalf("with a valid cache: %+v", c)
	}
	// The cached digest does not match the registry: the query decides.
	synctest.Test(t, func(t *testing.T) {
		r := newEnv(t, e, defaultPolicy(), v.dir)
		start(t, r)
		time.Sleep(10*time.Minute + time.Second)
		synctest.Wait()
		if r.cache[nginx].RemoteDigest != digestNew {
			t.Errorf("entry = %+v", r.cache[nginx])
		}
	})
}

// CU-T-7: an unusable state directory keeps the check off.
func TestStateUnusable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e := newFakeEngine()
	e.add("a", "nginx", imgOld, "nginx@"+digestOld)
	v := newEnv(t, e, defaultPolicy(), dir)
	v.RecordPull(nginx, "admin") // no panic, nothing to write
	if l := v.list(t); l.Enabled || l.Reason != ReasonUnavailable {
		t.Errorf("list = %+v", l)
	}
	if c := errCode(v.SetOrigins(t.Context(), "admin", consent(false, nginx))); c != CodeCheckDisabled {
		t.Errorf("SetOrigins = %q", c)
	}
}

// CU-T-7: SIGTERM in a run ends it at once; no result is stored.
func TestShutdownDuringRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := proven(t, nginx, "docker.io/library/redis:7")
		v.engine.answer = func(ctx context.Context, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
		cancel := start(t, v)
		if err := v.Check("admin"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		t0 := time.Now()
		cancel()
		v.Wait()
		if time.Since(t0) != 0 || len(v.engine.asked()) != 1 || len(v.cache) != 0 {
			t.Errorf("waited %v, asked %v, cache %v", time.Since(t0), v.engine.asked(), v.cache)
		}
		if ev := v.audit.last(OpCheckRun); ev.Outcome != "interrupted" {
			t.Errorf("run audit = %+v", ev)
		}
	})
}

// CU-T-19: consent and its withdrawal.
func TestSetOrigins(t *testing.T) {
	e := newFakeEngine()
	e.add("a", "nginx", imgOld, "nginx@"+digestOld)
	e.add("b", "redis:7", imgNew, "redis@"+digestOld)
	e.add("local", "myapp", "sha256:"+hex64("3"))
	v := newEnv(t, e, defaultPolicy(), "")
	ctx := t.Context()
	const redis = "docker.io/library/redis:7"
	var many []string
	for i := range 33 {
		many = append(many, fmt.Sprintf("docker.io/library/x:%d", i))
	}
	for name, req := range map[string]OriginsRequest{
		"free name":        consent(true, "docker.io/library/evil:1"),
		"not canonical":    consent(true, "nginx"),
		"local image":      consent(true, "docker.io/library/myapp:latest"),
		"partly unknown":   consent(true, nginx, "docker.io/library/evil:1"),
		"33 entries":       consent(true, many...),
		"empty":            consent(true),
		"duplicate":        consent(true, nginx, nginx),
		"allowed missing":  {Refs: []string{nginx}},
		"withdraw unknown": consent(false, nginx),
	} {
		if c := errCode(v.SetOrigins(ctx, "admin", req)); c != CodeInvalidInput {
			t.Errorf("%s: %q, want invalid_input", name, c)
		}
		if got := v.originRefs(t); len(got) != 0 {
			t.Fatalf("%s wrote %v", name, got)
		}
	}
	if err := v.SetOrigins(ctx, "admin", consent(true, nginx, redis)); err != nil {
		t.Fatal(err)
	}
	if ev := v.audit.last(OpOriginSet); ev.Outcome != "success" || !ev.Allowed || len(ev.Refs) != 2 {
		t.Errorf("audit = %+v", ev)
	}
	// Visible at once, without a new observation.
	if c := v.one(t, "a"); c.Origin != OriginConsent || c.Code != "" {
		t.Errorf("after consent: %+v", c)
	}
	if err := v.SetOrigins(ctx, "admin", consent(false, nginx)); err != nil {
		t.Fatal(err)
	}
	if got := v.originRefs(t); !slices.Equal(got, []string{redis}) {
		t.Errorf("origins = %v", got)
	}
	if c := v.one(t, "a"); c.Code != CodeOriginUnconfirmed {
		t.Errorf("after withdrawal: %+v", c)
	}
	// A registry removed from the policy: entry stays, no query possible.
	r := newEnv(t, e, testPolicy(24, "ghcr.io"), v.dir)
	if got := r.originRefs(t); !slices.Equal(got, []string{redis}) {
		t.Errorf("origins after policy change = %v", got)
	}
	if c := r.one(t, "b"); c.Status != StatusNotAllowed {
		t.Errorf("removed registry: %+v", c)
	}
}

// CU-T-19: a broken or full list fails closed and keeps what is there.
func TestOriginsBrokenOrFull(t *testing.T) {
	e := newFakeEngine()
	e.add("a", "nginx", imgOld, "nginx@"+digestOld)
	v := newEnv(t, e, defaultPolicy(), "")
	v.write(t, originsFile, "broken")
	v.RecordPull(nginx, "admin")
	if b, err := os.ReadFile(filepath.Join(v.dir, originsFile)); err != nil || string(b) != "broken" {
		t.Errorf("broken file overwritten: %q %v", b, err)
	}
	if c := v.one(t, "a"); c.Code != CodeOriginUnconfirmed {
		t.Errorf("broken list: %+v", c)
	}
	for _, req := range []OriginsRequest{consent(true, nginx), consent(false, nginx)} {
		if c := errCode(v.SetOrigins(t.Context(), "admin", req)); c != CodeOriginListUnavailable {
			t.Errorf("broken list: %q", c)
		}
	}

	v = newEnv(t, e, defaultPolicy(), "")
	err := v.origins.update(func(list map[string]originEntry) error {
		for i := range maxOrigins {
			ref := fmt.Sprintf("docker.io/a/b:%d", i)
			list[ref] = originEntry{Canonical: ref, Source: OriginPulled, User: "u", At: time.Unix(1, 0).UTC()}
		}
		return nil
	})
	// Depending on the entry size the byte limit is hit before 512.
	if errors.Is(err, errOriginsFull) {
		err = v.origins.update(func(list map[string]originEntry) error {
			for i := range 400 {
				ref := fmt.Sprintf("docker.io/a/b:%d", i)
				list[ref] = originEntry{Canonical: ref, Source: OriginPulled, User: "u", At: time.Unix(1, 0).UTC()}
			}
			return nil
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	n := len(v.originRefs(t))
	for i := range 200 {
		v.RecordPull(fmt.Sprintf("docker.io/a/c:%d", i), "admin")
	}
	if c := errCode(v.SetOrigins(t.Context(), "admin", consent(true, nginx))); c != CodeOriginListFull {
		t.Errorf("consent with a full list: %q", c)
	}
	got := v.originRefs(t)
	info, err := os.Stat(filepath.Join(v.dir, originsFile))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < n || len(got) > maxOrigins || info.Size() > maxOriginsSize || info.Mode().Perm() != 0o600 {
		t.Errorf("entries %d -> %d, size %d, mode %v", n, len(got), info.Size(), info.Mode())
	}
	if err := v.SetOrigins(t.Context(), "admin", consent(false, "docker.io/a/b:0")); err != nil {
		t.Errorf("withdraw from a full list: %v", err)
	}
}

// CU-T-19: the pull job and origins.set write concurrently; no entry is lost.
func TestOriginsConcurrent(t *testing.T) {
	e := newFakeEngine()
	var refs []string
	for i := range 20 {
		e.add(fmt.Sprintf("c%d", i), fmt.Sprintf("app%d", i), fmt.Sprintf("sha256:%064x", i+1), fmt.Sprintf("app%d@%s", i, digestOld))
		refs = append(refs, fmt.Sprintf("docker.io/library/app%d:latest", i))
	}
	v := newEnv(t, e, defaultPolicy(), "")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() { v.RecordPull(fmt.Sprintf("docker.io/library/pulled:%d", i), "admin") })
		wg.Go(func() {
			if err := v.SetOrigins(t.Context(), "admin", consent(true, refs[i])); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := len(v.originRefs(t)); got != 40 {
		t.Errorf("entries = %d, want 40", got)
	}
}

func TestBackupContainersLeftOut(t *testing.T) {
	e := newFakeEngine()
	e.add("web", "nginx", imgOld, "nginx@"+digestOld)
	e.add("web-dockpit-bak-0123abcd", "redis", imgNew, "redis@"+digestOld)
	v := newEnv(t, e, defaultPolicy(), "")
	v.write(t, "backups.json", "broken") // unreadable list: the reserved name counts
	if l := v.list(t); len(l.Containers) != 1 || l.Containers[0].Name != "web" {
		t.Errorf("containers = %+v", l.Containers)
	}
}

func TestListDockerDownAndCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		e.listErr = errors.New("down")
		v := newEnv(t, e, defaultPolicy(), "")
		if _, err := v.List(t.Context()); errCode(err) != CodeDockerUnavailable {
			t.Errorf("err = %v", err)
		}
		e.listErr = nil
		v.list(t)
		v.list(t)
		if e.lists != 2 {
			t.Errorf("lists = %d, want 2", e.lists)
		}
		time.Sleep(10 * time.Second)
		v.list(t)
		if e.lists != 3 {
			t.Errorf("lists = %d, want 3", e.lists)
		}
	})
}

func FuzzParseCache(f *testing.F) {
	f.Add([]byte(`{"version":1,"entries":[]}`))
	f.Add([]byte(`{"version":1,"entries":[{"canonical":"docker.io/library/a:1","attemptedAt":"2020-01-01T00:00:00Z"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := parseCache(data, []string{"docker.io"}, time.Now())
		if err == nil && len(m) > maxCacheEntries {
			t.Fatal("too many entries")
		}
	})
}

func FuzzParseOrigins(f *testing.F) {
	f.Add([]byte(`{"version":1,"origins":[]}`))
	f.Add([]byte(`{"version":1,"origins":[{"canonical":"docker.io/library/a:1","source":"consent","user":"a","at":"2020-01-01T00:00:00Z"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := parseOrigins(data)
		if err != nil {
			return
		}
		for k, e := range m {
			if k != e.Canonical || e.validate() != nil {
				t.Fatalf("invalid entry %q %+v", k, e)
			}
		}
	})
}
