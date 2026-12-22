package compose

import (
	"context"
	"errors"
	"os"
	"os/user"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

var (
	appID     = strings.Repeat("a", 64)
	dbID      = strings.Repeat("d", 64)
	foreignID = strings.Repeat("f", 64)
	oneoffID  = strings.Repeat("e", 64)
	netID     = strings.Repeat("1", 64)
	proxyID   = strings.Repeat("2", 64)
	ownDir    = "/home/alice/compose/web"
)

const stackModel = `{"name":"web","services":{"app":{"image":"nginx"},"db":{"image":"nginx"}},` +
	`"networks":{"default":{"name":"web_default"},"proxy":{"name":"proxy","external":true}},` +
	`"volumes":{"data":{"name":"web_data"},"shared":{"name":"shared","external":true}}}`

func volumeJSON(name, project string) string {
	label := ""
	if project != "" {
		label = `"com.docker.compose.project":"` + project + `"`
	}
	return `{"Name":"` + name + `","Driver":"local","Scope":"local","Mountpoint":"/v/` + name +
		`","CreatedAt":"2026-01-02T03:04:05Z","Labels":{` + label + `}}`
}

func running1(id, name, service, dir string, extra ...string) dockeredit.StackContainer {
	c := dockeredit.StackContainer{ID: id, Names: []string{"/" + name}, State: "running", ImageID: "sha256:1",
		Labels: map[string]string{labelProject: "web", labelService: service, labelWorkingDir: dir}}
	if len(extra) > 0 {
		c.Labels[labelDependsOn] = extra[0]
	}
	return c
}

func summary(id string, networks []string, volumes ...string) dockeredit.ContainerSummary {
	c := dockeredit.ContainerSummary{ID: id, NetworkSettings: &dockeredit.SummaryNetworkSettings{}}
	c.NetworkSettings.Networks = map[string]struct {
		NetworkID string `json:"NetworkID"`
	}{}
	for _, n := range networks {
		c.NetworkSettings.Networks[n] = struct {
			NetworkID string `json:"NetworkID"`
		}{}
	}
	for _, v := range volumes {
		c.Mounts = append(c.Mounts, dockeredit.SummaryMount{Type: "volume", Name: v})
	}
	return c
}

const runningInspect = `{"State":{"Status":"running"},"HostConfig":{"RestartPolicy":{"Name":"always"}}}`

// stack deploys "web" of alice with app, depending on db, and then adds a
// foreign and a one-off container.
func stack(t *testing.T) *deployEnv {
	t.Helper()
	d := deployed1(t, stackModel)
	d.networks = map[string]string{"proxy": `{"Id":"` + proxyID + `","Name":"proxy","Driver":"bridge"}`}
	d.volumes = map[string]string{"shared": volumeJSON("shared", "")}
	d.up.run = func(context.Context, func(string, bool)) upResult {
		d.containers = []dockeredit.StackContainer{
			running1(appID, "web-app-1", "app", ownDir, "db:service_started:false"),
			running1(dbID, "web-db-1", "db", ownDir),
		}
		d.inspects = map[string]string{appID: runningInspect, dbID: runningInspect}
		return upResult{ended: true, inactive: true}
	}
	if st := d.start(t); st.Outcome != JobApplied {
		t.Fatalf("deploy = %+v", st)
	}
	d.all = []dockeredit.ContainerSummary{
		summary(appID, []string{"web_default", "proxy"}, "shared"),
		summary(dbID, []string{"web_default"}, "web_data"),
	}
	d.netList = []dockeredit.StackNetworkInfo{
		{ID: netID, Name: "web_default", Labels: map[string]string{labelProject: "web"}},
		{ID: proxyID, Name: "proxy"},
	}
	d.networks["web_default"] = `{"Id":"` + netID + `","Name":"web_default"}`
	d.networks[netID] = `{"Id":"` + netID + `","Name":"web_default","Labels":{"com.docker.compose.project":"web"}}`
	d.volumes["web_data"] = volumeJSON("web_data", "web")
	d.events, d.calls = nil, nil
	return d
}

func (d *deployEnv) addForeign() {
	d.containers = append(d.containers, running1(foreignID, "other-app-1", "app", "/srv/other"),
		running1(oneoffID, "web-app-run-1", "app", ownDir))
	d.containers[len(d.containers)-1].Labels[labelOneoff] = "True"
}

func (d *deployEnv) record(ev AuditEvent) error { d.events = append(d.events, ev); return nil }

// wait returns the finished job of user.
func (d *deployEnv) wait(t *testing.T, user string, out DeployResult, err error) JobStatus {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	d.s.wg.Wait()
	st, err := d.s.Job(user, out.JobID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (d *deployEnv) stop(t *testing.T, user string) JobStatus {
	t.Helper()
	out, err := d.s.StopStack(t.Context(), user, "web", &AuditEvent{Operation: OpStop}, d.record)
	return d.wait(t, user, out, err)
}

func (d *deployEnv) startAll(user string) (DeployResult, error) {
	return d.s.StartStack(d.t.Context(), user, "web", &AuditEvent{Operation: OpStart}, d.record)
}

func (d *deployEnv) preview(user string, volumes bool) (RemovePreview, error) {
	return d.s.RemovePreview(d.t.Context(), user, grant, "web", RemovePreviewRequest{DeleteVolumes: &volumes}, &AuditEvent{})
}

func (d *deployEnv) remove(user string, p RemovePreview, name string) (DeployResult, error) {
	return d.s.Remove(d.t.Context(), user, grant, "web", RemoveRequest{p.ConfirmNonce, name},
		&AuditEvent{Operation: OpRemove}, d.record)
}

func (d *deployEnv) removeAll(t *testing.T, user string, volumes bool) JobStatus {
	t.Helper()
	p, err := d.preview(user, volumes)
	if err != nil {
		t.Fatal(err)
	}
	out, err := d.remove(user, p, "web")
	return d.wait(t, user, out, err)
}

func (d *deployEnv) project1(t *testing.T) *project {
	t.Helper()
	p, _, err := d.s.store.load("web")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func results(st JobStatus) []string {
	out := []string{}
	for _, o := range st.Objects {
		out = append(out, o.Kind+" "+o.Name+" "+o.Result)
	}
	return out
}

func reason(list []RemoveResource, name string) string {
	for _, r := range list {
		if r.Name == name {
			if r.Remove {
				return "remove"
			}
			return r.Reason
		}
	}
	return "absent"
}

// SC-T-25: only own containers, dependents stopped first and started last.
func TestStopStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		d.addForeign()
		st := d.stop(t, "bob") // every elevated admin, without the file
		if st.Outcome != JobApplied || st.Kind != KindStop || !slices.Equal(d.calls, []string{"stop a", "stop d"}) {
			t.Fatalf("stop = %+v, calls %v", st, d.calls)
		}
		want := []string{"container web-app-1 stopped", "container web-db-1 stopped",
			"container other-app-1 kept", "container web-app-run-1 kept"}
		if !slices.Equal(results(st), want) {
			t.Errorf("objects = %v", results(st))
		}
		if p := d.project1(t); p.LastOutcome != JobApplied || p.LastJobID != st.JobID {
			t.Errorf("project = %+v", p)
		}
		if ops := []string{d.events[0].Operation, d.events[1].Operation}; !slices.Equal(ops, []string{"stop_start", "stop"}) {
			t.Errorf("audit = %v", ops)
		}

		d.calls = nil
		out, err := d.startAll("alice")
		st = d.wait(t, "alice", out, err)
		if st.Outcome != JobApplied || !slices.Equal(d.calls, []string{"start d", "start a"}) {
			t.Fatalf("start = %+v, calls %v", st, d.calls)
		}

		// A failed stop leaves the others stopped and says so.
		d.calls, d.fail = nil, map[string]error{"stop a": errors.New("boom")}
		st = d.stop(t, "alice")
		if st.Outcome != JobFailed || st.Reason != JobReasonStop || !slices.Equal(d.calls, []string{"stop a", "stop d"}) {
			t.Errorf("failed stop = %+v, calls %v", st, d.calls)
		}
	})
}

func TestStartRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		d.stop(t, "alice")
		d.calls = nil
		d.inspects[appID] = `{"Mounts":[{"Type":"bind","Source":"/proc/1/root"}]}`
		d.inspects[dbID] = `{"Mounts":[{"Type":"volume","Name":"evil"}]}`
		d.volumes["evil"] = `{"Name":"evil","Driver":"local","Options":{"type":"none","o":"bind","device":"/run/dockpit"}}`
		_, err := d.startAll("alice")
		if got := findingCodes(t, err); len(got) != 2 || len(d.calls) != 0 {
			t.Errorf("findings = %v, calls %v", got, d.calls)
		}
	})
}

