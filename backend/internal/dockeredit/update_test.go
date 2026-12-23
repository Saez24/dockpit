package dockeredit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var (
	updImgNew   = "sha256:" + strings.Repeat("c", 64)
	updImgOther = "sha256:" + strings.Repeat("9", 64)
	updDigest   = "sha256:" + strings.Repeat("d", 64)
)

const (
	updRef     = "docker.io/jellyfin/jellyfin:10.10"
	updPullRef = "docker.io/jellyfin/jellyfin@sha256:" + "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
)

// fakeSource is the update check as the preview sees it.
type fakeSource struct {
	cand       UpdateCandidate
	candErr    error
	digest     string
	code       string
	queries    int
	containers []string
	stacks     []string
	// sharedDelay is how long SharedRef takes.
	sharedDelay time.Duration
}

func (f *fakeSource) UpdateCandidate(context.Context, string) (UpdateCandidate, error) {
	return f.cand, f.candErr
}

func (f *fakeSource) QueryDigest(context.Context, string) (string, string) {
	f.queries++
	return f.digest, f.code
}

func (f *fakeSource) SharedRef(context.Context, string, string) ([]string, []string, error) {
	time.Sleep(f.sharedDelay)
	return f.containers, f.stacks, nil
}

// imageDoc is the jellyfin image document with another ID, changed by edit.
func imageDoc(t *testing.T, id string, edit func(m, cfg map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(readFixture(t, "image_jellyfin.json"), &m); err != nil {
		t.Fatal(err)
	}
	m["Id"], m["Os"], m["Architecture"] = id, "linux", "amd64"
	if edit != nil {
		edit(m, m["Config"].(map[string]any))
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// setUpdate prepares e: the tag names the running image, the digest of the
// registry names a new local image changed by edit.
func setUpdate(t *testing.T, e *fakeEngine, edit func(m, cfg map[string]any)) {
	t.Helper()
	old := imageDoc(t, jfImg, nil)
	next := imageDoc(t, updImgNew, edit)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.version.OS, e.version.Arch = "linux", "amd64"
	e.images = map[string][]byte{
		jfImg: old, updRef: old, updImgNew: next, updPullRef: next,
		updImgOther: imageDoc(t, updImgOther, nil),
	}
}

func newSource() *fakeSource {
	return &fakeSource{cand: UpdateCandidate{Enabled: true, Status: UpdateStatusAvailable, Canonical: updRef}, digest: updDigest}
}

func newUpdateService(t *testing.T, edit func(m, cfg map[string]any)) (*Service, *fakeEngine, *auditLog, *fakeSource) {
	t.Helper()
	s, e, a := newJobService(t, "")
	setUpdate(t, e, edit)
	src := newSource()
	s.Updates = src
	return s, e, a, src
}

func updateReq(keep bool) *UpdatePreviewRequest {
	return &UpdatePreviewRequest{RemoteDigest: updDigest, WaitSeconds: 30, KeepBackup: keep}
}

func updatePreview(t *testing.T, s *Service, keep bool) *UpdatePreviewResult {
	t.Helper()
	res, _, err := s.UpdatePreview(t.Context(), "anna", testGrant, jfID, updateReq(keep))
	if err != nil {
		var e *Error
		errors.As(err, &e)
		t.Fatalf("update preview: %v %+v", err, e)
	}
	return res
}

// allWarnings acknowledges every warning an update of the fixtures can have.
var allWarnings = []string{WarnRollbackDataCompat, WarnSharedTag, WarnTagPointsElsewhere, WarnOriginUnverified,
	WarnImageUserRoot, WarnImageNewPorts, WarnWritableLayer, WarnHostNetwork, WarnWritableHome, WarnWritableBind,
	WarnEntrypointCmd}

func updateApply(t *testing.T, s *Service, nonce string) (string, *AuditEvent, error) {
	t.Helper()
	return s.UpdateApply(t.Context(), "anna", testGrant, jfID, &UpdateApplyRequest{ConfirmNonce: nonce, Acknowledged: allWarnings})
}

// runUpdate previews, lets seam change things, applies and waits.
func runUpdate(t *testing.T, s *Service, keep bool, seam func()) (string, *JobStatus) {
	t.Helper()
	nonce := updatePreview(t, s, keep).ConfirmNonce
	if seam != nil {
		seam()
	}
	jobID, _, err := updateApply(t, s, nonce)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	s.Wait()
	st, err := s.Status("anna", jobID)
	if err != nil {
		t.Fatal(err)
	}
	return jobID, st
}

// tagID is the image the tag names now, "" if none.
func tagID(t *testing.T, s *Service) string {
	t.Helper()
	id, err := s.tagTarget(t.Context(), updRef)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// moveTag is a tag change from outside; "" deletes the tag.
func moveTag(e *fakeEngine, id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if id == "" {
		delete(e.images, updRef)
		return
	}
	e.images[updRef] = e.images[id]
}

func tagCalls(e *fakeEngine) []string {
	var out []string
	for _, c := range e.callLog() {
		if strings.HasPrefix(c, "tag ") {
			out = append(out, strings.Fields(c)[1])
		}
	}
	return out
}

// at runs f once when the job reaches point; it never simulates a crash.
func at(s *Service, point string, f func()) {
	done := false
	s.jobs.crash = func(p string) bool {
		if p == point && !done {
			done = true
			f()
		}
		return false
	}
}

func assertNoJournal(t *testing.T, s *Service) {
	t.Helper()
	if recs := journalFiles(t, s); len(recs) != 0 || s.Locked(jfID) {
		t.Errorf("journal or lock left: %+v", recs)
	}
	if !s.jobs.run.TryLock() {
		t.Fatal("job lock still held")
	}
	s.jobs.run.Unlock()
}

// CU-T-8: every refusal of the preview, none with a Docker write.
func TestUpdatePreviewRefusals(t *testing.T) {
	type c struct {
		name   string
		setup  func(s *Service, e *fakeEngine, src *fakeSource, req *UpdatePreviewRequest)
		code   string
		detail string // status, check code or pull reference
	}
	tests := []c{
		{"no update check", func(s *Service, _ *fakeEngine, _ *fakeSource, _ *UpdatePreviewRequest) { s.Updates = nil }, ErrCodeCheckDisabled, ""},
		{"check off", func(_ *Service, _ *fakeEngine, f *fakeSource, _ *UpdatePreviewRequest) { f.cand.Enabled = false }, ErrCodeCheckDisabled, ""},
		{"current", func(_ *Service, _ *fakeEngine, f *fakeSource, _ *UpdatePreviewRequest) { f.cand.Status = "current" }, ErrCodeNoUpdate, ""},
		{"pinned", func(_ *Service, _ *fakeEngine, f *fakeSource, _ *UpdatePreviewRequest) { f.cand.Status = "pinned" }, ErrCodeUpdateUnsupported, "pinned"},
		{"query fails", func(_ *Service, _ *fakeEngine, f *fakeSource, _ *UpdatePreviewRequest) {
			f.code = "registry_rate_limited"
		}, ErrCodeCheckStale, "registry_rate_limited"},
		{"digest differs from expectation", func(_ *Service, _ *fakeEngine, _ *fakeSource, r *UpdatePreviewRequest) {
			r.RemoteDigest = "sha256:" + strings.Repeat("e", 64)
		}, ErrCodeConflict, ""},
		{"tag missing", func(_ *Service, e *fakeEngine, _ *fakeSource, _ *UpdatePreviewRequest) { moveTag(e, "") }, ErrCodeImageMissing, ""},
		{"not pulled", func(_ *Service, e *fakeEngine, _ *fakeSource, _ *UpdatePreviewRequest) { delete(e.images, updPullRef) }, ErrCodeImageMissing, updPullRef},
		{"platform", func(_ *Service, e *fakeEngine, _ *fakeSource, _ *UpdatePreviewRequest) { e.version.Arch = "arm64" }, ErrCodeUpdateUnsupported, ""},
		{"same image", func(_ *Service, e *fakeEngine, _ *fakeSource, _ *UpdatePreviewRequest) {
			e.images[updPullRef] = e.images[jfImg]
		}, ErrCodeNoUpdate, ""},
		{"compose container", func(_ *Service, e *fakeEngine, _ *fakeSource, _ *UpdatePreviewRequest) {
			editDoc(t, e, jfID, func(m map[string]any) {
				m["Config"].(map[string]any)["Labels"].(map[string]any)["com.docker.compose.project"] = "x"
			})
		}, ErrCodePolicy, ""},
		{"gone", func(_ *Service, e *fakeEngine, _ *fakeSource, _ *UpdatePreviewRequest) { delete(e.containers, jfID) }, ErrCodeNotFound, ""},
		{"wait seconds", func(_ *Service, _ *fakeEngine, _ *fakeSource, r *UpdatePreviewRequest) { r.WaitSeconds = 1 }, ErrCodeInvalid, ""},
		{"gate", func(s *Service, _ *fakeEngine, _ *fakeSource, _ *UpdatePreviewRequest) {
			if _, err := s.updateGate.acquire("anna", s.now()); err != nil {
				t.Fatal(err)
			}
		}, ErrCodeRateLimited, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e, _, src := newUpdateService(t, nil)
			req := updateReq(false)
			tc.setup(s, e, src, req)
			res, ev, err := s.UpdatePreview(t.Context(), "anna", testGrant, jfID, req)
			var f *Error
			if res != nil || !errors.As(err, &f) || f.Code != tc.code {
				t.Fatalf("preview = %v, %v; want %s", res, err, tc.code)
			}
			if got := f.Status + f.CheckCode + f.PullRef; got != tc.detail {
				t.Errorf("detail = %q, want %q", got, tc.detail)
			}
			if ev.Operation != "update_preview" || ev.Kind != KindUpdate || ev.Outcome == "success" {
				t.Errorf("audit = %+v", ev)
			}
			if calls := e.callLog(); len(calls) != 0 {
				t.Errorf("docker writes: %q", calls)
			}
			if (tc.code == ErrCodeRateLimited || tc.code == ErrCodeCheckDisabled && src.cand.Enabled) && src.queries != 0 {
				t.Errorf("registry asked %d times", src.queries)
			}
		})
	}
}

func TestDecodeUpdatePreview(t *testing.T) {
	ok := `{"remoteDigest":"` + updDigest + `","waitSeconds":30,"keepBackup":false}`
	if _, err := DecodeUpdatePreview(strings.NewReader(ok)); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{``, `{}`, `{"remoteDigest":"sha256:x"}`, ok + `{}`,
		strings.Replace(ok, `"keepBackup"`, `"image":"x","keepBackup"`, 1),
		`{"remoteDigest":"` + updDigest + `","x":"` + strings.Repeat("a", 2000) + `"}`} {
		if _, err := DecodeUpdatePreview(strings.NewReader(body)); err == nil {
			t.Errorf("accepted %.80q", body)
		}
	}
}

// CU-T-9: what the preview shows and what apply creates.
func TestUpdatePreviewAndCreateBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, a, src := newUpdateService(t, func(_, cfg map[string]any) {
			cfg["Env"] = []any{"PATH=/new/secret-path", "NEW_VAR=secret-value"}
			cfg["Labels"] = map[string]any{"org.opencontainers.image.title": "secret-title"}
			cfg["Volumes"] = map[string]any{"/cache": map[string]any{}, "/config": map[string]any{}, "/logs": map[string]any{}}
		})
		src.containers, src.stacks = []string{"jellyfin-test"}, []string{"media"}
		res := updatePreview(t, s, false)
		u := res.Update
		if u.Ref != updRef || u.OldImageID != jfImg || u.TagImageID != jfImg || u.NewImageID != updImgNew || u.RemoteDigest != updDigest {
			t.Errorf("update = %+v", u)
		}
		for _, w := range []string{WarnRollbackDataCompat, WarnSharedTag} {
			if !slices.Contains(res.Warnings, w) {
				t.Errorf("warnings = %v, want %s", res.Warnings, w)
			}
		}
		if slices.Contains(res.Warnings, WarnTagPointsElsewhere) || len(res.Changes) != 0 {
			t.Errorf("warnings = %v, changes = %v", res.Warnings, res.Changes)
		}
		c := u.ImageChanges
		if c.EnvNames == nil || !slices.Contains(c.EnvNames.Added, "NEW_VAR") || !slices.Contains(c.EnvNames.Changed, "PATH") ||
			c.LabelKeys == nil || !slices.Equal(c.LabelKeys.Changed, []string{"org.opencontainers.image.title"}) ||
			c.Volumes == nil || !slices.Equal(c.Volumes.Added, []string{"/logs"}) || c.User != nil {
			t.Errorf("imageChanges = %+v", c)
		}
		if !slices.Equal(res.Impact.ImageVolumesCreated, []string{"/logs"}) {
			t.Errorf("image volumes = %v", res.Impact.ImageVolumesCreated)
		}
		tagLine := "POST /v1.44/images/" + updImgNew + "/tag?repo=docker.io%2Fjellyfin%2Fjellyfin&tag=10.10"
		i := slices.Index(res.Calls, tagLine)
		if i < 1 || !strings.Contains(res.Calls[i+1], "/containers/create?name=jellyfin") || !strings.Contains(res.Calls[i-1], "/rename") {
			t.Errorf("calls = %q", res.Calls)
		}
		out, _ := json.Marshal(res.Update)
		jobID, ev, err := updateApply(t, s, res.ConfirmNonce)
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()
		end := a.find("apply_end")
		log, _ := json.Marshal([]any{ev, end})
		for _, secret := range []string{"secret-path", "secret-value", "secret-title", "Europe/Berlin"} {
			if strings.Contains(string(out), secret) || strings.Contains(string(log), secret) {
				t.Errorf("value %q shown or audited", secret)
			}
		}
		nv := e.view(e.byName("jellyfin"))
		var created struct {
			Image  string
			Config struct{ Image string }
		}
		b, _ := e.ContainerInspect(t.Context(), nv.ID, false)
		if err := json.Unmarshal(b, &created); err != nil {
			t.Fatal(err)
		}
		if created.Image != updImgNew || created.Config.Image != "jellyfin/jellyfin:10.10" || nv.Config.Labels["app"] != "media" ||
			nv.Config.Labels["org.opencontainers.image.title"] != "" || nv.Config.Labels[JobLabel] != jobID {
			t.Errorf("created = %+v labels %v", created, nv.Config.Labels)
		}
		if len(end) != 1 || end[0].Kind != KindUpdate || end[0].Ref != updRef || end[0].RemoteDigest != updDigest ||
			end[0].ImageIDOld != jfImg || end[0].ImageIDTag != jfImg || end[0].ImageIDNew != updImgNew ||
			!end[0].TagWriteAttempted || end[0].TagRestored || end[0].Severity != "" {
			t.Errorf("apply_end = %+v", end)
		}
		if !slices.Contains(ev.EnvNames, "NEW_VAR") || !slices.Contains(ev.ImageFields, "volumes") {
			t.Errorf("apply_start = %+v", ev)
		}
	})
}

