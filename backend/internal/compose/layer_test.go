package compose

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const ownFile = `[{"Path":"/etc/own.conf","Kind":1}]`

// UR-T-10: with pull "always" a changed container warns, is confirmed on every
// run and binds the code only.
func TestWritableLayerCompose(t *testing.T) {
	d := deployed1(t, service(""))
	d.container("running", 0, "unless-stopped", "")
	d.changes = map[string]string{testContainerID: ownFile}

	ev := &AuditEvent{}
	res, err := d.s.Check(t.Context(), "alice", grant, "web",
		CheckRequest{Source: SourceFile, Revision: d.rev, Pull: PullAlways}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.NeedsAck, []string{AckWritableLayer}) || len(res.Warnings) != 1 {
		t.Fatalf("needsAck %v, warnings %+v", res.NeedsAck, res.Warnings)
	}
	w := res.Warnings[0]
	if w.Code != WarnWritableLayer || w.Service != "app" || !w.New || w.Changes == nil || w.Changes.Total != 1 ||
		!slices.Equal(w.Changes.Paths, []string{"/etc/own.conf"}) || strings.Contains(w.Value, "own.conf") {
		t.Errorf("warning = %+v %+v", w, w.Changes)
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if ev.ChangedFiles != 1 || strings.Contains(string(raw), "own.conf") {
		t.Errorf("audit = %s", raw)
	}

	_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: []string{AckWarnings}}, nil)
	wantCode(t, err, CodeAckRequired)
	if len(d.up.runs) != 0 || len(d.calls) != 0 {
		t.Fatalf("docker changed: %v %v", d.up.runs, d.calls)
	}

	// Other files alone are no change.
	res = d.checkPull(t, PullAlways)
	d.changes[testContainerID] = `[{"Path":"/a","Kind":2},{"Path":"/b","Kind":1}]`
	if _, err := d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}, nil); err != nil {
		t.Fatal(err)
	}
	d.s.wg.Wait()

	// Asked again after a confirmed run (R-3).
	if res := d.checkPull(t, PullAlways); !slices.Contains(res.NeedsAck, AckWritableLayer) {
		t.Errorf("second run: needsAck %v", res.NeedsAck)
	}

	// A warning that appears after the check is a conflict.
	d.changes[testContainerID] = `[]`
	res = d.checkPull(t, PullAlways)
	if slices.Contains(res.NeedsAck, AckWritableLayer) {
		t.Fatalf("untouched: needsAck %v", res.NeedsAck)
	}
	d.changes[testContainerID] = ownFile
	_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: []string{AckWritableLayer, AckWarnings}}, nil)
	wantCode(t, err, CodeConflict)

	// Unreadable: warned, without a count.
	d.changes[testContainerID] = `{`
	res = d.checkPull(t, PullAlways)
	if !slices.Contains(res.NeedsAck, AckWritableLayer) || res.Warnings[0].Changes.Complete || res.Warnings[0].Changes.Total != 0 {
		t.Errorf("unreadable: %v %+v", res.NeedsAck, res.Warnings)
	}
}

