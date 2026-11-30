package dockeredit

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// createSpec is a new container derived from the jellyfin fixture: another
// name and host port, the anonymous /cache volume left out.
func createSpec(t *testing.T, s *Service, mod func(sp *EditSpec)) *EditSpec {
	t.Helper()
	sp := previewReq(t, s, nil).Spec
	sp.Name = "jellyfin-2"
	sp.Ports = []Port{{8096, "tcp", "", 8097}}
	sp.Mounts = slices.DeleteFunc(sp.Mounts, func(m Mount) bool { return m.Target == "/cache" })
	if mod != nil {
		mod(sp)
	}
	return sp
}

func boolPtr(b bool) *bool { return &b }

func createPreviewFor(t *testing.T, s *Service, start bool, mod func(sp *EditSpec)) string {
	t.Helper()
	res, _, err := s.CreatePreview(t.Context(), "anna", testGrant, &CreatePreviewRequest{Spec: createSpec(t, s, mod), Start: boolPtr(start), WaitSeconds: 30})
	if err != nil {
		t.Fatalf("create preview: %v", err)
	}
	return res.ConfirmNonce
}

// runCreate previews, applies and waits for the create job to end.
func runCreate(t *testing.T, s *Service, start bool, mod func(*EditSpec)) (string, *JobStatus) {
	t.Helper()
	nonce := createPreviewFor(t, s, start, mod)
	jobID, ev, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin-2"})
	if err != nil {
		t.Fatalf("create apply: %v (audit %+v)", err, ev)
	}
	if ev.Outcome != "success" || ev.Operation != "create_apply_start" || ev.Kind != KindCreate || ev.JobID != jobID || len(ev.Paths) == 0 {
		t.Errorf("create_apply_start audit = %+v", ev)
	}
	s.Wait()
	st, err := s.Status("anna", jobID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	return jobID, st
}

func hasCall(e *fakeEngine, prefix string) bool {
	return slices.ContainsFunc(e.callLog(), func(c string) bool { return strings.HasPrefix(c, prefix) })
}

func TestDecodeCreatePreview(t *testing.T) {
	spec := `{"name":"a1","image":"nginx:1"}`
	for name, body := range map[string]string{
		"N1 privileged":   `{"spec":{"name":"a1","image":"nginx:1","privileged":true},"waitSeconds":30}`,
		"N17 revision":    `{"spec":` + spec + `,"revision":"x","waitSeconds":30}`,
		"N17 containerId": `{"spec":` + spec + `,"containerId":"x","waitSeconds":30}`,
		"N17 keepBackup":  `{"spec":` + spec + `,"keepBackup":true,"waitSeconds":30}`,
		"N10b duplicate":  `{"spec":` + spec + `,"duplicateOf":"` + jfID + `","waitSeconds":30}`,
		"no spec":         `{"waitSeconds":30}`,
		"duplicate key":   `{"spec":` + spec + `,"Spec":` + spec + `,"waitSeconds":30}`,
		"trailing":        `{"spec":` + spec + `,"waitSeconds":30}{}`,
	} {
		if _, err := DecodeCreatePreview(strings.NewReader(body)); !errors.Is(err, ErrSpec) {
			t.Errorf("%s: err = %v, want ErrSpec", name, err)
		}
	}
	r, err := DecodeCreatePreview(strings.NewReader(`{"spec":` + spec + `,"waitSeconds":30}`))
	if err != nil || !r.StartAfterCreate() {
		t.Errorf("start missing: %+v, %v, want start=true", r, err)
	}
	r, err = DecodeCreatePreview(strings.NewReader(`{"spec":` + spec + `,"start":false,"waitSeconds":30}`))
	if err != nil || r.StartAfterCreate() {
		t.Errorf("start=false: %+v, %v", r, err)
	}
}

func TestDecodeCreateApply(t *testing.T) {
	nonce := strings.Repeat("A", 22)
	for name, body := range map[string]string{
		"N10b short":      `{"confirmNonce":"` + nonce + `","confirmName":"a","duplicateOf":"abc"}`,
		"N10b upper":      `{"confirmNonce":"` + nonce + `","confirmName":"a","duplicateOf":"` + strings.Repeat("A", 64) + `"}`,
		"N10b not string": `{"confirmNonce":"` + nonce + `","confirmName":"a","duplicateOf":1}`,
		"unknown":         `{"confirmNonce":"` + nonce + `","confirmName":"a","x":1}`,
		"nonce":           `{"confirmNonce":"short","confirmName":"a"}`,
	} {
		if _, err := DecodeCreateApply(strings.NewReader(body)); !errors.Is(err, ErrSpec) {
			t.Errorf("%s: err = %v, want ErrSpec", name, err)
		}
	}
	a, err := DecodeCreateApply(strings.NewReader(`{"confirmNonce":"` + nonce + `","confirmName":"a","duplicateOf":"` + jfID + `"}`))
	if err != nil || a.DuplicateOf != jfID {
		t.Fatalf("valid: %+v, %v", a, err)
	}
	b, _ := json.Marshal(a.Helper())
	if strings.Contains(string(b), "duplicate") || strings.Contains(string(b), jfID) {
		t.Errorf("helper request carries duplicateOf: %s", b)
	}
	// The helper decoder knows no duplicateOf at all.
	if _, err := DecodeApply(strings.NewReader(`{"confirmNonce":"` + nonce + `","confirmName":"a","duplicateOf":"` + jfID + `"}`)); err == nil {
		t.Error("helper apply accepted duplicateOf")
	}
}

func TestCreatePreview(t *testing.T) {
	s, e := newTestService(t)
	// The template shares its config volume (typical for duplicating).
	e.list[0].Mounts = []SummaryMount{{Type: "volume", Name: "jf-config"}}
	req := &CreatePreviewRequest{Spec: createSpec(t, s, nil), WaitSeconds: 30}
	res, ev, err := s.CreatePreview(t.Context(), "anna", testGrant, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ConfirmNonce) != 22 || res.ConfirmName != "jellyfin-2" {
		t.Errorf("nonce fields: %+v", res)
	}
	for _, c := range res.Changes {
		if c.Old != "" {
			t.Errorf("change %s has old value %q", c.Path, c.Old)
		}
	}
	if !slices.ContainsFunc(res.Changes, func(c Change) bool { return c.Path == "image" && c.New == "jellyfin/jellyfin:10.10" && !c.Sensitive }) {
		t.Errorf("changes = %+v", res.Changes)
	}
	if !res.Impact.WillStart || !slices.Equal(res.Impact.ImageVolumesCreated, []string{"/cache"}) || res.Impact.NamedVolumesCreated == nil {
		t.Errorf("impact = %+v", res.Impact)
	}
	if !slices.Contains(res.Warnings, WarnSharedVolume) || slices.Contains(res.Warnings, WarnBindsUnchecked) {
		t.Errorf("warnings = %v", res.Warnings)
	}
	want := []string{
		"POST /v1.44/containers/create?name=jellyfin-2",
		"POST /v1.44/containers/<new>/start",
		"GET  /v1.44/containers/<new>/json  (bis zu 30 s)",
	}
	if !slices.Equal(res.Calls, want) {
		t.Errorf("calls = %q", res.Calls)
	}
	if strings.Contains(string(res.CreateBody), "Europe/Berlin") || !strings.Contains(string(res.CreateBody), `"TZ=***"`) {
		t.Errorf("create body not masked: %s", res.CreateBody)
	}
	if ev.Operation != "create_preview" || ev.Kind != KindCreate || ev.Outcome != "success" || ev.ContainerID != "" ||
		ev.Name != "jellyfin-2" || ev.ImageNew != "jellyfin/jellyfin:10.10" || ev.ImageIDNew != jfImg {
		t.Errorf("audit = %+v", ev)
	}
	if _, ok := ev.Values["labels.app"]; ok || strings.Contains(fmt.Sprintf("%+v", ev), "Europe/Berlin") {
		t.Errorf("env or label value in audit: %+v", ev)
	}
	if v, ok := ev.Values["ports[8096/tcp]"]; !ok || v[0] != "" {
		t.Errorf("port value missing from audit: %v", ev.Values)
	}
	if hasCall(e, "create") {
		t.Error("preview created a container")
	}

	// start=false with a bind: binds are not checked after start (O3).
	req.Start = boolPtr(false)
	res, _, err = s.CreatePreview(t.Context(), "anna", testGrant, req)
	if err != nil || !slices.Contains(res.Warnings, WarnBindsUnchecked) || res.Impact.WillStart || len(res.Calls) != 1 {
		t.Errorf("start=false: %+v, %v", res, err)
	}
	req.Spec.Mounts = slices.DeleteFunc(req.Spec.Mounts, func(m Mount) bool { return m.Type == "bind" })
	s.gate = previewGate{} // the rate limit is not under test here
	res, _, err = s.CreatePreview(t.Context(), "anna", testGrant, req)
	if err != nil || slices.Contains(res.Warnings, WarnBindsUnchecked) {
		t.Errorf("start=false without bind: %+v, %v", res, err)
	}
}

// TestCreatePreviewRejections covers N2-N8, N10, N13-N16 and N18 for
// create.preview: status code, finding and no create.
func TestCreatePreviewRejections(t *testing.T) {
	bind := func(src string) func(*EditSpec) {
		return func(sp *EditSpec) { sp.Mounts = append(sp.Mounts, Mount{Type: "bind", Source: src, Target: "/x"}) }
	}
	tests := []struct {
		name  string
		mod   func(sp *EditSpec)
		setup func(s *Service, e *fakeEngine)
		code  string
		found string // violation code, "" = any or none
		path  string
	}{
		{"N2 SYS_ADMIN", func(sp *EditSpec) { sp.CapAdd = []string{"SYS_ADMIN"} }, nil, ErrCodeInvalid, CodeCapForbidden, ""},
		{"N3 NET_ADMIN", func(sp *EditSpec) { sp.CapAdd = []string{"NET_ADMIN"} }, nil, ErrCodeInvalid, CodeCapNotAllowed, ""},
		{"N3 NET_ADMIN released", func(sp *EditSpec) { sp.CapAdd = []string{"NET_ADMIN"} },
			func(s *Service, _ *fakeEngine) { s.Policy.AllowCapAdd = []string{"NET_ADMIN"} }, "", "", ""},
		{"N4 /etc", bind("/etc"), nil, ErrCodePolicy, "", ""},
		{"N4 docker socket", bind("/var/run/docker.sock"), nil, ErrCodePolicy, "", ""},
		{"N4 /srvx", bind("/srvx/data"), nil, ErrCodePolicy, CodeBindNotUnderRoot, ""},
		{"N5 /dev/sda", func(sp *EditSpec) { sp.Devices = []Device{{Path: "/dev/sda", Permissions: "rw"}} }, nil, ErrCodeInvalid, CodeDeviceNotAllowed, ""},
		{"N5 card0 not released", func(sp *EditSpec) { sp.Devices = []Device{{Path: "/dev/dri/card0", Permissions: "rw"}} }, nil, ErrCodeInvalid, CodeDeviceNotAllowed, ""},
		{"N6 host network", func(sp *EditSpec) { sp.Network = Network{Mode: "host"}; sp.Ports = nil }, nil, ErrCodeInvalid, CodeHostNetwork, ""},
		{"N7 container network", func(sp *EditSpec) { sp.Network = Network{Mode: "container:" + jfID} }, nil, ErrCodeInvalid, "", "network.mode"},
		{"N8 running name", func(sp *EditSpec) { sp.Name = "jellyfin" }, nil, ErrCodeInvalid, CodeNameInUse, "name"},
		{"N8 stopped name", func(sp *EditSpec) { sp.Name = "old" }, nil, ErrCodeInvalid, CodeNameInUse, "name"},
		{"N10 bak suffix", func(sp *EditSpec) { sp.Name = "foo-dockpit-bak-1a2b3c4d" }, nil, ErrCodeInvalid, CodeNameReserved, "name"},
		{"N10 bak x", func(sp *EditSpec) { sp.Name = "foo-dockpit-bak-x" }, nil, ErrCodeInvalid, CodeNameReserved, "name"},
		{"N10 bak middle", func(sp *EditSpec) { sp.Name = "a-dockpit-bak-b" }, nil, ErrCodeInvalid, CodeNameReserved, "name"},
		{"N10 bak case", func(sp *EditSpec) { sp.Name = "a-DockPit-BAK-b" }, nil, ErrCodeInvalid, CodeNameReserved, "name"},
		{"N13 job label", func(sp *EditSpec) { sp.Labels[JobLabel] = "x" }, nil, ErrCodeInvalid, CodeLabelReserved, "labels." + JobLabel},
		{"N13 mixed case", func(sp *EditSpec) { sp.Labels["IO.Dockpit.x"] = "x" }, nil, ErrCodeInvalid, CodeLabelReserved, "labels.IO.Dockpit.x"},
		{"N13 compose", func(sp *EditSpec) { sp.Labels["com.docker.compose.project"] = "x" }, nil, ErrCodeInvalid, CodeLabelReserved, ""},
		// RM-18 review: Swarm labels in a create spec are reserved, both keys.
		{"N13 stack namespace", swarmLabels, nil, ErrCodeInvalid, CodeLabelReserved, "labels.com.docker.stack.namespace"},
		{"N13 swarm task", swarmLabels, nil, ErrCodeInvalid, CodeLabelReserved, "labels.com.docker.swarm.task.id"},
		{"N14 traefik", func(sp *EditSpec) { sp.Labels["traefik.http.routers.x.rule"] = "Host(`a`)" }, nil, ErrCodeInvalid, CodeLabelPrivileged, ""},
		{"N15 port 22", func(sp *EditSpec) { sp.Ports = []Port{{80, "tcp", "", 22}} }, nil, ErrCodePortInUse, CodePortInUse, ""},
		{"N15 reserved", func(sp *EditSpec) { sp.Ports = []Port{{80, "tcp", "", 8443}} }, nil, ErrCodePortInUse, CodePortInUse, ""},
		{"N15 running container", func(sp *EditSpec) { sp.Ports = []Port{{80, "tcp", "", 9000}} }, nil, ErrCodePortInUse, CodePortInUse, ""},
		{"N15 port of the template", func(sp *EditSpec) { sp.Ports = []Port{{80, "tcp", "", 8096}} }, nil, ErrCodePortInUse, CodePortInUse, ""},
		{"N16 image missing", func(sp *EditSpec) { sp.Image = "nginx:latest" }, nil, ErrCodeImageMissing, "", ""},
		{"N18 old api", nil, func(_ *Service, e *fakeEngine) { e.version = VersionInfo{APIVersion: "1.41", MinAPIVersion: "1.12"} }, ErrCodeUnsupported, "", ""},
		{"N18 rootless", nil, func(_ *Service, e *fakeEngine) { e.info.SecurityOptions = []string{"name=rootless"} }, ErrCodeUnsupported, "", ""},
		{"state broken", nil, func(s *Service, _ *fakeEngine) { s.jobs.broken = true }, ErrCodeUnsupported, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e := newTestService(t)
			spec := createSpec(t, s, tc.mod)
			if tc.setup != nil {
				tc.setup(s, e)
			}
			_, ev, err := s.CreatePreview(t.Context(), "anna", testGrant, &CreatePreviewRequest{Spec: spec, WaitSeconds: 30})
			if tc.code == "" {
				if err != nil {
					t.Fatalf("err = %v, want success", err)
				}
				return
			}
			var ee *Error
			if !errors.As(err, &ee) || ee.Code != tc.code {
				t.Fatalf("err = %v, want %s", err, tc.code)
			}
			if tc.found != "" && !slices.ContainsFunc(ee.Violations, func(v Violation) bool {
				return v.Code == tc.found && (tc.path == "" || v.Path == tc.path)
			}) {
				t.Errorf("violations = %v, want %s at %q", ee.Violations, tc.found, tc.path)
			}
			if tc.found == "" && tc.path != "" && !slices.ContainsFunc(ee.Violations, func(v Violation) bool { return v.Path == tc.path }) {
				t.Errorf("violations = %v, want one at %s", ee.Violations, tc.path)
			}
			if ev == nil || ev.Outcome == "success" || ev.Outcome == "" || ev.Kind != KindCreate || ev.Operation != "create_preview" {
				t.Errorf("audit = %+v", ev)
			}
			if hasCall(e, "create") {
				t.Error("create called")
			}
		})
	}
	// waitSeconds is checked even with start=false.
	s, _ := newTestService(t)
	_, _, err := s.CreatePreview(t.Context(), "anna", testGrant, &CreatePreviewRequest{Spec: createSpec(t, s, nil), Start: boolPtr(false), WaitSeconds: 5})
	var ee *Error
	if !errors.As(err, &ee) || ee.Code != ErrCodeInvalid || !slices.Contains(ee.Violations, violation(CodeInvalidValue, "waitSeconds")) {
		t.Errorf("waitSeconds 5: %v", err)
	}
}