// A dependency that has to succeed first and does not ends the job.
func TestStartDependency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		d.containers[0].Labels[labelDependsOn] = "db:service_completed_successfully:false"
		d.stop(t, "alice")
		d.calls = nil
		d.inspects[dbID] = `{"State":{"Status":"exited","ExitCode":3}}`
		out, err := d.startAll("alice")
		st := d.wait(t, "alice", out, err)
		if st.Outcome != JobFailed || st.Reason != JobReasonStart || !slices.Equal(d.calls, []string{"start d"}) {
			t.Errorf("start = %+v, calls %v", st, d.calls)
		}
	})
}

// SC-T-17: what the preview keeps and why, the typed name, and the order.
func TestRemove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		d.addForeign()
		p, err := d.preview("alice", true)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{reason(p.Networks, "web_default"), reason(p.Networks, "proxy"), reason(p.Volumes, "web_data"),
			reason(p.Volumes, "shared")}
		if !slices.Equal(got, []string{"remove", "absent", "remove", KeepExternal}) || p.KeepsState || len(p.Calls) != 6 {
			t.Fatalf("preview = %v, %+v", got, p)
		}
		var classes []string
		for _, c := range p.Containers {
			classes = append(classes, c.Name+" "+c.Class)
		}
		if want := []string{"web-app-1 own", "web-db-1 own", "other-app-1 foreign", "web-app-run-1 oneoff"}; !slices.Equal(classes, want) {
			t.Errorf("classes = %v", classes)
		}
		_, err = d.remove("alice", p, "wrong")
		wantCode(t, err, CodeDenied)
		p, _ = d.preview("alice", true)
		d.volumes["web_data"] = volumeJSON("web_data", "other")
		_, err = d.remove("alice", p, "web")
		wantCode(t, err, CodeConflict)
		if len(d.calls) != 0 {
			t.Fatalf("calls = %v", d.calls)
		}
		d.volumes["web_data"] = volumeJSON("web_data", "web")

		st := d.removeAll(t, "alice", true)
		want := []string{"stop a", "stop d", "rm a", "rm d", "rmnet 1", "rmvol web_data"}
		if st.Outcome != JobRemoved || !slices.Equal(d.calls, want) {
			t.Fatalf("remove = %+v, calls %v", st, d.calls)
		}
		if pr := d.project1(t); pr.LastOutcome != JobRemoved || pr.Deployed != nil {
			t.Errorf("project = %+v", pr)
		}
		if _, ok := d.stateFile(jobFileName); ok {
			t.Error("job.json left")
		}
		if _, err := os.Stat(d.real(ownDir + "/compose.yaml")); err != nil {
			t.Error(err)
		}
		// Nothing is left to remove.
		_, err = d.preview("alice", true)
		wantCode(t, err, CodeNoChanges)
	})
}