// CU-T-9 / §7.4: the table of what a new image may bring.
func TestCheckNewImage(t *testing.T) {
	labels := func(kv ...string) *ImageConfig {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return &ImageConfig{Labels: m}
	}
	reserved, privileged := CodeLabelReserved, CodeLabelPrivileged
	tests := []struct {
		name      string
		old, next *ImageConfig
		spec      EditSpec
		allow     []string
		codes     []string
		warnings  []string
	}{
		{name: "new ofelia", old: labels(), next: labels("ofelia.enabled", "true"), codes: []string{privileged}},
		{name: "changed traefik", old: labels("Traefik.x", "1"), next: labels("Traefik.x", "2"), codes: []string{privileged}},
		{name: "removed traefik", old: labels("traefik.enable", "false"), next: labels(), codes: []string{privileged}},
		{name: "allowed prefix", old: labels(), next: labels("traefik.enable", "true"), allow: []string{"traefik."}},
		{name: "unchanged privileged", old: labels("ofelia.a", "1"), next: labels("ofelia.a", "1")},
		{name: "compose project", old: labels(), next: labels("com.docker.compose.project", "p"), codes: []string{reserved}},
		{name: "dockpit stack", old: labels(), next: labels("io.dockpit.stack", "p"), codes: []string{reserved}},
		{name: "compose version only", old: labels("com.docker.compose.version", "2.1"), next: labels("com.docker.compose.version", "2.2")},
		{name: "similar key", old: labels(), next: labels("com.docker.compose.version.x", "1"), codes: []string{reserved}},
		{name: "overridden by spec", old: labels(), next: labels("ofelia.a", "1"), spec: EditSpec{Labels: map[string]string{"ofelia.a": "mine"}}},
		{name: "becomes root", old: &ImageConfig{User: "1000"}, next: &ImageConfig{}, warnings: []string{WarnImageUserRoot}},
		{name: "becomes 0:0", old: &ImageConfig{User: "app:0"}, next: &ImageConfig{User: "0:0"}, warnings: []string{WarnImageUserRoot}},
		{name: "becomes root:root", old: &ImageConfig{User: "app"}, next: &ImageConfig{User: "root:root"}, warnings: []string{WarnImageUserRoot}},
		{name: "becomes 0:1000", old: &ImageConfig{User: "1000:0"}, next: &ImageConfig{User: "0:1000"}, warnings: []string{WarnImageUserRoot}},
		{name: "stays root", old: &ImageConfig{User: "0:0"}, next: &ImageConfig{User: "root"}},
		{name: "spec user", old: &ImageConfig{User: "1000"}, next: &ImageConfig{}, spec: EditSpec{User: new("1000")}},
		{name: "new port published", old: &ImageConfig{}, next: &ImageConfig{ExposedPorts: map[string]struct{}{"9000/tcp": {}}},
			spec: EditSpec{PublishAllPorts: true}, warnings: []string{WarnImageNewPorts}},
		{name: "new port not published", old: &ImageConfig{}, next: &ImageConfig{ExposedPorts: map[string]struct{}{"9000/tcp": {}}}},
		{name: "new port already bound", old: &ImageConfig{}, next: &ImageConfig{ExposedPorts: map[string]struct{}{"9000/tcp": {}}},
			spec: EditSpec{PublishAllPorts: true, Ports: []Port{{ContainerPort: 9000, Protocol: "tcp", HostPort: 1}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := checkNewImage(tc.old, tc.next, &tc.spec, &Policy{AllowLabelPrefixes: tc.allow})
			if !slices.Equal(codes(got.violations), tc.codes) && len(got.violations)+len(tc.codes) > 0 {
				t.Errorf("violations = %+v, want %v", got.violations, tc.codes)
			}
			if !slices.Equal(got.warnings, tc.warnings) {
				t.Errorf("warnings = %v, want %v", got.warnings, tc.warnings)
			}
		})
	}
	got := checkNewImage(
		&ImageConfig{Entrypoint: []string{"/a"}, Cmd: []string{"x"}},
		&ImageConfig{Entrypoint: []string{"/b"}, Cmd: []string{strings.Repeat("y", 999)}, Healthcheck: &HealthConfig{Test: []string{"CMD", "true"}}},
		&EditSpec{}, &Policy{})
	if f := got.changes.Fields(); !slices.Equal(f, []string{"entrypoint", "cmd", "healthcheck"}) || len(got.changes.Cmd.New[0]) != maxImageString {
		t.Errorf("changes = %v %+v", f, got.changes)
	}
}

func TestUpdatePolicyRefusesImageLabel(t *testing.T) {
	s, e, _, _ := newUpdateService(t, func(_, cfg map[string]any) {
		cfg["Labels"] = map[string]any{"ofelia.job-exec.x.command": "secret-command"}
	})
	_, ev, err := s.UpdatePreview(t.Context(), "anna", testGrant, jfID, updateReq(false))
	if !isCode(err, ErrCodePolicy) || ev.Outcome != "policy_violation" || !slices.Contains(ev.Codes, CodeLabelPrivileged) {
		t.Fatalf("preview = %v %+v", err, ev)
	}
	b, _ := json.Marshal(ev)
	if strings.Contains(string(b), "secret-command") || len(e.callLog()) != 0 {
		t.Errorf("audit %s, calls %q", b, e.callLog())
	}
}

// CU-T-10.
func TestUpdateSuccess(t *testing.T) {
	for _, tc := range []struct {
		name          string
		keep, stopped bool
		want          []string
	}{
		{"running", false, false, []string{"update", "stop", "rename", "tag", "create", "start", "remove"}},
		{"keep backup", true, false, []string{"update", "stop", "rename", "tag", "create", "start"}},
		{"stopped", false, true, []string{"update", "rename", "tag", "create", "remove"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, _, _ := newUpdateService(t, nil)
				if tc.stopped {
					_ = e.ContainerStop(t.Context(), jfID, 0)
					e.calls = nil
				}
				_, st := runUpdate(t, s, tc.keep, nil)
				if *st.Outcome != OutcomeApplied || st.Kind != KindUpdate || len(st.Hints) != 0 {
					t.Fatalf("status = %+v", st)
				}
				var got []string
				for _, c := range e.callLog() {
					got = append(got, strings.Fields(c)[0])
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("calls = %v, want %v", got, tc.want)
				}
				if tagID(t, s) != updImgNew || !slices.Equal(tagCalls(e), []string{updImgNew}) {
					t.Errorf("tag = %s, calls %v", tagID(t, s), tagCalls(e))
				}
				if (e.view(jfID) != nil) != tc.keep {
					t.Error("old container kept or removed against keepBackup")
				}
				assertNoJournal(t, s)
			})
		})
	}
}

