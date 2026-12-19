package dockeredit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Tests of the remove operations (container-remove spec §15, RT-n).

var (
	rmCall   = "DELETE /v1.44/containers/" + jfID + "?force=false&v=false"
	otherID  = strings.Repeat("f", 64)
	thirdID  = strings.Repeat("9", 64)
	rmLabel  = "AAAAAAAAAAAAAAAAAAAAAA" // job label value of the fixture
	rmWarnOK = []string{WarnAnonymousOrphaned, WarnRestartPolicySet}
)

// newRemoveService returns an opened service whose fixture container is
// stopped (exited, code 0).
func newRemoveService(t *testing.T) (*Service, *fakeEngine, *auditLog) {
	t.Helper()
	s, e, a := newJobService(t, "")
	stoppedJellyfin(t, e, func(m map[string]any) {
		m["State"].(map[string]any)["FinishedAt"] = "2026-11-28T09:58:12.5Z"
	})
	return s, e, a
}

// editDoc changes the stored inspect document of id.
func editDoc(t *testing.T, e *fakeEngine, id string, edit func(m map[string]any)) {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	m, err := e.doc(id)
	if err != nil {
		t.Fatal(err)
	}
	edit(m)
	e.put(id, m)
}

func mustPreview(t *testing.T, s *Service) *RemovePreviewResult {
	t.Helper()
	res, ev, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID)
	if err != nil {
		t.Fatalf("RemovePreview: %v (audit %+v)", err, ev)
	}
	return res
}

func removeWith(t *testing.T, s *Service, nonce, name string) (*AuditEvent, error) {
	t.Helper()
	return s.Remove(t.Context(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: name})
}

func errCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func rawRemoves(e *fakeEngine) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.rawRemoves)
}

// RT-1, RT-23 (via fake), RT-29: the whole flow on a stopped container.
func TestRemoveFlow(t *testing.T) {
	s, e, a := newRemoveService(t)
	res := mustPreview(t, s)
	if res.ConfirmName != "jellyfin" || res.Name != "jellyfin" || res.ID != jfID || res.State != "exited" ||
		res.ImageID != jfImg || res.Image != "jellyfin/jellyfin:10.10" || !res.DockpitManaged || res.Backup != nil {
		t.Errorf("preview header = %+v", res)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 || res.FinishedAt != "2026-11-28T09:58:12Z" || res.CreatedAt != "2026-11-01T10:00:00Z" {
		t.Errorf("preview times = exit %v finished %q created %q", res.ExitCode, res.FinishedAt, res.CreatedAt)
	}
	imp := res.Impact
	if len(imp.BindMounts) != 1 || imp.BindMounts[0] != (RemoveBind{"/srv/media", "/media", true}) ||
		len(imp.NamedVolumes) != 1 || imp.NamedVolumes[0] != (RemoveVolume{"jf-config", "/config"}) ||
		len(imp.AnonymousVolumes) != 1 || imp.AnonymousVolumes[0] != (RemoveVolume{strings.Repeat("7", 64), "/cache"}) {
		t.Errorf("impact mounts = %+v", imp)
	}
	if len(imp.Networks) != 1 || imp.Networks[0] != (RemoveNetwork{"bridge", strings.Repeat("c", 64)}) || len(imp.Dependents) != 0 {
		t.Errorf("impact networks = %+v dependents %v", imp.Networks, imp.Dependents)
	}
	// The fake reports no SizeRw: writable_layer_unknown.
	want := []string{WarnWritableLayerUnknown, WarnAnonymousOrphaned, WarnRestartPolicySet}
	if !slices.Equal(res.Warnings, want) {
		t.Errorf("warnings = %v, want %v", res.Warnings, want)
	}
	if !slices.Equal(res.Calls, []string{rmCall}) {
		t.Errorf("calls = %q", res.Calls)
	}
	body, _ := json.Marshal(res)
	for _, leak := range []string{"org.opencontainers", `"app"`, `"media"`, rmLabel} {
		if strings.Contains(string(body), leak) {
			t.Errorf("preview leaks %q: %s", leak, body)
		}
	}
	pev := a.find("remove_preview")
	if len(pev) != 0 {
		t.Error("preview audited through the async sink")
	}

	sawStart := false
	e.onRemove = func(context.Context, string) error {
		sawStart = len(a.find("remove_start")) == 1
		return nil
	}
	ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if !sawStart {
		t.Error("remove_start not audited before the Docker call (RM-2)")
	}
	if got := rawRemoves(e); !slices.Equal(got, res.Calls) {
		t.Errorf("Docker saw %q, preview showed %q (RM-3)", got, res.Calls)
	}
	for _, c := range e.callLog() {
		if strings.HasPrefix(c, "remove ") {
			t.Errorf("ContainerRemove used by the remove operation: %q", c)
		}
	}
	if e.view(jfID) != nil {
		t.Error("container still there")
	}
	if ev.Operation != "remove" || ev.Kind != KindRemove || ev.Outcome != RemoveOutcomeRemoved || ev.Name != "jellyfin" ||
		ev.ImageOld != "jellyfin/jellyfin:10.10" || ev.ImageIDOld != jfImg || ev.Note != "" {
		t.Errorf("end event = %+v", ev)
	}
	wantMounts := []AuditMount{{"volume", "jf-config", "/config"}, {"anon", strings.Repeat("7", 64), "/cache"}, {"bind", "/srv/media", "/media"}}
	slices.SortFunc(wantMounts, func(x, y AuditMount) int { return strings.Compare(x.Target, y.Target) })
	if !slices.Equal(ev.Mounts, wantMounts) {
		t.Errorf("audit mounts = %+v, want %+v (RM-17)", ev.Mounts, wantMounts)
	}
	st := a.find("remove_start")
	if len(st) != 1 || st[0].Outcome != "started" || st[0].Kind != KindRemove || !slices.Equal(st[0].Mounts, wantMounts) ||
		!slices.Equal(st[0].Codes, rmWarnOK) {
		t.Errorf("remove_start = %+v", st)
	}
	if s.Locked(jfID) || !s.jobs.run.TryLock() {
		t.Fatal("locks not released")
	}
	s.jobs.run.Unlock()
}

// RT-23: the raw request line of the HTTP engine equals the preview line,
// byte for byte, and the status codes map as specified.
func TestRemoveGoldenRawURL(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	status := http.StatusNoContent
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		code := status
		mu.Unlock()
		if code != http.StatusNoContent {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			fmt.Fprint(w, `{"message":"You cannot remove a running container \u001b[31m`+strings.Repeat("x", 600)+`"}`)
			return
		}
		w.WriteHeader(code)
	}))
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	eng := NewHTTPEngine(sock)

	line, err := RemoveCallLine(jfID)
	if err != nil || line != rmCall {
		t.Fatalf("RemoveCallLine = %q, %v", line, err)
	}
	tests := []struct {
		status int
		want   error
	}{
		{http.StatusNoContent, nil},
		{http.StatusNotFound, ErrNotFound},
		{http.StatusConflict, ErrConflict},
		{http.StatusBadRequest, ErrStatus},
		{http.StatusInternalServerError, ErrStatus},
	}
	for _, tt := range tests {
		mu.Lock()
		status, seen = tt.status, nil
		mu.Unlock()
		err := eng.ContainerRemoveKeepVolumes(t.Context(), jfID)
		if (tt.want == nil) != (err == nil) || (tt.want != nil && !errors.Is(err, tt.want)) {
			t.Errorf("status %d: err = %v, want %v", tt.status, err, tt.want)
		}
		if err != nil && (strings.Contains(err.Error(), "\x1b") || len(err.Error()) > 700) {
			t.Errorf("status %d: raw Docker text not sanitised: %q", tt.status, err)
		}
		mu.Lock()
		if !slices.Equal(seen, []string{line}) {
			t.Errorf("status %d: Docker saw %q, preview line %q", tt.status, seen, line)
		}
		mu.Unlock()
	}
	// An invalid ID never reaches Docker.
	mu.Lock()
	seen = nil
	mu.Unlock()
	for _, id := range []string{"jellyfin", jfID[:12], strings.ToUpper(jfID), jfID + "a", "../" + jfID[3:]} {
		if err := eng.ContainerRemoveKeepVolumes(t.Context(), id); !errors.Is(err, ErrInvalidID) {
			t.Errorf("ContainerRemoveKeepVolumes(%q) = %v, want ErrInvalidID (RC-7)", id, err)
		}
		if _, err := RemoveCallLine(id); err == nil {
			t.Errorf("RemoveCallLine(%q) = nil error", id)
		}
	}
	if len(seen) != 0 {
		t.Errorf("invalid IDs reached Docker: %q", seen)
	}
}

