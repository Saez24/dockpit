package compose

import (
	"context"
	"slices"
	"testing"
)

const (
	proofDigest = "nginx@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	otherDigest = "redis@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// proofsFake proves the digest entries in proven.
type proofsFake struct {
	proven []string
	loaded []string
}

func (p *proofsFake) Unverified(context.Context) func(string, []string) bool {
	return func(_ string, digests []string) bool {
		return !slices.ContainsFunc(digests, func(d string) bool { return slices.Contains(p.proven, d) })
	}
}

func (p *proofsFake) RecordLoaded(refs ...string) { p.loaded = append(p.loaded, refs...) }

func inspectWith(id string, digests ...string) string {
	out := `{"Id":"` + id + `","RepoDigests":[`
	for i, d := range digests {
		if i > 0 {
			out += ","
		}
		out += `"` + d + `"`
	}
	return out + `]}`
}

func (d *deployEnv) checkPull(t *testing.T, pull string) CheckResult {
	t.Helper()
	res, err := d.s.Check(t.Context(), "alice", grant, "web",
		CheckRequest{Source: SourceFile, Revision: d.rev, Pull: pull}, &AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// UR-T-8: with pull "always" an image without proof is a warning that every
// run has to confirm; a successful run records what it loaded.
func TestOriginUnverifiedCompose(t *testing.T) {
	d := deployed1(t, service(""))
	proofs := &proofsFake{}
	d.s.proofs = proofs

	// Nothing local and no container: nothing can be replaced.
	if res := d.checkPull(t, PullAlways); slices.Contains(res.NeedsAck, AckOriginUnverified) {
		t.Errorf("first deployment: needsAck %v", res.NeedsAck)
	}

	d.images = map[string]string{"nginx": inspectWith("sha256:1", proofDigest, otherDigest),
		"sha256:1": inspectWith("sha256:1", proofDigest)}
	if res := d.checkPull(t, PullMissing); slices.Contains(res.NeedsAck, AckOriginUnverified) {
		t.Errorf("pull missing: needsAck %v", res.NeedsAck)
	}
	res := d.checkPull(t, PullAlways)
	if !slices.Equal(res.NeedsAck, []string{AckOriginUnverified}) ||
		!slices.Equal(warningCodes(res), []string{WarnOriginUnverified}) || res.Warnings[0].Service != "app" {
		t.Fatalf("needsAck %v, warnings %+v", res.NeedsAck, res.Warnings)
	}
	_, err := d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: []string{AckWarnings}}, nil)
	wantCode(t, err, CodeAckRequired)

	res = d.checkPull(t, PullAlways)
	if _, err := d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}, nil); err != nil {
		t.Fatal(err)
	}
	d.s.wg.Wait()
	// Only the digest of the repository of the reference is recorded.
	if !slices.Equal(proofs.loaded, []string{proofDigest}) {
		t.Errorf("recorded %v", proofs.loaded)
	}
	// Asked again on the next run although it was confirmed before (R-3), and
	// shown as new, not among the confirmed warnings.
	if res := d.checkPull(t, PullAlways); !slices.Contains(res.NeedsAck, AckOriginUnverified) ||
		len(res.Warnings) != 1 || !res.Warnings[0].New || slices.Contains(res.NeedsAck, AckWarnings) {
		t.Errorf("second run: needsAck %v, warnings %+v", res.NeedsAck, res.Warnings)
	}
	proofs.proven = []string{proofDigest}
	if res := d.checkPull(t, PullAlways); slices.Contains(res.NeedsAck, AckOriginUnverified) ||
		slices.Contains(warningCodes(res), WarnOriginUnverified) {
		t.Errorf("proven: %v %v", res.NeedsAck, warningCodes(res))
	}
}

// A run without pull "always" records nothing.
func TestNothingRecordedWithoutPull(t *testing.T) {
	d := deployed1(t, service(""))
	proofs := &proofsFake{}
	d.s.proofs = proofs
	d.images = map[string]string{"nginx": inspectWith("sha256:1", proofDigest), "sha256:1": inspectWith("sha256:1", proofDigest)}
	d.start(t)
	if len(proofs.loaded) != 0 {
		t.Errorf("recorded %v", proofs.loaded)
	}
}

// The reference means another image than the container runs: what was loaded
// is not shown, so nothing is recorded.
func TestNothingRecordedForAnotherImage(t *testing.T) {
	d := deployed1(t, service(""))
	proofs := &proofsFake{}
	d.s.proofs = proofs
	d.images = map[string]string{"nginx": inspectWith("sha256:2", proofDigest), "sha256:1": inspectWith("sha256:1", proofDigest)}
	res := d.checkPull(t, PullAlways)
	out, err := d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.s.wg.Wait()
	if st, err := d.s.Job("alice", out.JobID, 0); err != nil || st.Outcome != JobApplied {
		t.Fatalf("job = %+v, %v", st, err)
	}
	if len(proofs.loaded) != 0 {
		t.Errorf("recorded %v", proofs.loaded)
	}
}
