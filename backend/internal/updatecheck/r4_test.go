package updatecheck

import (
	"bytes"
	"fmt"
	"log/slog"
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

// UR-T-7: setting before policy before 24 h; an invalid file is ignored.
func TestEffectiveInterval(t *testing.T) {
	tests := []struct {
		name, file string
		policy     int // 0: no updateCheck key
		hours      int
		source     string
	}{
		{name: "no key", hours: 24, source: SourceDefault},
		{name: "policy", policy: 48, hours: 48, source: SourcePolicy},
		{name: "setting before policy", policy: 48, file: `{"version":1,"updateIntervalHours":6}`, hours: 6, source: SourceUI},
		{name: "setting without policy key", file: `{"version":1,"updateIntervalHours":168}`, hours: 168, source: SourceUI},
		{name: "below range", file: `{"version":1,"updateIntervalHours":5}`, hours: 24, source: SourceDefault},
		{name: "above range", file: `{"version":1,"updateIntervalHours":169}`, hours: 24, source: SourceDefault},
		{name: "version", policy: 12, file: `{"version":2,"updateIntervalHours":6}`, hours: 12, source: SourcePolicy},
		{name: "unknown field", file: `{"version":1,"updateIntervalHours":6,"x":1}`, hours: 24, source: SourceDefault},
		{name: "trailing", file: `{"version":1,"updateIntervalHours":6}{}`, hours: 24, source: SourceDefault},
		{name: "too large", file: `{"version":1,"updateIntervalHours":6}` + strings.Repeat(" ", maxSettingsSize), hours: 24, source: SourceDefault},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := testPolicy(tt.policy, "docker.io")
			v := newEnv(t, newFakeEngine(), p, "")
			if tt.file != "" {
				v.write(t, settingsFile, tt.file)
				v = newEnv(t, v.engine, p, v.dir)
			}
			got := v.Settings()
			if got.UpdateIntervalHours != tt.hours || got.Source != tt.source || !got.Enabled || !got.Valid() {
				t.Errorf("Settings() = %+v, want %d from %s", got, tt.hours, tt.source)
			}
		})
	}
}

// UR-T-7: the bounds, the file, the audit and the registries of settings.get.
func TestSetInterval(t *testing.T) {
	v := newEnv(t, newFakeEngine(), testPolicy(0, "docker.io"), "")
	for _, hours := range []int{-1, 0, 5, 169} {
		if c := errCode(v.SetInterval("admin", hours)); c != CodeInvalidInput {
			t.Errorf("SetInterval(%d) = %q", hours, c)
		}
		if ev := v.audit.last(OpSettingsUpdate); ev.Outcome != CodeInvalidInput || ev.NewHours != hours {
			t.Errorf("audit = %+v", ev)
		}
	}
	if _, err := os.Lstat(filepath.Join(v.dir, settingsFile)); err == nil {
		t.Fatal("refused interval written")
	}
	for _, hours := range []int{6, 168} {
		if err := v.SetInterval("admin", hours); err != nil {
			t.Fatal(err)
		}
	}
	if ev := v.audit.last(OpSettingsUpdate); ev.Outcome != "success" || ev.OldHours != 6 || ev.NewHours != 168 || ev.User != "admin" {
		t.Errorf("audit = %+v", ev)
	}
	info, err := os.Stat(filepath.Join(v.dir, settingsFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file: %v %v", info, err)
	}
	r := newEnv(t, v.engine, testPolicy(48, "docker.io"), v.dir).Settings()
	want := []SettingsRegistry{{Name: "docker.io", Source: RegistryFromPolicy}}
	if r.UpdateIntervalHours != 168 || r.Source != SourceUI || !slices.Equal(r.Registries, want) {
		t.Errorf("after restart: %+v", r)
	}
}

func TestSettingsRegistriesFromCredential(t *testing.T) {
	v, store, _ := loginEnv(t, newFakeEngine(), &dockeredit.Policy{}, "")
	login(t, store, "ghcr.io")
	want := []SettingsRegistry{{Name: "ghcr.io", Source: RegistryFromCredential}}
	if got := v.Settings(); !slices.Equal(got.Registries, want) || !got.Enabled {
		t.Errorf("Settings() = %+v", got)
	}
}

// UR-T-7: the first run comes 2 minutes after the start without a cache and 10
// minutes with one; a changed interval sets the timer anew at once.
func TestTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		e.add("a", "nginx", imgOld, "nginx@"+digestOld)
		v := newEnv(t, e, testPolicy(0, "docker.io"), "")
		t0 := time.Now()
		cancel := start(t, v)
		if got := v.list(t).NextRunAt.Sub(t0); got != 2*time.Minute {
			t.Errorf("first run after %v, want 2m", got)
		}
		// Before the first run a change keeps it.
		if err := v.SetInterval("admin", 168); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := v.list(t).NextRunAt.Sub(t0); got != 2*time.Minute {
			t.Errorf("first run moved to %v", got)
		}
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		if got := v.list(t).NextRunAt.Sub(time.Now()); got < 166*time.Hour {
			t.Errorf("next run in %v, want about 168h", got)
		}
		if err := v.SetInterval("admin", 6); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := v.list(t).NextRunAt.Sub(time.Now()); got < 5*time.Hour || got > 7*time.Hour {
			t.Errorf("next run in %v, want 6h ±1h", got)
		}
		n := len(e.asked())
		time.Sleep(7*time.Hour + time.Minute)
		synctest.Wait()
		if got := len(e.asked()); got <= n {
			t.Errorf("no run with the new interval: %d queries", got)
		}

		cancel()
		v.Wait()
		t1 := time.Now()
		r := newEnv(t, e, testPolicy(0, "docker.io"), v.dir)
		start(t, r)
		if got := r.list(t).NextRunAt.Sub(t1); got != 10*time.Minute {
			t.Errorf("first run with a cache after %v, want 10m", got)
		}
	})
}