// RT-2, RT-3: only exited, created and dead are removable.
func TestRemoveStates(t *testing.T) {
	tests := []struct {
		name   string
		state  map[string]any
		ok     bool
		report string
	}{
		{"running", map[string]any{"Status": "running", "Running": true}, false, "running"},
		{"paused", map[string]any{"Status": "paused", "Running": true, "Paused": true}, false, "paused"},
		{"restarting", map[string]any{"Status": "restarting", "Running": true, "Restarting": true}, false, "restarting"},
		{"removing", map[string]any{"Status": "removing"}, false, "removing"},
		{"exited but flagged running", map[string]any{"Status": "exited", "Running": true}, false, "running"},
		{"unknown status", map[string]any{"Status": "weird"}, false, ""},
		{"unknown status with markup", map[string]any{"Status": "<b>x y</b>"}, false, ""},
		{"created", map[string]any{"Status": "created"}, true, ""},
		{"dead", map[string]any{"Status": "dead", "Dead": true}, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, e, _ := newRemoveService(t)
			editDoc(t, e, jfID, func(m map[string]any) {
				st := m["State"].(map[string]any)
				st["Running"], st["Paused"], st["Restarting"] = false, false, false
				for k, v := range tt.state {
					st[k] = v
				}
			})
			res, ev, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID)
			if tt.ok {
				if err != nil {
					t.Fatalf("preview: %v", err)
				}
				if res.ExitCode != nil {
					t.Errorf("exitCode set for state %s", res.State)
				}
				if _, err := removeWith(t, s, res.ConfirmNonce, "jellyfin"); err != nil {
					t.Errorf("remove: %v", err)
				}
				return
			}
			var re *Error
			if !errors.As(err, &re) || re.Code != ErrCodeNotStopped || re.State != tt.report {
				t.Fatalf("preview err = %#v, want container_not_stopped state %q", err, tt.report)
			}
			// RC-8: the audit code never carries Docker text.
			wantCode := "state_" + tt.state["Status"].(string)
			if !slices.Contains(dockerStates, tt.state["Status"].(string)) {
				wantCode = CodeStateOther
			}
			if ev.Outcome != "not_stopped" || !slices.Contains(ev.Codes, wantCode) {
				t.Errorf("audit = %+v", ev)
			}
			if len(rawRemoves(e)) != 0 {
				t.Error("DELETE sent")
			}
		})
	}
}

// RT-4, RT-30: shared stack detection.
func TestStackManaged(t *testing.T) {
	tests := []struct {
		labels  map[string]string
		code    string
		project string
	}{
		{map[string]string{"com.docker.compose.project": "media"}, CodeComposeManaged, "media"},
		{map[string]string{"com.docker.compose.project": ""}, CodeComposeManaged, ""},
		{map[string]string{"com.docker.compose.project": "Media!"}, CodeComposeManaged, ""},
		{map[string]string{"com.docker.compose.project": "media", "com.docker.compose.oneoff": "True"}, CodeComposeManaged, "media"},
		{map[string]string{"com.docker.compose.project": "x", "com.docker.swarm.task": "t"}, CodeComposeManaged, "x"},
		{map[string]string{"com.docker.swarm.service.id": "abc"}, CodeSwarmManaged, ""},
		{map[string]string{"com.docker.swarm.task": ""}, CodeSwarmManaged, ""},
		{map[string]string{"com.docker.stack.namespace": "media"}, CodeSwarmManaged, ""},
		{map[string]string{"com.docker.compose.oneoff": "True"}, "", ""},
		{map[string]string{"app": "media"}, "", ""},
		{nil, "", ""},
	}
	for _, tt := range tests {
		code, project, ok := StackManaged(tt.labels)
		if code != tt.code || project != tt.project || ok != (tt.code != "") {
			t.Errorf("StackManaged(%v) = %q, %q, %v; want %q, %q", tt.labels, code, project, ok, tt.code, tt.project)
		}
		if tt.code == "" {
			continue
		}
		s, e, _ := newRemoveService(t)
		editDoc(t, e, jfID, func(m map[string]any) {
			labels := map[string]any{}
			for k, v := range tt.labels {
				labels[k] = v
			}
			m["Config"].(map[string]any)["Labels"] = labels
		})
		_, ev, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID)
		var re *Error
		if !errors.As(err, &re) || re.Code != ErrCodeRemoveRefused || len(re.Violations) != 1 ||
			re.Violations[0] != (Violation{Code: tt.code, Project: tt.project}) {
			t.Errorf("preview %v: err = %#v", tt.labels, err)
		}
		if ev.Outcome != "refused" || !slices.Equal(ev.Codes, []string{tt.code}) {
			t.Errorf("preview %v: audit = %+v", tt.labels, ev)
		}
		if b, _ := json.Marshal(ev); strings.Contains(string(b), `"media"`) || strings.Contains(string(b), "Media!") {
			t.Errorf("project name in the audit (RM-4): %s", b)
		}
	}
}