// CU-T-11: a failure in every step ends with the old container and tag = T.
func TestUpdateRollbackPerStep(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(s *Service, e *fakeEngine)
		step  string
		tags  []string
	}{
		{"update", func(_ *Service, e *fakeEngine) { e.setFail("update", 1) }, intentRestart, nil},
		{"stop", func(_ *Service, e *fakeEngine) { e.setFail("stop", 1) }, intentStop, nil},
		{"rename", func(_ *Service, e *fakeEngine) { e.setFail("rename", 1) }, intentRename, nil},
		{"tag", func(_ *Service, e *fakeEngine) { e.setFail("tag", 1) }, intentRetag, []string{updImgNew}},
		{"tag applied but call failed", func(_ *Service, e *fakeEngine) {
			e.onTag = func(id, ref string) error {
				if id == updImgNew {
					moveTag(e, updImgNew)
					return ErrEngine
				}
				return nil
			}
		}, intentRetag, []string{jfImg}},
		{"create", func(_ *Service, e *fakeEngine) { e.setFail("create", 1) }, intentCreate, []string{updImgNew, jfImg}},
		{"created from another image", func(_ *Service, e *fakeEngine) { e.createImage = updImgOther }, intentCreate, []string{updImgNew, jfImg}},
		{"start", func(_ *Service, e *fakeEngine) { e.setFail("start", 1) }, intentStart, []string{updImgNew, jfImg}},
		{"verify", func(_ *Service, e *fakeEngine) { e.startExit = true }, intentVerify, []string{updImgNew, jfImg}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, a, _ := newUpdateService(t, nil)
				jobID, st := runUpdate(t, s, false, func() { tc.setup(s, e) })
				if *st.Outcome != OutcomeRolledBack || st.NewID != nil || len(st.Hints) != 0 {
					t.Fatalf("status = %+v", st)
				}
				assertRestored(t, e, jobID)
				if tagID(t, s) != jfImg || !slices.Equal(tagCalls(e), tc.tags) {
					t.Errorf("tag = %s, tag calls %v, want %v", tagID(t, s), tagCalls(e), tc.tags)
				}
				assertNoJournal(t, s)
				if end := a.find("apply_end"); len(end) != 1 || end[0].Step != tc.step {
					t.Errorf("apply_end = %+v", end)
				}
			})
		})
	}
}