// unverified reports OriginUnverified of the only container.
func unverified(t *testing.T, v env) bool {
	t.Helper()
	c, err := v.UpdateCandidate(t.Context(), v.engine.containers[0].id)
	if err != nil {
		t.Fatal(err)
	}
	return c.OriginUnverified
}

const nginxRepo = "docker.io/library/nginx"

// UR-T-8: the hint per image and per store.
func TestOriginUnverified(t *testing.T) {
	old := nginxRepo + "@" + digestOld
	other := "docker.io/library/redis@" + digestOld
	tests := []struct {
		name       string
		containerd bool
		storeErr   bool
		loaded     []string
		file       string // content of the proof file, after loaded
		want       bool
	}{
		{name: "classic store", want: false},
		{name: "containerd without proof", containerd: true, want: true},
		{name: "loaded", containerd: true, loaded: []string{old}, want: false},
		{name: "another digest", containerd: true, loaded: []string{nginxRepo + "@" + digestNew}, want: true},
		{name: "same digest of another repo", containerd: true, loaded: []string{other}, want: true},
		{name: "store unclear", storeErr: true, loaded: []string{old}, want: true},
		{name: "list unreadable", containerd: true, loaded: []string{old}, file: "{", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newFakeEngine()
			e.add("a", "nginx", imgOld, "nginx@"+digestOld)
			e.containerd = tt.containerd
			if tt.storeErr {
				e.storeErr = errBadResponse
			}
			v := newEnv(t, e, defaultPolicy(), "")
			v.RecordLoaded(tt.loaded...)
			if tt.file != "" {
				v.write(t, proofsFile, tt.file)
			}
			if got := unverified(t, v); got != tt.want {
				t.Errorf("OriginUnverified = %t, want %t", got, tt.want)
			}
			judge := v.Unverified(t.Context())
			if got := judge("nginx", []string{"nginx@" + digestOld}); got != tt.want {
				t.Errorf("Unverified = %t, want %t", got, tt.want)
			}
		})
	}
}

// UR-T-8: a run that finds D in RD(C) proves the image; an image that was
// already outdated at the first run has no proof.
func TestSeen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		e.containerd = true
		e.add("current", "nginx", imgNew, "nginx@"+digestNew)
		e.add("outdated", "redis:7", imgOld, "redis@"+digestOld)
		v := newEnv(t, e, defaultPolicy(), "")
		if !unverified(t, v) {
			t.Error("proven before the first run")
		}
		start(t, v)
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		list, err := v.proofs.load()
		if err != nil || len(list) != 1 || list[nginxRepo+"@"+digestNew].Source != proofSeen {
			t.Errorf("proofs = %+v, %v", list, err)
		}
		if unverified(t, v) {
			t.Error("seen image still unverified")
		}
	})
}

// UR-T-8: a consent or pull entry of the old origin list proves nothing.
func TestOldOriginsIgnored(t *testing.T) {
	e := newFakeEngine()
	e.containerd = true
	e.add("a", "nginx", imgOld, "nginx@"+digestOld)
	v := newEnv(t, e, defaultPolicy(), "")
	v.write(t, "update-origins.json", fmt.Sprintf(`{"version":1,"origins":[{"canonical":%q,"source":"consent","user":"admin","at":"2020-01-01T00:00:00Z"}]}`, nginx))
	v = newEnv(t, e, defaultPolicy(), v.dir)
	if !unverified(t, v) {
		t.Error("old consent suppresses the hint")
	}
}

func TestProofFile(t *testing.T) {
	v := newEnv(t, newFakeEngine(), defaultPolicy(), "")
	digest := func(i int) string { return fmt.Sprintf("sha256:%064x", i) }
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range maxProofs + 3 {
		if err := v.proofs.add(proofPulled, []string{"docker.io/a/b@" + digest(i)}, at.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	list, err := v.proofs.load()
	if err != nil || len(list) != maxProofs {
		t.Fatalf("entries = %d, %v", len(list), err)
	}
	if _, ok := list["docker.io/a/b@"+digest(0)]; ok {
		t.Error("oldest entry kept")
	}
	info, err := os.Stat(filepath.Join(v.dir, proofsFile))
	if err != nil || info.Mode().Perm() != 0o600 || info.Size() > maxProofsSize {
		t.Fatalf("file: %v %v", info, err)
	}
	// Long names reach the size limit first.
	long := "ghcr.io/" + strings.Repeat("a", 230) + "/b@"
	var refs []string
	for i := range maxProofs {
		refs = append(refs, long+digest(i))
	}
	v.RecordLoaded(refs...)
	info, err = os.Stat(filepath.Join(v.dir, proofsFile))
	if err != nil || info.Size() > maxProofsSize {
		t.Fatalf("file: %v %v", info, err)
	}
	if _, err := v.proofs.load(); err != nil {
		t.Fatal(err)
	}
	// An invalid file is replaced; concurrent writers lose nothing.
	v.write(t, proofsFile, `{"secretcontent":1}`)
	logs := &bytes.Buffer{}
	v.proofs.log = slog.New(slog.NewTextHandler(logs, nil))
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() { v.RecordLoaded("docker.io/a/c@"+digest(i), "no reference", "docker.io/a/c:1") })
	}
	wg.Wait()
	if list, err = v.proofs.load(); err != nil || len(list) != 20 {
		t.Errorf("entries = %d, %v", len(list), err)
	}
	if got := logs.String(); strings.Count(got, "level=WARN") != 1 || strings.Contains(got, "secretcontent") {
		t.Errorf("log of the replaced file: %q", got)
	}
}