// RT-5: locks.
func TestRemoveLocks(t *testing.T) {
	tests := []struct {
		name  string
		setup func(s *Service, e *fakeEngine)
		code  string
	}{
		{"ID in the lock set", func(s *Service, _ *fakeEngine) { s.lockIDs(jfID) }, ErrCodeEditInProgress},
		{"job label of an open journal", func(s *Service, _ *fakeEngine) { s.lockJob(rmLabel) }, ErrCodeEditInProgress},
		{"journal broken", func(s *Service, _ *fakeEngine) {
			s.jobs.mu.Lock()
			s.jobs.broken = true
			s.jobs.mu.Unlock()
		}, ErrCodeBusy},
		{"lock inspect fails", func(s *Service, e *fakeEngine) {
			s.lockJob("BBBBBBBBBBBBBBBBBBBBBB")
			n := 0
			s.Engine = &hookEngine{fakeEngine: e, inspect: func(context.Context, string) error {
				if n++; n == 2 { // 1: removeInspect, 2: LockedContainer
					return ErrEngine
				}
				return nil
			}}
		}, ErrCodeEditInProgress},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, e, _ := newRemoveService(t)
			tt.setup(s, e)
			_, ev, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID)
			if errCode(err) != tt.code {
				t.Fatalf("preview err = %v, want %s", err, tt.code)
			}
			if tt.code == ErrCodeEditInProgress && ev.Outcome != "locked" {
				t.Errorf("preview outcome = %q", ev.Outcome)
			}
		})
	}
	t.Run("remove of a locked ID", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		res := mustPreview(t, s)
		s.lockIDs(jfID) // a job locked it meanwhile
		ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
		if errCode(err) != ErrCodeEditInProgress || ev.Outcome != "locked" || len(rawRemoves(e)) != 0 {
			t.Fatalf("remove = %v, %+v", err, ev)
		}
		// RT-28: the job's lock stays.
		if !s.Locked(jfID) {
			t.Error("remove released a lock it did not set (RM-8)")
		}
	})
	t.Run("remove with broken journal after Take", func(t *testing.T) {
		s, _, _ := newRemoveService(t)
		res := mustPreview(t, s)
		s.jobs.mu.Lock()
		s.jobs.broken = true
		s.jobs.mu.Unlock()
		if _, err := removeWith(t, s, res.ConfirmNonce, "jellyfin"); errCode(err) != ErrCodeBusy {
			t.Fatalf("remove = %v", err)
		}
		if _, err := removeWith(t, s, res.ConfirmNonce, "jellyfin"); errCode(err) != ErrCodeDenied {
			t.Errorf("nonce not consumed before the state check: %v", err)
		}
	})
}

// RT-6: the job lock is held by another operation.
func TestRemoveJobLockBusy(t *testing.T) {
	s, e, _ := newRemoveService(t)
	res := mustPreview(t, s)
	s.jobs.run.Lock()
	ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
	s.jobs.run.Unlock()
	if errCode(err) != ErrCodeBusy || ev.Outcome != "busy" || len(rawRemoves(e)) != 0 {
		t.Fatalf("remove = %v, %+v", err, ev)
	}
	if _, err := removeWith(t, s, res.ConfirmNonce, "jellyfin"); errCode(err) != ErrCodeDenied {
		t.Errorf("nonce survived a busy remove: %v", err)
	}
}

// RT-7: the nonce is bound and single-use.
func TestRemoveNonce(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	otherGrant := sha256.Sum256([]byte("other"))
	tests := []struct {
		name string
		run  func(t *testing.T, s *Service, nonce string) error
		// foreign: the test used another nonce; the remove nonce stays.
		foreign bool
	}{
		{"expired", func(t *testing.T, s *Service, nonce string) error {
			s.Now = func() time.Time { return now.Add(NonceTTL + time.Second) }
			_, err := removeWith(t, s, nonce, "jellyfin")
			return err
		}, false},
		{"other user", func(t *testing.T, s *Service, nonce string) error {
			_, err := s.Remove(t.Context(), "bert", testGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin"})
			return err
		}, false},
		{"other token", func(t *testing.T, s *Service, nonce string) error {
			_, err := s.Remove(t.Context(), "anna", otherGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin"})
			return err
		}, false},
		{"other ID", func(t *testing.T, s *Service, nonce string) error {
			_, err := s.Remove(t.Context(), "anna", testGrant, otherID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin"})
			return err
		}, false},
		{"edit nonce", func(t *testing.T, s *Service, _ string) error {
			n, _, _ := s.Nonces.Issue(&Plan{Kind: KindEdit, User: "anna", GrantHash: testGrant, ContainerID: jfID, Name: "jellyfin"}, now)
			_, err := removeWith(t, s, n, "jellyfin")
			if _, terr := s.Nonces.Take(n, "anna", testGrant, KindEdit, jfID, now); terr == nil {
				t.Error("edit nonce survived the remove attempt")
			}
			return err
		}, true},
		{"create nonce", func(t *testing.T, s *Service, _ string) error {
			n, _, _ := s.Nonces.Issue(&Plan{Kind: KindCreate, User: "anna", GrantHash: testGrant, Name: "jellyfin"}, now)
			_, err := removeWith(t, s, n, "jellyfin")
			return err
		}, true},
		{"second use", func(t *testing.T, s *Service, nonce string) error {
			if _, err := removeWith(t, s, nonce, "Jellyfin"); errCode(err) != ErrCodeDenied {
				t.Fatalf("first use: %v", err)
			}
			_, err := removeWith(t, s, nonce, "jellyfin")
			return err
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, e, _ := newRemoveService(t)
			s.Now = func() time.Time { return now }
			res := mustPreview(t, s)
			if err := tt.run(t, s, res.ConfirmNonce); errCode(err) != ErrCodeDenied {
				t.Fatalf("err = %v, want denied", err)
			}
			if len(rawRemoves(e)) != 0 {
				t.Error("DELETE sent")
			}
			s.Now = func() time.Time { return now }
			if tt.foreign {
				return
			}
			if _, err := removeWith(t, s, res.ConfirmNonce, "jellyfin"); errCode(err) != ErrCodeDenied {
				t.Errorf("nonce still valid afterwards: %v", err)
			}
		})
	}
	t.Run("a remove nonce is no edit nonce", func(t *testing.T) {
		s, _, _ := newRemoveService(t)
		res := mustPreview(t, s)
		if _, err := s.Nonces.Take(res.ConfirmNonce, "anna", testGrant, KindEdit, jfID, time.Now()); err == nil {
			t.Error("remove nonce accepted as edit nonce")
		}
	})
}

// RT-8: the typed name must match byte for byte and is never audited.
func TestRemoveNameMismatch(t *testing.T) {
	for _, typed := range []string{" jellyfin", "jellyfin ", "Jellyfin", "/jellyfin", "JELLYFIN"} {
		s, e, _ := newRemoveService(t)
		res := mustPreview(t, s)
		ev, err := removeWith(t, s, res.ConfirmNonce, typed)
		if errCode(err) != ErrCodeDenied || ev.Outcome != "denied" || ev.Note != "name_mismatch" || len(rawRemoves(e)) != 0 {
			t.Errorf("%q: %v, %+v", typed, err, ev)
		}
		b, _ := json.Marshal(ev)
		if strings.Contains(string(b), `"`+typed+`"`) && typed != "jellyfin" {
			t.Errorf("%q: typed name in the audit: %s", typed, b)
		}
	}
}

// RT-9: changes between preview and remove.
func TestRemoveTOCTOU(t *testing.T) {
	tests := []struct {
		name    string
		change  func(t *testing.T, e *fakeEngine)
		code    string
		outcome string
	}{
		{"started and stopped again", func(t *testing.T, e *fakeEngine) {
			editDoc(t, e, jfID, func(m map[string]any) { m["State"].(map[string]any)["StartedAt"] = "2026-11-28T10:01:00Z" })
		}, ErrCodeConflict, "conflict"},
		{"renamed", func(t *testing.T, e *fakeEngine) {
			editDoc(t, e, jfID, func(m map[string]any) { m["Name"] = "/jellyfin2" })
		}, ErrCodeConflict, "conflict"},
		{"label changed", func(t *testing.T, e *fakeEngine) {
			editDoc(t, e, jfID, func(m map[string]any) { m["Config"].(map[string]any)["Labels"] = map[string]any{"x": "y"} })
		}, ErrCodeConflict, "conflict"},
		{"removed and recreated with the same name", func(t *testing.T, e *fakeEngine) {
			e.mu.Lock()
			doc := e.containers[jfID]
			delete(e.containers, jfID)
			e.containers[otherID] = []byte(strings.ReplaceAll(string(doc), jfID, otherID))
			e.mu.Unlock()
		}, ErrCodeNotFound, RemoveOutcomeAlreadyGone},
		{"started", func(t *testing.T, e *fakeEngine) {
			editDoc(t, e, jfID, func(m map[string]any) {
				st := m["State"].(map[string]any)
				st["Status"], st["Running"] = "running", true
			})
		}, ErrCodeConflict, "conflict"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, e, _ := newRemoveService(t)
			res := mustPreview(t, s)
			tt.change(t, e)
			ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
			if errCode(err) != tt.code || ev.Outcome != tt.outcome || len(rawRemoves(e)) != 0 {
				t.Fatalf("remove = %v, %+v", err, ev)
			}
		})
	}
}

// RT-10 and Docker errors.
func TestRemoveDockerAnswers(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		code    string
		outcome string
		note    string
	}{
		{"409: started from the CLI", fmt.Errorf("%w: %w: running", ErrConflict, ErrEngine), ErrCodeConflict, "conflict", "docker_conflict"},
		{"500", fmt.Errorf("%w: %w: status 500", ErrStatus, ErrEngine), ErrCodeDockerError, "docker_error", ""},
		{"404", fmt.Errorf("%w: gone", ErrNotFound), ErrCodeNotFound, RemoveOutcomeAlreadyGone, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, e, _ := newRemoveService(t)
			res := mustPreview(t, s)
			e.onRemove = func(context.Context, string) error { return tt.err }
			ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
			if errCode(err) != tt.code || ev.Outcome != tt.outcome || ev.Note != tt.note {
				t.Fatalf("remove = %v, %+v", err, ev)
			}
		})
	}
}