// SC-T-25: networks and volumes others use, or that are not the project's.
func TestRemoveKeeps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		stopped := summary(foreignID, []string{"web_default"}, "web_data")
		d.all = append(d.all, stopped)
		p, err := d.preview("alice", true)
		if err != nil {
			t.Fatal(err)
		}
		if reason(p.Networks, "web_default") != KeepInUse || reason(p.Volumes, "web_data") != KeepInUse {
			t.Errorf("in use = %+v %+v", p.Networks, p.Volumes)
		}
		d.all = d.all[:2]
		for _, owner := range []string{"other", ""} {
			d.volumes["web_data"] = volumeJSON("web_data", owner)
			if p, err = d.preview("alice", true); err != nil || reason(p.Volumes, "web_data") != KeepNotOwned {
				t.Errorf("label %q = %+v, %v", owner, p.Volumes, err)
			}
		}
		d.volumes["web_data"] = volumeJSON("web_data", "web")
		if p, err = d.preview("alice", false); err != nil || reason(p.Volumes, "web_data") != KeepChosen {
			t.Errorf("keep = %+v, %v", p.Volumes, err)
		}

		// Without a deployed state and own containers, the project label alone
		// does not make a network ours.
		pr := d.project1(t)
		pr.Deployed = nil
		if err := d.s.writeProject(pr); err != nil {
			t.Fatal(err)
		}
		d.containers, d.all = nil, nil
		_, err = d.preview("alice", true)
		wantCode(t, err, CodeNoChanges)
	})
}