// CU-T-12: a tag moved from outside is never overwritten (CU-9).
func TestUpdateExternalTag(t *testing.T) {
	t.Run("before apply", func(t *testing.T) {
		for _, id := range []string{updImgOther, updImgNew, ""} {
			s, e, _, _ := newUpdateService(t, nil)
			nonce := updatePreview(t, s, false).ConfirmNonce
			moveTag(e, id)
			if _, _, err := updateApply(t, s, nonce); !isCode(err, ErrCodeConflict) {
				t.Errorf("tag %.12s: apply = %v", id, err)
			}
			if len(e.callLog()) != 0 {
				t.Errorf("docker writes: %q", e.callLog())
			}
			assertNoJournal(t, s)
		}
	})
	for _, tc := range []struct {
		name, point, to string
		tags            []string
		attempted       bool
		hint            string
	}{
		{"before the tag step", "phase:" + PhaseOldRenamed, updImgOther, nil, false, ""},
		{"to the new image before the tag step", "phase:" + PhaseOldRenamed, updImgNew, nil, false, ""},
		{"between tag and create", "tagged:" + intentRetag, updImgOther, []string{updImgNew}, true, hintTagMovedExternally},
		{"during the rollback", "restore:before", updImgOther, []string{updImgNew}, true, hintTagMovedExternally},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, a, _ := newUpdateService(t, nil)
				if tc.point == "restore:before" {
					e.setFail("start", 1)
				}
				jobID, st := runUpdate(t, s, false, func() { at(s, tc.point, func() { moveTag(e, tc.to) }) })
				if *st.Outcome != OutcomeRolledBack {
					t.Fatalf("status = %+v", st)
				}
				assertRestored(t, e, jobID)
				if tagID(t, s) != tc.to || !slices.Equal(tagCalls(e), tc.tags) {
					t.Errorf("tag = %s, calls %v", tagID(t, s), tagCalls(e))
				}
				end := a.find("apply_end")
				if len(end) != 1 || end[0].TagWriteAttempted != tc.attempted {
					t.Fatalf("apply_end = %+v", end)
				}
				if tc.hint != "" && (!slices.Equal(st.Hints, []string{tc.hint}) || end[0].Severity != "warn" || !slices.Equal(end[0].Hints, st.Hints)) {
					t.Errorf("hints = %v, audit %+v", st.Hints, end[0])
				}
				assertNoJournal(t, s)
			})
		})
	}
}