func TestCreateApplySuccess(t *testing.T) {
	for _, start := range []bool{true, false} {
		t.Run(fmt.Sprintf("start=%v", start), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, a := newJobService(t, "")
				jobID, st := runCreate(t, s, start, nil)
				wantMsg := msgCreated
				if !start {
					wantMsg = msgCreatedStopped
				}
				if st.Outcome == nil || *st.Outcome != OutcomeApplied || st.Message != wantMsg || st.Kind != KindCreate ||
					st.ContainerID != "" || st.Name != "jellyfin-2" || st.NewID == nil || st.ExitCode != nil || st.LastState != "" {
					t.Fatalf("status = %+v", st)
				}
				newID := *st.NewID
				v := e.view(newID)
				if v == nil || v.Name != "/jellyfin-2" || v.Config.Labels[JobLabel] != jobID || v.State.Running != start {
					t.Errorf("new container = %+v", v)
				}
				if hasCall(e, "start ") != start || hasCall(e, "remove") || hasCall(e, "rename") || hasCall(e, "stop") || hasCall(e, "update") {
					t.Errorf("calls = %v", e.callLog())
				}
				if e.view(jfID) == nil || !e.view(jfID).State.Running {
					t.Error("template container touched")
				}
				if len(journalFiles(t, s)) != 0 || s.Locked(newID) || s.LockedContainer(t.Context(), newID) {
					t.Error("journal or lock left")
				}
				if !s.jobs.run.TryLock() {
					t.Fatal("job lock still held")
				}
				s.jobs.run.Unlock()
				end := a.find("create_apply_end")
				if len(end) != 1 || end[0].Outcome != OutcomeApplied || end[0].Kind != KindCreate || end[0].NewID != newID ||
					end[0].Name != "jellyfin-2" || end[0].ImageIDNew != jfImg || end[0].ContainerID != "" {
					t.Errorf("create_apply_end = %+v", end)
				}
			})
		})
	}
}