// RT-11: DELETE hangs; the inspect after it decides.
func TestRemoveTimeout(t *testing.T) {
	tests := []struct {
		name    string
		after   func(s *Service, e *fakeEngine) // runs while DELETE hangs
		code    string
		outcome string
		note    string
	}{
		{"gone after all", func(_ *Service, e *fakeEngine) {
			e.mu.Lock()
			delete(e.containers, jfID)
			e.mu.Unlock()
		}, "", RemoveOutcomeRemoved, "verified_after_timeout"},
		{"still removing", func(_ *Service, e *fakeEngine) {
			e.mu.Lock()
			m, _ := e.doc(jfID)
			m["State"].(map[string]any)["Status"] = "removing"
			e.put(jfID, m)
			e.mu.Unlock()
		}, ErrCodeRemoveTimeout, "timeout", "removal_in_progress"},
		{"still there", func(*Service, *fakeEngine) {}, ErrCodeRemoveTimeout, "timeout", ""},
		{"inspect fails", func(_ *Service, e *fakeEngine) {
			e.mu.Lock()
			e.down = true
			e.mu.Unlock()
		}, ErrCodeRemoveTimeout, "timeout", "outcome_unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, _ := newRemoveService(t)
				res := mustPreview(t, s)
				e.onRemove = func(ctx context.Context, _ string) error {
					tt.after(s, e)
					<-ctx.Done()
					return fmt.Errorf("%w: DELETE: %w", ErrEngine, ctx.Err())
				}
				began := time.Now()
				ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
				took := time.Since(began)
				if errCode(err) != tt.code || ev.Outcome != tt.outcome || ev.Note != tt.note {
					t.Fatalf("remove = %v, %+v", err, ev)
				}
				if took < removeCallTimeout || took > RemoveBudget {
					t.Errorf("remove took %v", took)
				}
			})
		})
	}
}