// recoverAfter restarts the helper: recovery under the job lock.
func recoverAfter(t *testing.T, s *Service) {
	t.Helper()
	s.jobs.crash = nil
	s.recoverAll(t.Context())
}

// CU-T-13: a crash at every point, also inside the rollback, recovers to a
// consistent state by what Docker shows.
func TestUpdateCrashRecovery(t *testing.T) {
	forward := []string{}
	for _, i := range []string{intentRestart, intentStop, intentRename, intentRetag, intentCreate, intentStart, intentVerify} {
		forward = append(forward, "intent:"+i)
		if i != intentVerify {
			forward = append(forward, "call:"+i)
		}
	}
	forward = append(forward, "attempted:"+intentRetag, "tagged:"+intentRetag, "call:"+intentVerify,
		"phase:"+PhaseRestartDisabled, "phase:"+PhaseOldStopped, "phase:"+PhaseOldRenamed, "phase:"+PhaseNewCreated, "phase:"+PhaseNewStarted)
	applied := []string{"phase:" + PhaseVerified, "intent:" + intentCommit, "call:list_backup", "call:remove_old"}
	rollback := []string{"phase:" + PhaseRollingBack, "restore:before", "restore:after"}

	run := func(point, want string, fail bool) {
		t.Run(point, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, a, _ := newUpdateService(t, nil)
				nonce := updatePreview(t, s, false).ConfirmNonce
				if fail {
					e.setFail("start", 1) // after create: the job rolls back
				}
				hit := false
				s.jobs.crash = func(p string) bool {
					hit = hit || p == point
					return p == point
				}
				jobID, _, err := updateApply(t, s, nonce)
				if err != nil {
					t.Fatal(err)
				}
				s.Wait()
				if !hit {
					t.Fatalf("crash point %s not reached", point)
				}
				recs := journalFiles(t, s)
				if len(recs) != 1 || recs[0].Version != journalVersionUpdate || !s.Locked(jfID) {
					t.Fatalf("journal = %+v", recs)
				}
				// No tag call without a synced journal entry (CU-8).
				if len(tagCalls(e)) > 0 && !recs[0].TagWriteAttempted {
					t.Fatalf("tag call without tagWriteAttempted: %+v", recs[0])
				}
				recoverAfter(t, s)
				if len(journalFiles(t, s)) != 0 || s.Locked(jfID) {
					t.Fatalf("journal left: %+v", journalFiles(t, s))
				}
				rec := a.find("recover")
				if len(rec) != 1 || rec[0].Outcome != want || rec[0].Kind != KindUpdate || rec[0].Ref != updRef {
					t.Fatalf("recover = %+v", rec)
				}
				if want == OutcomeApplied {
					if tagID(t, s) != updImgNew || e.byName("jellyfin") == jfID {
						t.Errorf("not applied: tag %s", tagID(t, s))
					}
					return
				}
				assertRestored(t, e, jobID)
				if tagID(t, s) != jfImg {
					t.Errorf("tag = %s, want T", tagID(t, s))
				}
			})
		})
	}
	for _, p := range forward {
		run(p, OutcomeRolledBack, false)
	}
	for _, p := range applied {
		run(p, OutcomeApplied, false)
	}
	for _, p := range rollback {
		run(p, OutcomeRolledBack, true)
	}
}