// TestCreateApplyDenied covers N11 and N12: every failing attempt consumes
// the nonce and nothing is created.
func TestCreateApplyDenied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		other := sha256.Sum256([]byte("other"))
		tests := []struct {
			name  string
			apply func(nonce string) (*AuditEvent, error)
		}{
			{"N12 case", func(n string) (*AuditEvent, error) {
				_, ev, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{n, "Jellyfin-2"})
				return ev, err
			}},
			{"N11 other user", func(n string) (*AuditEvent, error) {
				_, ev, err := s.CreateApply(t.Context(), "ben", testGrant, &ApplyRequest{n, "jellyfin-2"})
				return ev, err
			}},
			{"N11 other grant", func(n string) (*AuditEvent, error) {
				_, ev, err := s.CreateApply(t.Context(), "anna", other, &ApplyRequest{n, "jellyfin-2"})
				return ev, err
			}},
			{"N11 after drop", func(n string) (*AuditEvent, error) {
				s.Nonces.DropGrant(testGrant)
				_, ev, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{n, "jellyfin-2"})
				return ev, err
			}},
			{"N11 create nonce at edit apply", func(n string) (*AuditEvent, error) {
				_, ev, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{n, "jellyfin-2"})
				return ev, err
			}},
		}
		for _, tc := range tests {
			nonce := createPreviewFor(t, s, true, nil)
			s.gate = previewGate{}
			ev, err := tc.apply(nonce)
			if !isCode(err, ErrCodeDenied) || ev.Outcome != "denied" {
				t.Errorf("%s: err = %v, audit %+v", tc.name, err, ev)
			}
			// Consumed by the failing attempt.
			if _, _, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{nonce, "jellyfin-2"}); !isCode(err, ErrCodeDenied) {
				t.Errorf("%s: nonce reusable: %v", tc.name, err)
			}
		}
		// An edit nonce at create.apply.
		nonce := previewFor(t, s, false, nil)
		if _, _, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{nonce, "jellyfin"}); !isCode(err, ErrCodeDenied) {
			t.Errorf("edit nonce at create apply: %v", err)
		}
		if _, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"}); !isCode(err, ErrCodeDenied) {
			t.Errorf("edit nonce reusable after create apply: %v", err)
		}
		// N11 twice: a successful apply consumes it as well.
		nonce = createPreviewFor(t, s, true, nil)
		if _, _, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{nonce, "jellyfin-2"}); err != nil {
			t.Fatal(err)
		}
		s.Wait()
		if _, _, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{nonce, "jellyfin-2"}); !isCode(err, ErrCodeDenied) {
			t.Errorf("nonce used twice: %v", err)
		}
		if n := strings.Count(strings.Join(e.callLog(), "\n"), "create jellyfin-2"); n != 1 {
			t.Errorf("created %d times", n)
		}
	})
}