// RT-12: a client that gives up does not cancel DELETE.
func TestRemoveClientCancel(t *testing.T) {
	s, e, a := newRemoveService(t)
	res := mustPreview(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	var callErr error
	e.onRemove = func(c context.Context, _ string) error {
		cancel()
		callErr = c.Err()
		return nil
	}
	ev, err := s.Remove(ctx, "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: res.ConfirmNonce, ConfirmName: "jellyfin"})
	if err != nil || callErr != nil || ev.Outcome != RemoveOutcomeRemoved {
		t.Fatalf("remove = %v, call ctx %v, %+v", err, callErr, ev)
	}
	if len(a.find("remove_start")) != 1 {
		t.Error("remove_start missing")
	}
}

func readBackups(t *testing.T, s *Service) []BackupEntry {
	t.Helper()
	list, err := s.store().backups()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// RT-13, RT-14: backups.json.
func TestRemoveBackups(t *testing.T) {
	keep := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	asBackup := entry(jfID, otherID, "jellyfin", keep)
	other := entry(otherID, thirdID, "web", keep)
	late := entry(thirdID, strings.Repeat("8", 64), "db", keep)

	t.Run("is_backup: only its entry goes, read fresh", func(t *testing.T) {
		s, _, a := newRemoveService(t)
		if err := s.store().putBackups([]BackupEntry{asBackup, other}); err != nil {
			t.Fatal(err)
		}
		res := mustPreview(t, s)
		if !slices.Contains(res.Warnings, WarnIsBackup) || res.Backup == nil || res.Backup.OriginalName != "jellyfin" || !res.Backup.KeepUntil.Equal(keep) {
			t.Fatalf("preview = %+v %v", res.Backup, res.Warnings)
		}
		// Changed between preview and remove: the change stays.
		if err := s.store().putBackups([]BackupEntry{asBackup, other, late}); err != nil {
			t.Fatal(err)
		}
		ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
		if err != nil || ev.Note != "" || ev.BackupName != asBackup.BackupName {
			t.Fatalf("remove = %v, %+v", err, ev)
		}
		got := readBackups(t, s)
		if len(got) != 2 || got[0].BackupID != otherID || got[1].BackupID != thirdID {
			t.Errorf("backups after remove = %+v", got)
		}
		if st := a.find("remove_start"); len(st) != 1 || !slices.Contains(st[0].Codes, WarnIsBackup) {
			t.Errorf("remove_start = %+v", st)
		}
	})
	t.Run("read error: nothing written", func(t *testing.T) {
		s, _, _ := newRemoveService(t)
		if err := s.store().putBackups([]BackupEntry{asBackup}); err != nil {
			t.Fatal(err)
		}
		res := mustPreview(t, s)
		path := filepath.Join(s.StateDir, backupsFileName)
		if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
		if err != nil || ev.Outcome != RemoveOutcomeRemoved || ev.Note != "backup_list_stale" {
			t.Fatalf("remove = %v, %+v", err, ev)
		}
		if b, _ := os.ReadFile(path); string(b) != "{broken" {
			t.Errorf("unreadable list was rewritten: %q", b)
		}
	})
	t.Run("write error", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes despite chmod 0500")
		}
		s, _, _ := newRemoveService(t)
		if err := s.store().putBackups([]BackupEntry{asBackup}); err != nil {
			t.Fatal(err)
		}
		res := mustPreview(t, s)
		if err := os.Chmod(s.StateDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(s.StateDir, 0o700) })
		ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
		if err != nil || ev.Outcome != RemoveOutcomeRemoved || ev.Note != "backup_list_stale" {
			t.Fatalf("remove = %v, %+v", err, ev)
		}
	})
	t.Run("newId of a backup: warning, entry kept", func(t *testing.T) {
		s, _, _ := newRemoveService(t)
		orphan := entry(otherID, jfID, "jellyfin", keep)
		if err := s.store().putBackups([]BackupEntry{orphan}); err != nil {
			t.Fatal(err)
		}
		res := mustPreview(t, s)
		if !slices.Contains(res.Warnings, WarnBackupBecomesOrphan) || res.OrphanedBackup != orphan.BackupName || res.Backup != nil {
			t.Fatalf("preview = %v %q", res.Warnings, res.OrphanedBackup)
		}
		if _, err := removeWith(t, s, res.ConfirmNonce, "jellyfin"); err != nil {
			t.Fatal(err)
		}
		if got := readBackups(t, s); len(got) != 1 || got[0] != orphan {
			t.Errorf("newId entry touched: %+v", got)
		}
	})
	t.Run("already gone: entry dropped as well", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		if err := s.store().putBackups([]BackupEntry{asBackup}); err != nil {
			t.Fatal(err)
		}
		res := mustPreview(t, s)
		e.mu.Lock()
		delete(e.containers, jfID)
		e.mu.Unlock()
		ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
		if errCode(err) != ErrCodeNotFound || ev.Outcome != RemoveOutcomeAlreadyGone {
			t.Fatalf("remove = %v, %+v", err, ev)
		}
		if got := readBackups(t, s); len(got) != 0 {
			t.Errorf("backups = %+v", got)
		}
	})
}

// RT-15: containers sharing the network namespace.
func TestRemoveDependents(t *testing.T) {
	dep := func(id, name, mode string) ContainerSummary {
		c := summary(id, name, "exited")
		c.HostConfig.NetworkMode = mode
		return c
	}
	t.Run("by id and name", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		e.list = append(e.list, dep(otherID, "vpn-client", "container:"+jfID), dep(thirdID, "sidecar", "container:jellyfin"),
			dep(strings.Repeat("8", 64), "unrelated", "container:other"), dep(jfID, "jellyfin", "container:jellyfin"))
		res := mustPreview(t, s)
		if !slices.Equal(res.Impact.Dependents, []string{"sidecar", "vpn-client"}) || !slices.Contains(res.Warnings, WarnNetworkDependents) {
			t.Errorf("dependents = %v, warnings %v", res.Impact.Dependents, res.Warnings)
		}
	})
	t.Run("list too long", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		for i := range removeListMaxEntries + 1 {
			e.list = append(e.list, summary(fmt.Sprintf("%064x", i), fmt.Sprintf("c%d", i), "exited"))
		}
		res := mustPreview(t, s)
		if !slices.Contains(res.Warnings, WarnDependentsUnknown) || len(res.Impact.Dependents) != 0 {
			t.Errorf("warnings = %v", res.Warnings)
		}
	})
	t.Run("list unreadable", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		e.listErr = ErrEngine
		res := mustPreview(t, s)
		if !slices.Contains(res.Warnings, WarnDependentsUnknown) {
			t.Errorf("warnings = %v", res.Warnings)
		}
	})
	t.Run("truncated", func(t *testing.T) {
		var list []ContainerSummary
		for i := range removeDependentsMax + 5 {
			list = append(list, dep(fmt.Sprintf("%064x", i+1), fmt.Sprintf("d%02d", i), "container:"+jfID))
		}
		names, truncated := dependentsOf(list, jfID, "jellyfin")
		if len(names) != removeDependentsMax || !truncated {
			t.Errorf("dependentsOf = %d names, truncated %v", len(names), truncated)
		}
	})
}

// RT-16: size query hangs; it is suspended for 60 s afterwards (RM-15).
func TestRemoveSizeSuspension(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		e.onSize = func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}
		began := time.Now()
		res := mustPreview(t, s)
		if took := time.Since(began); took > RemovePreviewBudget {
			t.Errorf("preview took %v", took)
		}
		if res.Impact.WritableLayerBytes != nil || !slices.Contains(res.Warnings, WarnWritableLayerUnknown) {
			t.Errorf("size = %v, warnings %v", res.Impact.WritableLayerBytes, res.Warnings)
		}
		time.Sleep(10 * time.Second) // within the suspension and the rate limit
		mustPreview(t, s)
		if e.sizeCalls != 1 {
			t.Errorf("size queried during the suspension: %d calls", e.sizeCalls)
		}
		time.Sleep(removeSizeSuspension)
		e.onSize = nil
		editDoc(t, e, jfID, func(m map[string]any) { m["SizeRw"] = 1843200 })
		res = mustPreview(t, s)
		if e.sizeCalls != 2 || res.Impact.WritableLayerBytes == nil || *res.Impact.WritableLayerBytes != 1843200 ||
			!slices.Contains(res.Warnings, WarnWritableLayerLost) {
			t.Errorf("after the suspension: calls %d, size %v, warnings %v", e.sizeCalls, res.Impact.WritableLayerBytes, res.Warnings)
		}
	})
}

func TestSizeSuspensionBounded(t *testing.T) {
	var z sizeSuspension
	now := time.Now()
	for i := range removeSizeSuspendedMaxIDs + 10 {
		z.suspend(fmt.Sprintf("%064x", i), now.Add(time.Duration(i)*time.Millisecond))
	}
	if len(z.until) != removeSizeSuspendedMaxIDs {
		t.Errorf("entries = %d", len(z.until))
	}
	if z.suspended(fmt.Sprintf("%064x", 0), now) {
		t.Error("oldest entry kept")
	}
	if !z.suspended(fmt.Sprintf("%064x", removeSizeSuspendedMaxIDs+9), now) {
		t.Error("newest entry dropped")
	}
}