// CU-T-13: special states around the journal and the tag.
func TestUpdateRecoverySpecial(t *testing.T) {
	t.Run("journal write before the tag call fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, e, _, _ := newUpdateService(t, nil)
			jobID, st := runUpdate(t, s, false, func() {
				at(s, "intent:"+intentRetag, func() {
					name := filepath.Join(s.StateDir, journalDirName, "update-"+journalFiles(t, s)[0].JobID+".json")
					if err := os.Remove(name); err != nil {
						t.Fatal(err)
					}
					if err := os.MkdirAll(filepath.Join(name, "x"), 0o700); err != nil {
						t.Fatal(err)
					}
					// The directory goes again once the rollback starts.
					s.jobs.crash = func(p string) bool {
						if p == "phase:"+PhaseRollingBack {
							_ = os.RemoveAll(name)
						}
						return false
					}
				})
			})
			if *st.Outcome != OutcomeRolledBack || len(tagCalls(e)) != 0 {
				t.Fatalf("status = %+v, tag calls %v", st, tagCalls(e))
			}
			assertRestored(t, e, jobID)
		})
	})
	t.Run("tag missing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, e, _, _ := newUpdateService(t, nil)
			e.setFail("start", 1)
			_, st := runUpdate(t, s, false, func() { at(s, "restore:before", func() { moveTag(e, "") }) })
			if *st.Outcome != OutcomeRolledBack || tagID(t, s) != jfImg {
				t.Fatalf("status = %+v, tag %s", st, tagID(t, s))
			}
		})
	})
	// CU-T-23.
	t.Run("new image pruned before create", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, e, _, _ := newUpdateService(t, nil)
			jobID, st := runUpdate(t, s, false, func() {
				at(s, "tagged:"+intentRetag, func() {
					e.mu.Lock()
					defer e.mu.Unlock()
					delete(e.images, updImgNew)
					delete(e.images, updRef)
				})
			})
			if *st.Outcome != OutcomeRolledBack || tagID(t, s) != jfImg {
				t.Fatalf("status = %+v, tag %s", st, tagID(t, s))
			}
			assertRestored(t, e, jobID)
			assertNoJournal(t, s)
		})
	})
	t.Run("old tag image pruned", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, e, a, _ := newUpdateService(t, nil)
			e.setFail("start", 1)
			_, st := runUpdate(t, s, false, func() {
				at(s, "restore:before", func() {
					e.mu.Lock()
					defer e.mu.Unlock()
					delete(e.images, jfImg)
				})
			})
			if *st.Outcome != OutcomeRolledBack || st.Message != msgTagNotRestored || !slices.Equal(st.Hints, []string{hintTagRestoreFailed}) {
				t.Fatalf("status = %+v", st)
			}
			if end := a.find("apply_end"); len(end) != 1 || end[0].Severity != "warn" || end[0].TagRestored {
				t.Errorf("apply_end = %+v", end)
			}
			assertNoJournal(t, s) // no hanging journal
		})
	})
	// restore_tag runs after restore_restart or start_old failed, not after
	// check_old.
	for _, tc := range []struct {
		name string
		seam func(e *fakeEngine)
		tag  string
	}{
		{"restore_restart fails", func(e *fakeEngine) { e.setFail("update", 1+rollbackRetries) }, jfImg},
		{"start_old fails", func(e *fakeEngine) { e.setFail("start", 1+rollbackRetries) }, jfImg},
		{"check_old fails", func(e *fakeEngine) {
			e.mu.Lock()
			defer e.mu.Unlock()
			delete(e.containers, jfID)
		}, updImgNew},
		{"tag cannot be restored", func(e *fakeEngine) { e.setFail("tag", 1+rollbackRetries) }, updImgNew},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, _, _ := newUpdateService(t, nil)
				e.setFail("start", 1)
				_, st := runUpdate(t, s, false, func() {
					at(s, "phase:"+PhaseRollingBack, func() {
						tc.seam(e)
					})
				})
				want := OutcomeRollbackFailed
				if *st.Outcome != want || tagID(t, s) != tc.tag {
					t.Fatalf("status = %+v, tag %s", st, tagID(t, s))
				}
				recs := journalFiles(t, s)
				if len(recs) != 1 || recs[0].Outcome != OutcomeRollbackFailed || !recs[0].TagWriteAttempted || !s.Locked(jfID) {
					t.Fatalf("journal = %+v", recs)
				}
			})
		})
	}
	t.Run("repeated recovery restores the tag", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, e, a, _ := newUpdateService(t, nil)
			e.setFail("start", 1)
			_, st := runUpdate(t, s, false, func() {
				at(s, "phase:"+PhaseRollingBack, func() { e.setFail("tag", 1+rollbackRetries) })
			})
			if *st.Outcome != OutcomeRollbackFailed {
				t.Fatalf("status = %+v", st)
			}
			recoverAfter(t, s)
			rec := a.find("recover")
			if tagID(t, s) != jfImg || len(rec) != 1 || !rec[0].TagRestored || len(journalFiles(t, s)) != 0 {
				t.Errorf("tag %s, recover %+v", tagID(t, s), rec)
			}
		})
	})
}