// TestCreateApplyNameTaken covers N8 in apply (409 conflict, no create) and
// N9 (Docker 409 at create: rolled_back, name_in_use, no DELETE).
func TestCreateApplyNameTaken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, a := newJobService(t, "")
		nonce := createPreviewFor(t, s, true, nil)
		e.list = append(e.list, summary(strings.Repeat("9", 64), "jellyfin-2", "exited"))
		_, ev, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{nonce, "jellyfin-2"})
		var ee *Error
		if !errors.As(err, &ee) || ee.Code != ErrCodeConflict || !slices.Contains(ee.Violations, violation(CodeNameInUse, "name")) || ev.Outcome != "conflict" {
			t.Fatalf("N8 apply: %v, audit %+v", err, ev)
		}
		if hasCall(e, "create") || len(journalFiles(t, s)) != 0 {
			t.Error("N8: created or journaled")
		}
		e.list = e.list[:len(e.list)-1]

		// N9: the name is taken between the checks and create.
		s.gate = previewGate{}
		s.jobs.crash = func(p string) bool {
			if p == "intent:"+intentCreate {
				taken := strings.Repeat("8", 64)
				e.mu.Lock()
				e.put(taken, map[string]any{"Id": taken, "Name": "/jellyfin-2", "State": map[string]any{}, "Config": map[string]any{}, "HostConfig": map[string]any{}})
				e.mu.Unlock()
			}
			return false
		}
		_, st := runCreate(t, s, true, nil)
		if st.Outcome == nil || *st.Outcome != OutcomeRolledBack || st.Message != msgCreateNameTaken || st.NewID != nil {
			t.Fatalf("N9 status = %+v", st)
		}
		if hasCall(e, "remove") {
			t.Errorf("N9: DELETE sent: %v", e.callLog())
		}
		if e.view(strings.Repeat("8", 64)) == nil {
			t.Error("N9: container with the target name removed")
		}
		if end := a.find("create_apply_end"); len(end) != 1 || end[0].Note != noteNameInUse || end[0].Outcome != OutcomeRolledBack {
			t.Errorf("N9 create_apply_end = %+v", end)
		}
	})
}