// RT-18, RT-20, RT-21.
func TestRemovePreviewRejections(t *testing.T) {
	t.Run("API 1.41", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		e.version = VersionInfo{APIVersion: "1.41"}
		_, ev, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID)
		if errCode(err) != ErrCodeRemoveUnsupported || ev.Outcome != "unsupported" {
			t.Fatalf("preview = %v, %+v", err, ev)
		}
	})
	t.Run("API 1.41 at remove", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		res := mustPreview(t, s)
		e.version = VersionInfo{APIVersion: "1.41"}
		if ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin"); errCode(err) != ErrCodeRemoveUnsupported || ev.Outcome != "unsupported" {
			t.Fatalf("remove = %v, %+v", err, ev)
		}
	})
	t.Run("docker down", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		e.down = true
		if _, _, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID); errCode(err) != ErrCodeDockerUnavailable {
			t.Fatalf("preview = %v", err)
		}
	})
	t.Run("unknown container", func(t *testing.T) {
		s, _, _ := newRemoveService(t)
		if _, _, err := s.RemovePreview(t.Context(), "anna", testGrant, otherID); errCode(err) != ErrCodeNotFound {
			t.Fatalf("preview = %v", err)
		}
	})
	t.Run("unusable inspect", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		editDoc(t, e, jfID, func(m map[string]any) { m["Name"] = "/bad name" })
		if _, _, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID); errCode(err) != ErrCodeRemoveUnsupported {
			t.Fatalf("preview = %v", err)
		}
	})
	t.Run("rate: 7th preview in a minute", func(t *testing.T) {
		s, _, _ := newRemoveService(t)
		now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		for i := range previewPerMin + 1 {
			_, ev, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID)
			switch {
			case i < noncePerUser && err != nil, i == previewPerMin && (errCode(err) != ErrCodeRateLimited || ev.Outcome != "rate_limited"):
				t.Fatalf("preview %d = %v", i+1, err)
			}
		}
	})
	t.Run("parallel preview of the same user", func(t *testing.T) {
		s, _, _ := newRemoveService(t)
		release, err := s.removeGate.acquire("anna", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if _, _, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID); errCode(err) != ErrCodeRateLimited {
			t.Fatalf("preview = %v", err)
		}
		// The edit gate is a different one.
		r2, err := s.gate.acquire("anna", time.Now())
		if err != nil {
			t.Fatalf("edit gate blocked by the remove gate: %v", err)
		}
		r2()
	})
	t.Run("too many confirmations", func(t *testing.T) {
		s, _, _ := newRemoveService(t)
		for range noncePerUser {
			if _, _, err := s.Nonces.Issue(&Plan{Kind: KindEdit, User: "anna"}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := s.RemovePreview(t.Context(), "anna", testGrant, jfID); errCode(err) != ErrCodeTooManyNonces {
			t.Fatalf("preview = %v", err)
		}
	})
	for _, id := range []string{"jellyfin", jfID[:12], strings.ToUpper(jfID), jfID + "a", ""} {
		s, e, _ := newRemoveService(t)
		e.down = true // any Docker call would fail differently
		if _, _, err := s.RemovePreview(t.Context(), "anna", testGrant, id); errCode(err) != ErrCodeNotFound {
			t.Errorf("RemovePreview(%q) = %v", id, err)
		}
		if _, err := s.Remove(t.Context(), "anna", testGrant, id, &ApplyRequest{ConfirmNonce: strings.Repeat("A", 22), ConfirmName: "x"}); errCode(err) != ErrCodeNotFound {
			t.Errorf("Remove(%q) = %v", id, err)
		}
	}
}

// RT-25: budgets (the client and server parts are tested in helperapi
// and api).
func TestRemoveBudgets(t *testing.T) {
	if RemovePreviewBudget != 13*time.Second || RemovePreviewBudget >= 15*time.Second {
		t.Errorf("RemovePreviewBudget = %v", RemovePreviewBudget)
	}
	if RemoveBudget != 49*time.Second || RemoveBudget >= 55*time.Second {
		t.Errorf("RemoveBudget = %v", RemoveBudget)
	}
	if 5*time.Second+RemoveBudget+2*time.Second > 58*time.Second {
		t.Errorf("ResolveID + RemoveBudget + reserve > 58 s")
	}
}

// RT-26: a crash right after remove_start.
func TestRemoveCrashAfterStart(t *testing.T) {
	s, e, a := newRemoveService(t)
	res := mustPreview(t, s)
	s.jobs.crash = func(p string) bool { return p == removeCrashPoint }
	ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
	if !errors.Is(err, errCrash) || ev != nil {
		t.Fatalf("remove = %v, %+v", err, ev)
	}
	if len(a.find("remove_start")) != 1 || len(a.find("remove")) != 0 || len(rawRemoves(e)) != 0 {
		t.Errorf("audit start %d end %d, DELETE %q", len(a.find("remove_start")), len(a.find("remove")), rawRemoves(e))
	}
	// After a restart nothing is locked; no journal entry was written.
	s2 := &Service{Engine: e, Host: s.Host, Policy: s.Policy, StateDir: s.StateDir, Log: s.Log}
	if err := s2.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s2.Locked(jfID) || s2.LockedContainer(t.Context(), jfID) || s2.stateBroken() {
		t.Error("restarted service has the container locked")
	}
}

// RT-28: tryLockID and the release on panic.
func TestRemoveTryLockID(t *testing.T) {
	var s Service
	if !s.tryLockID(jfID) || s.tryLockID(jfID) {
		t.Fatal("tryLockID did not lock exactly once")
	}
	s.unlockIDs(jfID)

	sv, e, _ := newRemoveService(t)
	res := mustPreview(t, sv)
	e.onRemove = func(context.Context, string) error { panic("docker fake panics") }
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no panic")
			}
		}()
		removeWith(t, sv, res.ConfirmNonce, "jellyfin")
	}()
	if sv.Locked(jfID) || !sv.jobs.run.TryLock() {
		t.Fatal("locks kept after a panic")
	}
	sv.jobs.run.Unlock()
}