// CU-T-15: version 4 is validated strictly; no cross combination loads.
func TestUpdateJournal(t *testing.T) {
	valid := func() *JournalRecord {
		r := validRecord()
		r.Version, r.Kind = journalVersionUpdate, KindUpdate
		r.TagRef, r.TagOldID, r.TagNewID = updRef, updImgOther, r.ImageID
		r.Phase, r.Intent, r.TagWriteAttempted = PhaseOldRenamed, intentRetag, false
		return r
	}
	b, err := json.Marshal(valid())
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseJournal(b)
	if err != nil {
		t.Fatal(err)
	}
	if name := r.fileName(); name != "update-"+r.JobID+".json" || !journalFileName(name) {
		t.Errorf("file name %q", name)
	}
	for name, edit := range map[string]func(r *JournalRecord){
		"v1 with tag":          func(r *JournalRecord) { r.Version, r.Kind, r.Intent = journalVersion, "", "" },
		"v1 with retag":        func(r *JournalRecord) { *r = *validRecord(); r.Intent = intentRetag },
		"v4 without kind":      func(r *JournalRecord) { r.Kind = "" },
		"no tag ref":           func(r *JournalRecord) { r.TagRef = "" },
		"untagged ref":         func(r *JournalRecord) { r.TagRef = "docker.io/library/nginx" },
		"short ref":            func(r *JournalRecord) { r.TagRef = "nginx:latest" },
		"digest ref":           func(r *JournalRecord) { r.TagRef = updPullRef },
		"tag old":              func(r *JournalRecord) { r.TagOldID = "x" },
		"tag new not image":    func(r *JournalRecord) { r.TagNewID = updImgOther },
		"attempted too early":  func(r *JournalRecord) { r.Phase, r.Intent, r.TagWriteAttempted = PhaseOldStopped, "", true },
		"created untried":      func(r *JournalRecord) { r.Phase, r.Intent = PhaseNewCreated, intentCreate },
		"retag in other phase": func(r *JournalRecord) { r.Phase = PhasePrepared },
		"version 5":            func(r *JournalRecord) { r.Version = 5 },
		"create with tag": func(r *JournalRecord) {
			*r = *validCreateRecord()
			r.TagRef = updRef
		},
	} {
		c := valid()
		edit(c)
		b, _ := json.Marshal(c)
		if _, err := ParseJournal(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A v4 record under another file name fails the whole directory.
	s, _, _ := newJobService(t, "")
	writeJournal(t, s.StateDir, jfID+".json", valid())
	if _, err := s.store().journals(); !errors.Is(err, ErrJournal) {
		t.Errorf("foreign file name: %v", err)
	}
}

// CU-T-17: a nonce is valid for its own kind only.
func TestUpdateNonceKinds(t *testing.T) {
	s, e, _, _ := newUpdateService(t, nil)
	upd := updatePreview(t, s, false).ConfirmNonce
	if _, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: upd, ConfirmName: "jellyfin"}); !isCode(err, ErrCodeDenied) {
		t.Errorf("update nonce for edit apply: %v", err)
	}
	s2, _, _ := newJobService(t, "")
	edit := previewFor(t, s2, false, nil)
	if _, _, err := updateApply(t, s2, edit); !isCode(err, ErrCodeDenied) {
		t.Errorf("edit nonce for update apply: %v", err)
	}
	for _, kind := range []string{KindEdit, KindCreate, KindStack} {
		n, _, err := s.Nonces.Issue(&Plan{Kind: kind, User: "anna", GrantHash: testGrant, ContainerID: jfID}, s.now())
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := updateApply(t, s, n); !isCode(err, ErrCodeDenied) {
			t.Errorf("%s nonce for update apply: %v", kind, err)
		}
		n = updatePreview(t, s, false).ConfirmNonce
		if _, err := s.Nonces.Take(n, "anna", testGrant, kind, jfID, s.now()); err == nil {
			t.Errorf("update nonce accepted as %s", kind)
		}
	}
	if len(e.callLog()) != 0 {
		t.Errorf("docker writes: %q", e.callLog())
	}
}