// TestCreateApplyRuntimeFailure: the new container exits (N verify), the
// bind identity differs inside it, or the image changed (M-4). Only the new
// container is removed; the status names exit code and last state.
func TestCreateApplyRuntimeFailure(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(s *Service, e *fakeEngine)
		msg       string
		created   bool
		exitCode  *int
		lastState string
		note      string
	}{
		{"exited", func(_ *Service, e *fakeEngine) { e.startExit = true }, msgCreateUnstable, true, new(1), lastStateExited, ""},
		{"bind identity mismatch", func(s *Service, _ *fakeEngine) {
			s.Host.(*fakeHost).container = NewMountTable([]MountEntry{
				{ID: 1, ParentID: 0, Major: 0, Minor: 50, Root: "/", MountPoint: "/", FSType: "overlay"},
				{ID: 2, ParentID: 1, Major: 8, Minor: 99, Root: "/x", MountPoint: "/media", FSType: "ext4"},
			})
		}, msgCreateBindsRemoved, true, nil, "", ""},
		{"image changed before create", func(s *Service, e *fakeEngine) {
			s.jobs.crash = func(p string) bool {
				if p == "intent:"+intentCreate {
					e.mu.Lock()
					e.images["jellyfin/jellyfin:10.10"] = e.images["jellyfin/jellyfin:10.11"]
					e.mu.Unlock()
				}
				return false
			}
		}, msgCreateImageChanged, false, nil, "", noteImageChanged},
		{"image changed at create", func(_ *Service, e *fakeEngine) { e.createImage = "sha256:" + strings.Repeat("c", 64) },
			msgCreateImageChangedRemoved, true, nil, "", noteImageChanged},
		{"docker failure at create", func(_ *Service, e *fakeEngine) { e.setFail("create", 1) },
			msgCreateDocker, true, nil, "", ""},
		{"docker failure at start", func(_ *Service, e *fakeEngine) { e.setFail("start", 1) },
			msgCreateDockerRemoved, true, nil, lastStateCreated, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, a := newJobService(t, "")
				tc.setup(s, e)
				jobID, st := runCreate(t, s, true, nil)
				if st.Outcome == nil || *st.Outcome != OutcomeRolledBack || st.Message != tc.msg || st.NewID != nil {
					t.Fatalf("status = %+v", st)
				}
				if (st.ExitCode == nil) != (tc.exitCode == nil) || (st.ExitCode != nil && *st.ExitCode != *tc.exitCode) || st.LastState != tc.lastState {
					t.Errorf("exitCode = %v, lastState = %q, want %v, %q", st.ExitCode, st.LastState, tc.exitCode, tc.lastState)
				}
				if hasCall(e, "create ") != tc.created {
					t.Errorf("create called = %v, want %v", !tc.created, tc.created)
				}
				if list, _ := e.ContainersByJob(t.Context(), jobID); len(list) != 0 {
					t.Errorf("new container left: %v", list)
				}
				for _, c := range e.callLog() {
					if strings.HasPrefix(c, "remove ") && (strings.Contains(c, jfID) || !strings.HasSuffix(c, "force=true")) {
						t.Errorf("unexpected remove: %s", c)
					}
				}
				if e.view(jfID) == nil {
					t.Error("template removed")
				}
				if len(journalFiles(t, s)) != 0 {
					t.Error("journal left")
				}
				if end := a.find("create_apply_end"); len(end) != 1 || end[0].Note != tc.note {
					t.Errorf("create_apply_end = %+v", end)
				}
			})
		})
	}
}

// TestCreateEditMutualBusy: a create job and an edit job never run at the
// same time (shared job lock and journal check).
func TestCreateEditMutualBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		// An edit job that "crashed" keeps lock and journal.
		s.jobs.crash = func(p string) bool { return p == "intent:"+intentStop }
		nonce := previewFor(t, s, false, nil)
		if _, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"}); err != nil {
			t.Fatal(err)
		}
		s.Wait()
		s.gate = previewGate{}
		cn := createPreviewFor(t, s, true, nil)
		if _, ev, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{cn, "jellyfin-2"}); !isCode(err, ErrCodeBusy) || ev.Outcome != "busy" {
			t.Errorf("create during edit: %v", err)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		s.jobs.crash = func(p string) bool { return p == "intent:"+intentStart }
		cn := createPreviewFor(t, s, true, nil)
		if _, _, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{cn, "jellyfin-2"}); err != nil {
			t.Fatal(err)
		}
		s.Wait()
		list, _ := s.Engine.ContainersByJob(t.Context(), journalFiles(t, s)[0].JobID)
		if len(list) != 1 || !s.Locked(list[0].ID) || !s.LockedContainer(t.Context(), list[0].ID) {
			t.Errorf("new container not locked during the job: %v", list)
		}
		s.gate = previewGate{}
		nonce := previewFor(t, s, false, nil)
		if _, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"}); !isCode(err, ErrCodeBusy) {
			t.Errorf("edit during create: %v", err)
		}
	})
}

// writeJournal stores rec under name in the journal directory of dir.
func writeJournal(t *testing.T, dir, name string, rec *JournalRecord) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, journalDirName, name), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func validCreateRecord() *JournalRecord {
	return &JournalRecord{
		Version: journalVersionCreate, Kind: KindCreate, JobID: "AbCdEfGhIjKlMnOpQrStUv", User: "anna",
		Phase: PhasePrepared, Name: "jellyfin-2", Start: true, ImageID: jfImg,
		PlanHash: strings.Repeat("e", 64), StartedAt: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC),
	}
}