// N-11, N-13: with pull "missing" the first deployment warns about every
// container of the model, later ones about those made in another folder.
func TestWritableLayerTakeover(t *testing.T) {
	const clean, unreadable = `[]`, `{`
	ownID := strings.Repeat("c", 64)
	container := func(id, service, dir string) dockeredit.StackContainer {
		return dockeredit.StackContainer{ID: id, Labels: map[string]string{
			labelProject: "web", labelService: service, labelWorkingDir: dir}}
	}
	const dir, other = "/home/alice/compose/web", "/srv/other"
	foreign := container(testContainerID, "app", other)
	for _, c := range []struct {
		name       string
		first      bool // never deployed by Dockpit
		containers []dockeredit.StackContainer
		changes    map[string]string
		warns      bool
		files      int
		complete   bool
	}{
		{name: "changed foreign container", containers: []dockeredit.StackContainer{foreign},
			changes: map[string]string{testContainerID: ownFile}, warns: true, files: 1, complete: true},
		{name: "clean foreign container", containers: []dockeredit.StackContainer{foreign},
			changes: map[string]string{testContainerID: clean}},
		{name: "unreadable changes fail closed", containers: []dockeredit.StackContainer{foreign},
			changes: map[string]string{testContainerID: unreadable}, warns: true},
		// Started on the console from the same folder.
		{name: "first deployment, own changed", first: true,
			containers: []dockeredit.StackContainer{container(ownID, "app", dir)},
			changes:    map[string]string{ownID: ownFile}, warns: true, files: 1, complete: true},
		{name: "first deployment, own clean", first: true,
			containers: []dockeredit.StackContainer{container(ownID, "app", dir)},
			changes:    map[string]string{ownID: clean}},
		{name: "first deployment, outside the model", first: true,
			containers: []dockeredit.StackContainer{container(ownID, "gone", dir)},
			changes:    map[string]string{ownID: ownFile}},
		{name: "changed own container", containers: []dockeredit.StackContainer{container(ownID, "app", dir)},
			changes: map[string]string{ownID: ownFile}},
		{name: "own changed, foreign clean",
			containers: []dockeredit.StackContainer{container(ownID, "app", dir), foreign},
			changes:    map[string]string{ownID: ownFile, testContainerID: clean}},
		{name: "own and foreign changed",
			containers: []dockeredit.StackContainer{container(ownID, "app", dir), foreign},
			changes:    map[string]string{ownID: ownFile, testContainerID: ownFile}, warns: true, files: 1, complete: true},
		// Compose leaves it running: the model, with its active profiles,
		// does not have the service.
		{name: "foreign container outside the model",
			containers: []dockeredit.StackContainer{container(testContainerID, "gone", other)},
			changes:    map[string]string{testContainerID: ownFile}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := deployed1(t, service(""))
				if !c.first {
					d.start(t)
				}
				runs, calls := len(d.up.runs), len(d.calls)
				d.containers, d.changes = c.containers, c.changes
				d.inspects = map[string]string{}
				for _, container := range c.containers {
					d.inspects[container.ID] = `{"Name":"/web_app_1","HostConfig":{}}`
				}
				ev := &AuditEvent{}
				res, err := d.s.Check(t.Context(), "alice", grant, "web",
					CheckRequest{Source: SourceFile, Revision: d.rev, Pull: PullMissing}, ev)
				if err != nil {
					t.Fatal(err)
				}
				if got := slices.Contains(res.NeedsAck, AckWritableLayer); got != c.warns {
					t.Fatalf("needsAck %v, warnings %+v", res.NeedsAck, res.Warnings)
				}
				if ev.ChangedFiles != c.files {
					t.Errorf("audit changed files = %d, want %d", ev.ChangedFiles, c.files)
				}
				i := slices.IndexFunc(res.Warnings, func(w Warning) bool { return w.Code == WarnWritableLayer })
				if (i >= 0) != c.warns {
					t.Fatalf("warnings %+v", res.Warnings)
				}
				if !c.warns {
					return
				}
				if w := res.Warnings[i]; w.Service != "app" || !w.New || w.Changes == nil ||
					w.Changes.Total != c.files || w.Changes.Complete != c.complete {
					t.Errorf("warning = %+v %+v", w, w.Changes)
				}
				without := slices.DeleteFunc(slices.Clone(res.NeedsAck), func(a string) bool { return a == AckWritableLayer })
				_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: without}, nil)
				wantCode(t, err, CodeAckRequired)
				if len(d.up.runs) != runs || len(d.calls) != calls {
					t.Errorf("docker changed: %v %v", d.up.runs, d.calls)
				}
			})
		})
	}
}

// The check inside Deploy measures the takeover again (R-4).
func TestWritableLayerTakeoverAfterCheck(t *testing.T) {
	d, req := takenOver(t, service(""))
	d.changes = map[string]string{testContainerID: ownFile}
	req.Acknowledged = append(req.Acknowledged, AckWritableLayer)
	_, err := d.deploy(req, nil)
	wantCode(t, err, CodeConflict)
	if len(d.up.runs) != 0 || len(d.calls) != 0 {
		t.Errorf("docker changed: %v %v", d.up.runs, d.calls)
	}
}

// A confirmed takeover whose up failed leaves the old containers: the next run
// asks again, although they count as own by then.
func TestWritableLayerRetry(t *testing.T) {
	for _, c := range []struct {
		name  string
		first bool
	}{{"first deployment", true}, {"deployed before", false}} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := deployed1(t, service(""))
				if !c.first {
					d.start(t)
				}
				d.container("running", 0, "always", "")
				d.containers[0].Labels[labelWorkingDir] = "/srv/other"
				d.changes = map[string]string{testContainerID: ownFile}
				d.up.run = func(context.Context, func(string, bool)) upResult {
					return upResult{ended: true, inactive: true, exit: 1}
				}
				req := d.request(t)
				req.ConfirmName = "web"
				if _, err := d.deploy(req, nil); err != nil {
					t.Fatal(err)
				}
				d.s.wg.Wait()
				if ids := d.confirmedIDs(t); !slices.Contains(ids, testContainerID) {
					t.Fatalf("confirmed = %v", ids)
				}
				runs, calls := len(d.up.runs), len(d.calls)

				res := d.checkPull(t, PullMissing)
				if slices.Contains(res.NeedsAck, AckTakeover) || !slices.Contains(res.NeedsAck, AckWritableLayer) {
					t.Fatalf("needsAck = %v", res.NeedsAck)
				}
				without := slices.DeleteFunc(res.NeedsAck, func(a string) bool { return a == AckWritableLayer })
				_, err := d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: without}, nil)
				wantCode(t, err, CodeAckRequired)
				if len(d.up.runs) != runs || len(d.calls) != calls {
					t.Errorf("docker changed: %v %v", d.up.runs, d.calls)
				}
			})
		})
	}
}

func TestDecodeDeployAcknowledged(t *testing.T) {
	body := `{"confirmNonce":"n","acknowledged":["warnings","takeover","foreign_draft","origin_unverified","writable_layer"]}`
	if _, err := DecodeDeploy(strings.NewReader(body)); err != nil {
		t.Errorf("DecodeDeploy: %v", err)
	}
}