// §4.2: an edit that keeps the reference warns when the tag has moved.
func TestEditWarnsImageTagMoved(t *testing.T) {
	s, e := newTestService(t)
	req := previewReq(t, s, func(sp *EditSpec) { sp.Env = []EnvVar{{"TZ", "UTC"}} })
	res, _, err := s.Preview(t.Context(), "anna", testGrant, jfID, req)
	if err != nil || slices.Contains(res.Warnings, WarnImageTagMoved) {
		t.Fatalf("preview = %v %v", err, res.Warnings)
	}
	e.images["jellyfin/jellyfin:10.10"] = e.images["jellyfin/jellyfin:10.11"]
	res, _, err = s.Preview(t.Context(), "anna", testGrant, jfID, req)
	if err != nil || !slices.Contains(res.Warnings, WarnImageTagMoved) {
		t.Fatalf("preview after move = %v %+v", err, res)
	}
}

// CU-T-20: a tag that names neither the running nor the new image is shown
// before it is moved.
func TestUpdatePreviewTagPointsElsewhere(t *testing.T) {
	s, e, _, _ := newUpdateService(t, nil)
	moveTag(e, updImgOther)
	res := updatePreview(t, s, false)
	if !slices.Contains(res.Warnings, WarnTagPointsElsewhere) || res.Update.TagImageID != updImgOther {
		t.Errorf("preview = %v %+v", res.Warnings, res.Update)
	}
}

func FuzzDecodeUpdatePreview(f *testing.F) {
	f.Add([]byte(`{"remoteDigest":"` + updDigest + `","waitSeconds":30,"keepBackup":true}`))
	f.Add([]byte(`{"remoteDigest":null}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		req, err := DecodeUpdatePreview(bytes.NewReader(b))
		if err == nil && (!reImageID.MatchString(req.RemoteDigest)) {
			t.Fatalf("accepted %+v", req)
		}
	})
}