func TestParseCreateJournal(t *testing.T) {
	good, _ := json.Marshal(validCreateRecord())
	if _, err := ParseJournal(good); err != nil {
		t.Fatalf("valid create record: %v", err)
	}
	for name, mod := range map[string]func(r *JournalRecord){
		"v2 kind edit":         func(r *JournalRecord) { r.Kind = KindEdit },
		"v2 without kind":      func(r *JournalRecord) { r.Kind = "" },
		"v2 other kind":        func(r *JournalRecord) { r.Kind = "remove" },
		"v1 with kind":         func(r *JournalRecord) { r.Version = journalVersion },
		"oldId set":            func(r *JournalRecord) { r.OldID = jfID },
		"oldName set":          func(r *JournalRecord) { r.OldName = "x1" },
		"backupName set":       func(r *JournalRecord) { r.BackupName = "x1-dockpit-bak-0123abcd" },
		"oldWasRunning":        func(r *JournalRecord) { r.OldWasRunning = true },
		"oldRestartPolicy":     func(r *JournalRecord) { r.OldRestartPolicy.Name = "no" },
		"stopTimeout":          func(r *JournalRecord) { r.StopTimeout = 10 },
		"keepBackup":           func(r *JournalRecord) { r.KeepBackup = true },
		"edit phase":           func(r *JournalRecord) { r.Phase = PhaseOldRenamed },
		"unknown phase":        func(r *JournalRecord) { r.Phase = "done" },
		"edit intent":          func(r *JournalRecord) { r.Intent = intentRename },
		"name reserved":        func(r *JournalRecord) { r.Name = "a-Dockpit-Bak-b" },
		"name invalid":         func(r *JournalRecord) { r.Name = "../x" },
		"new id":               func(r *JournalRecord) { r.NewID = "abc" },
		"version 3":            func(r *JournalRecord) { r.Version = 3 },
		"v1 edit with name":    func(r *JournalRecord) { *r = *validRecord(); r.Name = "x1" },
		"v1 edit with start":   func(r *JournalRecord) { *r = *validRecord(); r.Start = true },
		"v1 edit with kind":    func(r *JournalRecord) { *r = *validRecord(); r.Kind = KindEdit },
		"v1 edit create kind":  func(r *JournalRecord) { *r = *validRecord(); r.Kind = KindCreate },
		"v2 edit-like content": func(r *JournalRecord) { *r = *validRecord(); r.Version = journalVersionCreate },
	} {
		r := validCreateRecord()
		mod(r)
		b, _ := json.Marshal(r)
		if _, err := ParseJournal(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestCreateJournalFileBinding covers M-1/M-2: every cross combination of
// file name and content blocks all jobs (409 busy); edit keeps writing v1
// without kind, create writes v2.
func TestCreateJournalFileBinding(t *testing.T) {
	createRec := validCreateRecord()
	editRec := validRecord()
	other := validCreateRecord()
	other.JobID = "ZZZZZZZZZZZZZZZZZZZZZZ"
	movedEdit := validRecord()
	movedEdit.OldID = strings.Repeat("c", 64)
	tests := []struct {
		name string
		file string
		rec  *JournalRecord
	}{
		{"v2 create under hex name", jfID + ".json", createRec},
		{"v1 under create name", "create-" + editRec.JobID + ".json", editRec},
		{"create-A with jobId B", "create-" + createRec.JobID + ".json", other},
		{"hex with another oldId", jfID + ".json", movedEdit},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newJobService(t, "")
			cn := createPreviewFor(t, s, true, nil)
			s.gate = previewGate{}
			en := previewFor(t, s, false, nil)
			writeJournal(t, s.StateDir, tc.file, tc.rec)
			if _, err := s.store().journals(); err == nil {
				t.Fatal("journals() accepted the entry")
			}
			s.recoverAll(t.Context())
			if !s.stateBroken() {
				t.Error("state not blocked")
			}
			if _, _, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{cn, "jellyfin-2"}); !isCode(err, ErrCodeBusy) {
				t.Errorf("create apply: %v, want busy", err)
			}
			if _, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{en, "jellyfin"}); !isCode(err, ErrCodeBusy) {
				t.Errorf("edit apply: %v, want busy", err)
			}
		})
	}
	// Raw content variants that cannot be built from a record.
	for name, raw := range map[string]string{
		"v2 kind edit":    strings.Replace(mustJSON(t, createRec), `"kind":"create"`, `"kind":"edit"`, 1),
		"v2 without kind": strings.Replace(mustJSON(t, createRec), `"kind":"create",`, ``, 1),
		"v1 with kind":    strings.Replace(mustJSON(t, editRec), `"version":1,`, `"version":1,"kind":"edit",`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			s, _, _ := newJobService(t, "")
			file := "create-" + createRec.JobID + ".json"
			if strings.Contains(raw, `"version":1`) {
				file = jfID + ".json"
			}
			if err := os.WriteFile(filepath.Join(s.StateDir, journalDirName, file), []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.store().journals(); err == nil {
				t.Errorf("journals() accepted %s", raw)
			}
		})
	}

	// Positive: edit writes v1 without kind, create writes v2.
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		s.jobs.crash = func(p string) bool { return p == "intent:"+intentStop }
		nonce := previewFor(t, s, false, nil)
		if _, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"}); err != nil {
			t.Fatal(err)
		}
		s.Wait()
		b, err := os.ReadFile(filepath.Join(s.StateDir, journalDirName, jfID+".json"))
		if err != nil || strings.Contains(string(b), `"kind"`) || !strings.Contains(string(b), `"version":1`) {
			t.Errorf("edit journal = %s, %v", b, err)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		s.jobs.crash = func(p string) bool { return p == "intent:"+intentCreate }
		cn := createPreviewFor(t, s, true, nil)
		jobID, _, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{cn, "jellyfin-2"})
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()
		b, err := os.ReadFile(filepath.Join(s.StateDir, journalDirName, "create-"+jobID+".json"))
		if err != nil || !strings.Contains(string(b), `"kind":"create"`) || !strings.Contains(string(b), `"version":2`) || strings.Contains(string(b), `"oldId":"a`) {
			t.Errorf("create journal = %s, %v", b, err)
		}
	})
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// crashCreate runs a create job that "crashes" at point and returns the
// restarted service, the job ID and the audit log of the restarted helper.
func crashCreate(t *testing.T, point string, start bool) (*Service, *fakeEngine, string, *auditLog) {
	t.Helper()
	s, e, _ := newJobService(t, "")
	s.jobs.crash = func(p string) bool { return p == point }
	cn := createPreviewFor(t, s, start, nil)
	jobID, _, err := s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{cn, "jellyfin-2"})
	if err != nil {
		t.Fatal(err)
	}
	s.Wait()
	if len(journalFiles(t, s)) != 1 {
		t.Fatalf("no open journal after crash at %s", point)
	}
	a := &auditLog{}
	r := &Service{Engine: e, Host: s.Host, Policy: s.Policy, Roots: s.Roots, Reserved: s.Reserved,
		StateDir: s.StateDir, Audit: a.add, Log: s.Log}
	r.jobs.backoff = time.Millisecond
	if err := r.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r, e, jobID, a
}

func recoverAudit(t *testing.T, a *auditLog) AuditEvent {
	t.Helper()
	ev := a.find("recover")
	if len(ev) != 1 {
		t.Fatalf("recover audit = %+v", ev)
	}
	if ev[0].Kind != KindCreate || ev[0].User != "system" || ev[0].TriggerUser != "anna" || ev[0].Name != "jellyfin-2" {
		t.Errorf("recover audit fields = %+v", ev[0])
	}
	return ev[0]
}

