package compose

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const ownFile = `[{"Path":"/etc/own.conf","Kind":1}]`

// UR-T-10: with pull "always" a changed container warns, is confirmed on every
// run and binds the code only.
func TestWritableLayerCompose(t *testing.T) {
	d := deployed1(t, service(""))
	d.container("running", 0, "unless-stopped", "")
	d.changes = map[string]string{testContainerID: ownFile}

	if res := d.checkPull(t, PullMissing); slices.Contains(res.NeedsAck, AckWritableLayer) {
		t.Errorf("pull missing: needsAck %v", res.NeedsAck)
	}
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

func TestDecodeDeployAcknowledged(t *testing.T) {
	body := `{"confirmNonce":"n","acknowledged":["warnings","takeover","foreign_draft","origin_unverified","writable_layer"]}`
	if _, err := DecodeDeploy(strings.NewReader(body)); err != nil {
		t.Errorf("DecodeDeploy: %v", err)
	}
}