// SC-T-23 (A-6): another admin removes the containers but not the state.
func TestRemoveOtherAdminAndPartial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		p, err := d.preview("bob", false)
		if err != nil || !p.KeepsState {
			t.Fatalf("preview = %+v, %v", p, err)
		}
		d.fail = map[string]error{"rm d": errors.New("boom")}
		out, err := d.remove("bob", p, "web")
		st := d.wait(t, "bob", out, err)
		if st.Outcome != JobRemovePartial || st.Reason != JobReasonRemove || slices.Contains(d.calls, "rmnet 1") {
			t.Fatalf("partial = %+v, calls %v", st, d.calls)
		}
		d.fail = nil
		d.all = d.all[1:]
		st = d.removeAll(t, "bob", false)
		if pr := d.project1(t); st.Outcome != JobRemoved || pr.Deployed == nil || pr.LastOutcome != JobRemoved {
			t.Fatalf("other admin = %+v, %+v", st, pr)
		}
		// A network that stayed keeps the state of the owner too.
		d.netList = []dockeredit.StackNetworkInfo{{ID: netID, Name: "web_default", Labels: map[string]string{labelProject: "web"}}}
		d.networks[netID] = `{"Id":"` + netID + `","Name":"web_default","Labels":{"com.docker.compose.project":"web"}}`
		d.fail = map[string]error{"rmnet 1": errors.New("boom")}
		st = d.removeAll(t, "alice", false)
		if pr := d.project1(t); st.Outcome != JobRemoved || !slices.Equal(st.Notes, []string{NoteNetworkKept}) || pr.Deployed == nil {
			t.Errorf("kept network = %+v, %+v", st, pr)
		}
	})
}

// A stop that fails undoes the stops; nothing is removed.
func TestRemoveStopFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		d.fail = map[string]error{"stop d": errors.New("boom")}
		st := d.removeAll(t, "alice", false)
		want := []string{"stop a", "stop d", "start d", "start a"}
		if st.Outcome != JobFailed || st.Reason != JobReasonStop || !slices.Equal(d.calls, want) {
			t.Errorf("remove = %+v, calls %v", st, d.calls)
		}

		// A restart that fails does not leave the others stopped.
		d.calls, d.fail = nil, map[string]error{"stop d": errors.New("boom"), "start d": errors.New("boom")}
		st = d.removeAll(t, "alice", false)
		if st.Outcome != JobRemovePartial || !slices.Equal(d.calls, want) || !slices.Equal(st.Notes, []string{NoteRestartFailed}) {
			t.Errorf("failed restart = %+v, calls %v", st, d.calls)
		}
	})
}

// Every network and volume is recorded before it goes; without the record it
// stays.
func TestRemoveResourceAudit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		var records []AuditEvent
		d.s.auditSync = func(ev AuditEvent) error {
			records = append(records, ev)
			return errors.New("journal down")
		}
		st := d.removeAll(t, "alice", true)
		if st.Outcome != JobRemoved || !slices.Equal(d.calls, []string{"stop a", "stop d", "rm a", "rm d"}) {
			t.Fatalf("remove = %+v, calls %v", st, d.calls)
		}
		if !slices.Equal(st.Notes, []string{NoteNetworkKept, NoteVolumeKept}) ||
			!slices.Contains(results(st), "network web_default kept") || !slices.Contains(results(st), "volume web_data kept") {
			t.Errorf("objects = %v, notes %v", results(st), st.Notes)
		}
		if d.project1(t).Deployed == nil {
			t.Error("deployed state gone")
		}

		d.calls, records = nil, nil
		d.s.auditSync = func(ev AuditEvent) error {
			// Nothing of this object has been deleted yet.
			if n := len(d.calls); n != len(records) {
				t.Errorf("record %d after calls %v", len(records), d.calls)
			}
			records = append(records, ev)
			return nil
		}
		st = d.removeAll(t, "alice", true)
		var got []string
		for _, ev := range records {
			if ev.JobID != st.JobID || ev.User != "alice" || ev.Stack != "web" {
				t.Errorf("record = %+v", ev)
			}
			got = append(got, ev.Operation+" "+strings.Join(slices.Concat(ev.Networks, ev.Volumes), ","))
		}
		want := []string{"network_remove_start web_default", "volume_remove_start web_data"}
		if !slices.Equal(got, want) || !slices.Equal(d.calls, []string{"rmnet 1", "rmvol web_data"}) {
			t.Errorf("records = %v, calls %v", got, d.calls)
		}
	})
}