func TestCreateRecovery(t *testing.T) {
	foreignTarget := strings.Repeat("f", 64)
	tests := []struct {
		name    string
		point   string
		start   bool
		mutate  func(t *testing.T, e *fakeEngine, jobID string)
		outcome string
		note    string
		kept    bool // the job's container still exists afterwards
		open    bool // the journal entry stays (rollback_failed)
	}{
		{"intent create_new before create", "intent:" + intentCreate, true, nil, OutcomeRolledBack, "", false, false},
		{"after create, no newId, one label match", "call:" + intentCreate, true, nil, OutcomeRolledBack, "", false, false},
		{"after create, two label matches", "call:" + intentCreate, true, func(t *testing.T, e *fakeEngine, jobID string) {
			twin := strings.Repeat("e", 64)
			e.put(twin, map[string]any{"Id": twin, "Name": "/twin", "State": map[string]any{},
				"Config": map[string]any{"Labels": map[string]any{JobLabel: jobID}}, "HostConfig": map[string]any{}})
		}, OutcomeRollbackFailed, "", true, true},
		{"new_created, newId with a foreign label", "phase:" + PhaseNewCreated, true, func(t *testing.T, e *fakeEngine, jobID string) {
			id := e.byName("jellyfin-2")
			m, _ := e.doc(id)
			m["Config"].(map[string]any)["Labels"] = map[string]any{JobLabel: "BBBBBBBBBBBBBBBBBBBBBB"}
			e.put(id, m)
		}, OutcomeRollbackFailed, "", true, true},
		{"new_started", "phase:" + PhaseNewStarted, true, nil, OutcomeRolledBack, "", false, false},
		{"verified", "phase:" + PhaseVerified, true, nil, OutcomeApplied, "", true, false},
		{"verified without start", "phase:" + PhaseVerified, false, nil, OutcomeApplied, "", true, false},
		{"intent commit", "intent:" + intentCommit, true, nil, OutcomeApplied, "", true, false},
		{"verified, new container gone", "phase:" + PhaseVerified, true, func(t *testing.T, e *fakeEngine, jobID string) {
			delete(e.containers, e.byName("jellyfin-2"))
		}, OutcomeRolledBack, noteNewGone, false, false},
		{"verified, newId with a foreign label", "phase:" + PhaseVerified, true, func(t *testing.T, e *fakeEngine, jobID string) {
			id := e.byName("jellyfin-2")
			m, _ := e.doc(id)
			m["Config"].(map[string]any)["Labels"] = map[string]any{}
			e.put(id, m)
		}, OutcomeRollbackFailed, "", true, true},
		{"rolling_back", "phase:" + PhaseRollingBack, true, func(t *testing.T, e *fakeEngine, jobID string) {}, OutcomeRolledBack, "", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var r *Service
				var e *fakeEngine
				var jobID string
				var a *auditLog
				if tc.name == "rolling_back" {
					// Crash inside the rollback of a failing start.
					s, e0, _ := newJobService(t, "")
					e0.startExit = true
					s.jobs.crash = func(p string) bool { return p == "phase:"+PhaseRollingBack }
					cn := createPreviewFor(t, s, true, nil)
					var err error
					jobID, _, err = s.CreateApply(t.Context(), "anna", testGrant, &ApplyRequest{cn, "jellyfin-2"})
					if err != nil {
						t.Fatal(err)
					}
					s.Wait()
					a = &auditLog{}
					r = &Service{Engine: e0, Host: s.Host, Policy: s.Policy, Roots: s.Roots, Reserved: s.Reserved,
						StateDir: s.StateDir, Audit: a.add, Log: s.Log}
					r.jobs.backoff = time.Millisecond
					if err := r.open(t.Context()); err != nil {
						t.Fatal(err)
					}
					e = e0
				} else {
					r, e, jobID, a = crashCreate(t, tc.point, tc.start)
				}
				// A foreign container with the target name and no label must
				// never be removed.
				if e.byName("jellyfin-2") == "" {
					e.put(foreignTarget, map[string]any{"Id": foreignTarget, "Name": "/jellyfin-2", "State": map[string]any{"Running": true},
						"Config": map[string]any{"Labels": map[string]any{}}, "HostConfig": map[string]any{}})
				}
				if tc.mutate != nil {
					tc.mutate(t, e, jobID)
				}
				e.calls = nil
				r.maintain(t.Context())
				ev := recoverAudit(t, a)
				if ev.Outcome != tc.outcome || ev.Note != tc.note || ev.JobID != jobID {
					t.Errorf("recover = %+v, want %s/%s", ev, tc.outcome, tc.note)
				}
				list, _ := e.ContainersByJob(t.Context(), jobID)
				if (len(list) > 0) != tc.kept && !strings.Contains(tc.name, "foreign label") {
					t.Errorf("job containers = %v, want kept=%v", list, tc.kept)
				}
				if tc.open != (len(journalFiles(t, r)) == 1) {
					t.Errorf("journal open = %v, want %v", len(journalFiles(t, r)) == 1, tc.open)
				}
				if tc.outcome == OutcomeRollbackFailed {
					for _, c := range e.callLog() {
						if strings.HasPrefix(c, "remove") {
							t.Errorf("S-4: removed on rollback_failed: %s", c)
						}
					}
				}
				if v := e.view(foreignTarget); e.containers[foreignTarget] != nil && v == nil {
					t.Error("foreign container with the target name removed")
				}
				for _, c := range e.callLog() {
					if c == "remove "+foreignTarget+" force=true" || c == "remove "+foreignTarget+" force=false" || strings.Contains(c, jfID) {
						t.Errorf("removed a foreign container: %s", c)
					}
				}
			})
		})
	}
}