// RT-22 (service part) and the race cases of spec §15.
func TestRemoveConcurrency(t *testing.T) {
	t.Run("lifecycle and checked start during DELETE", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		res := mustPreview(t, s)
		inDelete, release := make(chan struct{}), make(chan struct{})
		e.onRemove = func(context.Context, string) error {
			close(inDelete)
			<-release
			return nil
		}
		done := make(chan error, 1)
		go func() {
			_, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
			done <- err
		}()
		<-inDelete
		if !s.LockedContainer(t.Context(), jfID) {
			t.Error("proxy start not refused during DELETE")
		}
		if _, _, err := s.CheckedStart(t.Context(), "anna", jfID, "start"); errCode(err) != ErrCodeBusy {
			t.Errorf("checked start during DELETE = %v", err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("same nonce twice", func(t *testing.T) {
		for range 20 {
			s, e, _ := newRemoveService(t)
			res := mustPreview(t, s)
			var ok atomic.Int32
			var wg sync.WaitGroup
			for range 2 {
				wg.Go(func() {
					_, err := s.Remove(context.Background(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: res.ConfirmNonce, ConfirmName: "jellyfin"})
					if errCode(err) != ErrCodeDenied {
						ok.Add(1)
					}
				})
			}
			wg.Wait()
			if ok.Load() != 1 || len(rawRemoves(e)) != 1 {
				t.Fatalf("Take succeeded %d times, %d DELETEs", ok.Load(), len(rawRemoves(e)))
			}
		}
	})
	t.Run("tryLockID", func(t *testing.T) {
		for range 50 {
			var s Service
			var got atomic.Int32
			var wg sync.WaitGroup
			for range 2 {
				wg.Go(func() {
					if s.tryLockID(jfID) {
						got.Add(1)
					}
				})
			}
			wg.Wait()
			if got.Load() != 1 {
				t.Fatalf("tryLockID granted %d times", got.Load())
			}
		}
	})
	t.Run("remove parallel to maintenance and checked start", func(t *testing.T) {
		s, e, _ := newRemoveService(t)
		res := mustPreview(t, s)
		e.onRemove = func(context.Context, string) error {
			if s.jobs.run.TryLock() {
				s.jobs.run.Unlock()
				t.Error("DELETE without the job lock")
			}
			return nil
		}
		var wg sync.WaitGroup
		wg.Go(func() { s.maintain(context.Background()) })
		wg.Go(func() { s.CheckedStart(context.Background(), "anna", jfID, "start") })
		wg.Go(func() {
			s.Remove(context.Background(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: res.ConfirmNonce, ConfirmName: "jellyfin"})
		})
		wg.Wait()
		if n := len(rawRemoves(e)); n > 1 {
			t.Errorf("%d DELETEs", n)
		}
	})
}

// RT-29: the audit mounts are bounded like paths.
func TestAuditMountsBound(t *testing.T) {
	var ev AuditEvent
	for i := range MaxAuditPaths + 44 {
		ev.Mounts = append(ev.Mounts, AuditMount{Kind: "bind", Source: fmt.Sprintf("/srv/%d", i), Target: fmt.Sprintf("/t/%d", i)})
	}
	ev.Mounts = append(ev.Mounts, ev.Mounts[0], AuditMount{Kind: "bind", Source: "/x"}) // duplicate, empty target
	orig := slices.Clone(ev.Mounts)
	ev.Bound()
	if len(ev.Mounts) != MaxAuditPaths || ev.MountsDropped != 44 {
		t.Errorf("mounts = %d, dropped %d", len(ev.Mounts), ev.MountsDropped)
	}
	again := ev
	again.Bound()
	if again.MountsDropped != ev.MountsDropped || len(again.Mounts) != len(ev.Mounts) {
		t.Error("Bound not idempotent for mounts")
	}
	if len(orig) != MaxAuditPaths+46 {
		t.Error("Bound changed the caller's slice")
	}

	big := AuditEvent{}
	for i := range 200 {
		big.Mounts = append(big.Mounts, AuditMount{Kind: "bind", Source: strings.Repeat("s", 1000) + fmt.Sprint(i), Target: strings.Repeat("<", 300) + fmt.Sprint(i)})
	}
	big.Bound()
	if !big.Truncated || big.MountsDropped == 0 {
		t.Errorf("oversized mounts not trimmed: truncated %v dropped %d", big.Truncated, big.MountsDropped)
	}
	if n := big.encodedSize(); n > MaxAuditEventBytes-auditLineReserve {
		t.Errorf("encoded size %d", n)
	}
	for _, m := range big.Mounts {
		if len(m.Source) > maxPathLen || len(m.Target) > maxPathLen {
			t.Fatal("mount not cut")
		}
	}
}

func TestParseRemoveInspectFingerprint(t *testing.T) {
	raw := readFixture(t, "inspect_jellyfin.json")
	in, err := ParseRemoveInspect(raw)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := in.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	// Mount order and key order do not matter.
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	mounts := m["Mounts"].([]any)
	slices.Reverse(mounts)
	re, _ := json.Marshal(m)
	in2, err := ParseRemoveInspect(re)
	if err != nil {
		t.Fatal(err)
	}
	if fp2, _ := in2.Fingerprint(); fp2 != fp {
		t.Error("fingerprint depends on mount order")
	}
	// Each covered field changes it.
	for _, edit := range []func(in *RemoveInspect){
		func(in *RemoveInspect) { in.Created = "x" },
		func(in *RemoveInspect) { in.Image = "x" },
		func(in *RemoveInspect) { in.State.FinishedAt = "x" },
		func(in *RemoveInspect) { in.RestartCount++ },
		func(in *RemoveInspect) { in.Mounts[0].RW = !in.Mounts[0].RW },
		func(in *RemoveInspect) { in.Config.Labels["app"] = "other" },
	} {
		c, _ := ParseRemoveInspect(raw)
		edit(c)
		if f, _ := c.Fingerprint(); f == fp {
			t.Error("fingerprint did not change")
		}
	}
	for _, bad := range []string{`{}`, `{"Id":"` + jfID + `","Name":"jellyfin","State":{"Status":"exited"}}`,
		`{"Id":"x","Name":"/a","State":{"Status":"exited"}}`, `[]`, `{"Id":"` + jfID + `","Name":"/a","State":{}}`,
		strings.Repeat(" ", MaxInspectSize+1)} {
		if _, err := ParseRemoveInspect([]byte(bad)); err == nil {
			t.Errorf("ParseRemoveInspect(%.40q) = nil error", bad)
		}
	}
}

func FuzzParseRemoveInspect(f *testing.F) {
	f.Add(readFixture(f, "inspect_jellyfin.json"))
	f.Add([]byte(`{"Id":"` + jfID + `","Name":"/a","State":{"Status":"exited"},"Mounts":[{"Type":"volume","Name":"` + jfID + `"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		in, err := ParseRemoveInspect(data)
		if err != nil {
			return
		}
		fp, err := in.Fingerprint()
		if err != nil {
			return
		}
		again, _ := in.Fingerprint()
		if again != fp {
			t.Fatal("fingerprint not deterministic")
		}
		rev := *in
		rev.Mounts = slices.Clone(in.Mounts)
		slices.Reverse(rev.Mounts)
		if f2, _ := rev.Fingerprint(); f2 != fp {
			t.Fatal("fingerprint depends on mount order")
		}
		in.view()
		in.Stopped()
		in.blockingState()
	})
}

func FuzzStackManaged(f *testing.F) {
	f.Add("com.docker.compose.project", "media", "app", "x")
	f.Add("com.docker.swarm.task", "", "com.docker.stack.namespace", "y")
	f.Add("com.docker.compose.project", "Media!", "com.docker.swarm.node.id", "z")
	f.Fuzz(func(t *testing.T, k1, v1, k2, v2 string) {
		labels := map[string]string{k1: v1, k2: v2}
		code, project, ok := StackManaged(labels)
		_, compose := labels["com.docker.compose.project"]
		switch {
		case compose && (code != CodeComposeManaged || !ok):
			t.Fatalf("compose label not detected: %q", code)
		case project != "" && (!ValidComposeProject(project) || code != CodeComposeManaged):
			t.Fatalf("project %q passed", project)
		case !ok && (code != "" || project != ""):
			t.Fatal("values without a finding")
		case ok && code == CodeSwarmManaged && compose:
			t.Fatal("swarm before compose")
		}
		if len(project) > 63 || strings.ContainsAny(project, "/<>\" \x00") {
			t.Fatalf("project %q", project)
		}
		// RM-18: the deciding key is a label of the input; for Swarm the
		// smallest matching one, so edit reports a deterministic path.
		code2, key, project2, ok2 := stackLabel(labels)
		if code2 != code || project2 != project || ok2 != ok {
			t.Fatalf("stackLabel = %q, %q, %v; StackManaged = %q, %q, %v", code2, project2, ok2, code, project, ok)
		}
		if _, in := labels[key]; ok && (!in || key == "") || !ok && key != "" {
			t.Fatalf("key %q not a label of %v", key, labels)
		}
		if code == CodeSwarmManaged {
			for k := range labels {
				if swarmLabelKey(k) && k < key {
					t.Fatalf("key %q, smaller swarm key %q", key, k)
				}
			}
		}
	})
}

func FuzzDependentsOf(f *testing.F) {
	f.Add("container:"+jfID, "/vpn", "jellyfin")
	f.Add("container:jellyfin", "sidecar", "jellyfin")
	f.Add("container:", "/", "")
	f.Fuzz(func(t *testing.T, mode, cname, name string) {
		c := ContainerSummary{ID: otherID, Names: []string{cname}}
		c.HostConfig.NetworkMode = mode
		names, _ := dependentsOf([]ContainerSummary{c}, jfID, name)
		for _, n := range names {
			if !reRemoveName.MatchString("/" + n) {
				t.Fatalf("invalid dependent name %q", n)
			}
		}
		if len(names) == 1 && mode != "container:"+jfID && (name == "" || mode != "container:"+name) {
			t.Fatalf("mode %q matched", mode)
		}
	})
}

func FuzzDecodeApplyRemove(f *testing.F) {
	f.Add([]byte(`{"confirmNonce":"ABCDEFGHIJKLMNOPQRSTUV","confirmName":"jellyfin"}`))
	f.Add([]byte(`{"confirmNonce":"ABCDEFGHIJKLMNOPQRSTUV","confirmName":"jellyfin","force":true}`))
	f.Add([]byte(`{"confirmNonce":"ABCDEFGHIJKLMNOPQRSTUV","confirmName":"jellyfin","v":true,"volumes":true}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		req, err := DecodeApply(strings.NewReader(string(data)))
		if err != nil {
			return
		}
		if !reJobID.MatchString(req.ConfirmNonce) || req.ConfirmName == "" || len(req.ConfirmName) > 128 {
			t.Fatalf("accepted %+v", req)
		}
		for _, k := range []string{`"force"`, `"v"`, `"volumes"`} {
			var probe map[string]json.RawMessage
			if json.Unmarshal(data, &probe) == nil {
				if _, found := probe[strings.Trim(k, `"`)]; found {
					t.Fatalf("extra field %s accepted", k)
				}
			}
		}
	})
}

// RC-6: impact lists are cut to 256 entries with a flag; RC-5: networks
// left out are counted in the helper log.
func TestRemovePreviewListLimits(t *testing.T) {
	s, e, _ := newRemoveService(t)
	var logs bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&logs, nil))
	editDoc(t, e, jfID, func(m map[string]any) {
		var mounts []any
		for i := range MaxRemoveImpactList + 10 {
			mounts = append(mounts, map[string]any{"Type": "bind", "Source": fmt.Sprintf("/srv/b%03d", i), "Destination": fmt.Sprintf("/b%03d", i), "RW": true})
		}
		m["Mounts"] = mounts
		nets := map[string]any{"bad name!": map[string]any{"NetworkID": strings.Repeat("c", 64)}, "badid": map[string]any{"NetworkID": "short"}}
		for i := range MaxRemoveImpactList + 1 {
			nets[fmt.Sprintf("n%03d", i)] = map[string]any{"NetworkID": fmt.Sprintf("%064x", i)}
		}
		m["NetworkSettings"] = map[string]any{"Networks": nets}
	})
	res := mustPreview(t, s)
	imp := res.Impact
	if len(imp.BindMounts) != MaxRemoveImpactList || !imp.BindMountsTruncated || len(imp.Networks) != MaxRemoveImpactList || !imp.NetworksTruncated {
		t.Errorf("binds %d/%v, networks %d/%v", len(imp.BindMounts), imp.BindMountsTruncated, len(imp.Networks), imp.NetworksTruncated)
	}
	if imp.NamedVolumesTruncated || imp.AnonymousVolumesTruncated || imp.DependentsTruncated {
		t.Error("flag set for a short list")
	}
	b, _ := json.Marshal(imp)
	for _, want := range []string{`"bindMountsTruncated":true`, `"networksTruncated":true`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("JSON lacks %s", want)
		}
	}
	for _, absent := range []string{"namedVolumesTruncated", "anonymousVolumesTruncated", "dependentsTruncated"} {
		if strings.Contains(string(b), absent) {
			t.Errorf("JSON has %s although false", absent)
		}
	}
	if !strings.Contains(logs.String(), "networks left out") || !strings.Contains(logs.String(), "count=2") {
		t.Errorf("RC-5 log missing: %s", logs.String())
	}
}

// RC-7: an ID refused right before the request is a programming error;
// no inspect after it.
func TestRemoveInvalidIDBeforeCall(t *testing.T) {
	s, e, _ := newRemoveService(t)
	res := mustPreview(t, s)
	var inspects atomic.Int32
	removing := atomic.Bool{}
	s.Engine = &hookEngine{fakeEngine: e, inspect: func(context.Context, string) error {
		if removing.Load() {
			inspects.Add(1)
		}
		return nil
	}}
	e.onRemove = func(context.Context, string) error {
		removing.Store(true)
		return fmt.Errorf("%w: %w", ErrInvalidID, ErrEngine)
	}
	ev, err := removeWith(t, s, res.ConfirmNonce, "jellyfin")
	if errCode(err) != ErrCodeInternal || ev.Outcome != "failed" || ev.Note != "" {
		t.Fatalf("remove = %v, %+v", err, ev)
	}
	if inspects.Load() != 0 {
		t.Errorf("%d inspects after a refused call", inspects.Load())
	}
}