// A source that became forbidden after the job began is not started; a paused
// container is left alone.
func TestStartCheckedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		d.stop(t, "alice")
		d.calls = nil
		d.onCall = func(c string) {
			if c == "start d" {
				d.inspects[appID] = `{"Mounts":[{"Type":"bind","Source":"/proc/1/root"}]}`
			}
		}
		out, err := d.startAll("alice")
		st := d.wait(t, "alice", out, err)
		if st.Outcome != JobFailed || st.Reason != JobReasonStart || !slices.Equal(d.calls, []string{"start d"}) {
			t.Fatalf("start = %+v, calls %v", st, d.calls)
		}

		d.calls, d.onCall = nil, nil
		d.setState(appID, "paused")
		out, err = d.startAll("alice")
		st = d.wait(t, "alice", out, err)
		if st.Outcome != JobApplied || len(d.calls) != 0 || !slices.Contains(results(st), "container web-app-1 unchanged") {
			t.Errorf("paused = %+v, calls %v", st, d.calls)
		}
	})
}

func TestRemoveRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		marker, _ := encodeJSON(jobFile{Version: 1, JobID: strings.Repeat("j", 22), Stack: "web", User: "alice", Kind: KindRemove})
		if err := d.s.store.write("web", jobFileName, marker); err != nil {
			t.Fatal(err)
		}
		d.s.recovering.Store(true)
		if !d.s.recover() || len(d.calls) != 0 {
			t.Fatalf("recover, calls %v", d.calls)
		}
		if pr := d.project1(t); pr.LastOutcome != JobRemovePartial || pr.Deployed == nil {
			t.Errorf("project = %+v", pr)
		}
	})
}

func (d *deployEnv) unregister(actor, name string) (AuditEvent, error) {
	var recorded AuditEvent
	_, err := d.s.Unregister(d.t.Context(), actor, "web", UnregisterRequest{name}, &AuditEvent{},
		func(ev AuditEvent) error { recorded = ev; return nil })
	return recorded, err
}

func TestUnregisterWhileRecovering(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		d.containers, d.all, d.netList = nil, nil, nil
		d.s.recovering.Store(true)
		_, err := d.unregister("alice", "web")
		wantCode(t, err, CodeBusy)
		d.s.recovering.Store(false)
		if _, err := d.unregister("alice", "web"); err != nil {
			t.Fatal(err)
		}
	})
}

// SC-T-17, SC-T-23 (N-2, A-5).
func TestUnregister(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := stack(t)
		wantReason := func(err error, code, reason string) {
			t.Helper()
			e, ok := errors.AsType[*Error](err)
			if !ok || e.Code != code || e.Reason != reason {
				t.Errorf("error = %v, want %s %s", err, code, reason)
			}
		}
		_, err := d.unregister("bob", "web")
		wantReason(err, CodeFileReadonly, ReasonOwner)
		_, err = d.unregister("alice", "web")
		wantReason(err, CodeConflict, ReasonResources)
		d.containers, d.all = nil, nil
		_, err = d.unregister("alice", "web")
		wantReason(err, CodeConflict, ReasonResources) // the network is left
		d.netList = nil
		_, err = d.unregister("alice", "wrong")
		wantReason(err, CodeDenied, "")

		lookup := d.s.lookup
		owner := func(uid uint32, err error) {
			d.s.lookup = func(name string) (uint32, string, error) {
				if name == "alice" {
					return uid, "/home/alice", err
				}
				return lookup(name)
			}
		}
		owner(0, errors.New("ldap down"))
		_, err = d.unregister("bob", "web")
		wantReason(err, CodeFileReadonly, ReasonAccount)
		if d.project1(t) == nil {
			t.Fatal("gone")
		}
		owner(0, user.UnknownUserError("alice"))
		ev, err := d.unregister("bob", "web")
		if err != nil || ev.OldOwner != "alice" || ev.Reason != auditOwnerGone {
			t.Fatalf("unregister = %+v, %v", ev, err)
		}
		if _, _, err := d.s.store.load("web"); err == nil {
			t.Error("still registered")
		}
		if _, err := os.Stat(d.real(ownDir + "/compose.yaml")); err != nil {
			t.Error("file gone:", err)
		}
	})
}