// TestCreateRecoveryCrafted covers journal states only reachable by a crash
// at an exact byte: prepared without intent, committed, and verified without
// newId with zero or two label matches.
func TestCreateRecoveryCrafted(t *testing.T) {
	tests := []struct {
		name    string
		mod     func(r *JournalRecord)
		labels  int
		outcome string
		note    string
		open    bool
	}{
		{"prepared, nothing called", func(r *JournalRecord) {}, 0, OutcomeRolledBack, noteNothingCreated, false},
		{"committed", func(r *JournalRecord) { r.Phase = PhaseCommitted; r.Intent = intentCommit }, 1, OutcomeApplied, "", false},
		{"verified without newId, one match", func(r *JournalRecord) { r.Phase = PhaseVerified }, 1, OutcomeApplied, "", false},
		{"verified without newId, none", func(r *JournalRecord) { r.Phase = PhaseVerified }, 0, OutcomeRolledBack, noteNewGone, false},
		{"verified without newId, two", func(r *JournalRecord) { r.Phase = PhaseVerified }, 2, OutcomeRollbackFailed, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e, a := newJobService(t, "")
			rec := validCreateRecord()
			tc.mod(rec)
			writeJournal(t, s.StateDir, "create-"+rec.JobID+".json", rec)
			for i := range tc.labels {
				id := fmt.Sprintf("%064x", 0xbeef00+i)
				e.put(id, map[string]any{"Id": id, "Name": fmt.Sprintf("/n%d", i), "State": map[string]any{},
					"Config": map[string]any{"Labels": map[string]any{JobLabel: rec.JobID}}, "HostConfig": map[string]any{}})
			}
			s.maintain(t.Context())
			ev := a.find("recover")
			if len(ev) != 1 || ev[0].Outcome != tc.outcome || ev[0].Note != tc.note || ev[0].Kind != KindCreate {
				t.Errorf("recover = %+v", ev)
			}
			if hasCall(e, "remove") {
				t.Errorf("removed: %v", e.callLog())
			}
			if tc.open != (len(journalFiles(t, s)) == 1) {
				t.Errorf("journal open = %v", !tc.open)
			}
		})
	}
}

// TestCreateRollbackRetryWithoutForce: after rollback_failed the next
// recovery removes the new container only without force (S-1).
func TestCreateRollbackRetryWithoutForce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		e.startExit = true
		e.setFail("remove", 100)
		_, st := runCreate(t, s, true, nil)
		if st.Outcome == nil || *st.Outcome != OutcomeRollbackFailed || st.Message != msgCreateRollbackFailed {
			t.Fatalf("status = %+v", st)
		}
		recs := journalFiles(t, s)
		if len(recs) != 1 || recs[0].Outcome != OutcomeRollbackFailed || recs[0].NewID == "" || !s.Locked(recs[0].NewID) {
			t.Fatalf("journal = %+v", recs)
		}
		e.setFail("remove", 0)
		e.calls = nil
		s.maintain(t.Context())
		if got := e.callLog(); !slices.Contains(got, "remove "+recs[0].NewID+" force=false") || slices.Contains(got, "remove "+recs[0].NewID+" force=true") {
			t.Errorf("retry calls = %v", got)
		}
		if len(journalFiles(t, s)) != 0 || s.Locked(recs[0].NewID) {
			t.Error("entry not resolved")
		}
	})
}

func FuzzDecodeCreatePreview(f *testing.F) {
	f.Add([]byte(`{"spec":{"name":"a1","image":"nginx:1"},"waitSeconds":30}`))
	f.Add([]byte(`{"spec":{"name":"a1","image":"nginx:1","labels":{"io.dockpit.edit.job":"x"}},"start":false,"waitSeconds":10}`))
	f.Add([]byte(`{"spec":{"name":"a1"},"duplicateOf":"x"}`))
	f.Add([]byte(`{"spec":null}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := DecodeCreatePreview(strings.NewReader(string(data)))
		if err != nil {
			return
		}
		if r.Spec == nil {
			t.Fatal("decoded without spec")
		}
		// Every decoded spec must survive the field checks without panic,
		// and a reserved name never passes.
		vs := Validate(r.Spec, ValidateContext{NumCPU: 4})
		if ReservedName(r.Spec.Name) && !slices.Contains(vs, Violation{Code: CodeNameReserved, Path: "name"}) {
			t.Fatalf("reserved name %q passed", r.Spec.Name)
		}
	})
}

// TestCreateMessage covers the split of the failure messages: before
// Docker created the container nothing was created ("nicht angelegt"),
// afterwards the rollback removed it ("entfernt").
func TestCreateMessage(t *testing.T) {
	tests := []struct {
		name    string
		se      *stepError
		created bool
		want    string
	}{
		{"binds before create", &stepError{step: "check_binds", msg: msgBinds}, false, msgCreateBinds},
		{"binds after create", &stepError{step: "check_binds", msg: msgBinds}, true, msgCreateBindsRemoved},
		{"binds in verify", &stepError{step: intentVerify, msg: msgBinds}, true, msgCreateBindsRemoved},
		{"docker at create", &stepError{step: intentCreate, msg: msgCreateDocker}, false, msgCreateDocker},
		{"docker at start", &stepError{step: intentStart, msg: msgCreateDocker}, true, msgCreateDockerRemoved},
		{"docker in verify without start", &stepError{step: intentVerify, msg: msgCreateDocker}, true, msgCreateDockerRemoved},
		{"image before create", &stepError{step: intentCreate, note: noteImageChanged}, false, msgCreateImageChanged},
		{"image after create", &stepError{step: intentCreate, note: noteImageChanged}, true, msgCreateImageChangedRemoved},
		{"name taken", &stepError{step: intentCreate, note: noteNameInUse}, false, msgCreateNameTaken},
		{"unstable", &stepError{step: intentVerify, msg: msgNotReady}, true, msgCreateUnstable},
		{"no step before create", nil, false, msgCreateDocker},
		{"no step after create", nil, true, msgCreateDockerRemoved},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := createMessage(tc.se, tc.created); got != tc.want {
				t.Errorf("createMessage(%+v, %v) = %q, want %q", tc.se, tc.created, got, tc.want)
			}
		})
	}
}

// swarmLabels adds the Swarm labels of a stack task to a create spec.
func swarmLabels(sp *EditSpec) {
	sp.Labels["com.docker.stack.namespace"] = "x"
	sp.Labels["com.docker.swarm.task.id"] = "t"
}
