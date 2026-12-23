package dockeredit

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const ownFile = `[{"Path":"/etc/own.conf","Kind":1}]`

func setChanges(e *fakeEngine, id, raw string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.changes == nil {
		e.changes = map[string]string{}
	}
	e.changes[id] = raw
}

// UR-T-10: the warning of the preview, its changes and what the audit holds.
func TestUpdatePreviewWritableLayer(t *testing.T) {
	s, e, _, _ := newUpdateService(t, nil)
	if res := updatePreview(t, s, false); slices.Contains(res.Warnings, WarnWritableLayer) || res.Impact.Changes != nil {
		t.Errorf("untouched: %v %+v", res.Warnings, res.Impact.Changes)
	}
	setChanges(e, jfID, ownFile)
	res, ev, err := s.UpdatePreview(t.Context(), "anna", testGrant, jfID, updateReq(false))
	if err != nil {
		t.Fatal(err)
	}
	c := res.Impact.Changes
	if !slices.Contains(res.Warnings, WarnWritableLayer) || c == nil || c.Total != 1 || !c.Complete ||
		!slices.Equal(c.Paths, []string{"/etc/own.conf"}) {
		t.Fatalf("warnings %v, changes %+v", res.Warnings, c)
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if ev.ChangedFiles != 1 || strings.Contains(string(raw), "own.conf") {
		t.Errorf("audit = %s", raw)
	}
}

// freshPreview previews past the rate of the gate, which is covered elsewhere.
func freshPreview(t *testing.T, s *Service) *UpdatePreviewResult {
	t.Helper()
	s.updateGate.mu.Lock()
	s.updateGate.buckets = map[string]bucket{}
	s.updateGate.active = map[string]int{}
	s.updateGate.mu.Unlock()
	return updatePreview(t, s, false)
}

// UR-T-10: without every warning acknowledged nothing is written.
func TestUpdateApplyAckRequired(t *testing.T) {
	s, e, _, src := newUpdateService(t, nil)
	src.containers = []string{"other"}
	setChanges(e, jfID, ownFile)
	res := freshPreview(t, s)
	if len(res.Warnings) < 2 {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	lists := [][]string{nil, {}, {"warnings"}}
	for i := range res.Warnings {
		lists = append(lists, slices.Delete(slices.Clone(res.Warnings), i, i+1))
	}
	for _, ack := range lists {
		nonce := freshPreview(t, s).ConfirmNonce
		req := &UpdateApplyRequest{ConfirmNonce: nonce, Acknowledged: ack, ConfirmName: "jellyfin"}
		if _, ev, err := s.UpdateApply(t.Context(), "anna", testGrant, jfID, req); !isCode(err, ErrCodeAckRequired) || ev.Note != ErrCodeAckRequired {
			t.Errorf("acknowledged %v: %v", ack, err)
		}
		req.Acknowledged = res.Warnings
		if _, _, err := s.UpdateApply(t.Context(), "anna", testGrant, jfID, req); !isCode(err, ErrCodeDenied) {
			t.Errorf("nonce used twice: %v", err)
		}
	}
	if len(e.callLog()) != 0 {
		t.Errorf("docker writes: %q", e.callLog())
	}
	// Exactly the warnings of the plan, in any order and without a name.
	ack := slices.Clone(res.Warnings)
	slices.Reverse(ack)
	nonce := freshPreview(t, s).ConfirmNonce
	if _, _, err := s.UpdateApply(t.Context(), "anna", testGrant, jfID,
		&UpdateApplyRequest{ConfirmNonce: nonce, Acknowledged: ack, ConfirmName: "anything"}); err != nil {
		t.Fatal(err)
	}
	s.Wait()
}

// UR-T-10: apply measures again. A new warning is a conflict.
func TestUpdateApplyNewWarning(t *testing.T) {
	tests := map[string]func(e *fakeEngine, src *fakeSource){
		"writable_layer": func(e *fakeEngine, _ *fakeSource) { setChanges(e, jfID, ownFile) },
		"unreadable":     func(e *fakeEngine, _ *fakeSource) { setChanges(e, jfID, `{`) },
		"shared_tag":     func(_ *fakeEngine, src *fakeSource) { src.stacks = []string{"web"} },
		"origin":         func(_ *fakeEngine, src *fakeSource) { src.cand.OriginUnverified = true },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			s, e, _, src := newUpdateService(t, nil)
			nonce := updatePreview(t, s, false).ConfirmNonce
			change(e, src)
			// Acknowledging it in advance does not help.
			if _, _, err := updateApply(t, s, nonce); !isCode(err, ErrCodeConflict) {
				t.Errorf("apply: %v", err)
			}
			if len(e.callLog()) != 0 {
				t.Errorf("docker writes: %q", e.callLog())
			}
			assertNoJournal(t, s)
		})
	}
}

// UR-T-10: only the code is bound, not the list behind it.
func TestUpdateApplyChangedPathsAlone(t *testing.T) {
	for name, later := range map[string]string{
		"other files": `[{"Path":"/a","Kind":1},{"Path":"/b","Kind":2}]`,
		"unreadable":  `{`,
		"gone":        `[]`,
	} {
		t.Run(name, func(t *testing.T) {
			s, e, _, _ := newUpdateService(t, nil)
			setChanges(e, jfID, ownFile)
			jobID, st := runUpdate(t, s, false, func() { setChanges(e, jfID, later) })
			if jobID == "" || st.Outcome == nil || *st.Outcome != OutcomeApplied {
				t.Errorf("status = %+v", st)
			}
		})
	}
}

// UR-T-10: the same for a stack, where a warning is bound to its service.
func TestStackUpdateAck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		ids := f.containers(t)
		setChanges(f.e.fakeEngine, ids["app"], ownFile)
		res, err := f.updatePreview(t, stackUpdateReq())
		if err != nil {
			t.Fatal(errText(err))
		}
		codes := map[string]bool{}
		for _, w := range res.Warnings {
			codes[w] = true
		}
		for _, sv := range res.Services {
			for _, w := range sv.Warnings {
				codes[w] = true
			}
			want := sv.Service == "app"
			if got := slices.Contains(sv.Warnings, WarnWritableLayer); got != want || (sv.Impact.Changes != nil) != want {
				t.Errorf("%s: warnings %v, changes %+v", sv.Service, sv.Warnings, sv.Impact.Changes)
			}
		}
		apply := func(nonce string, ack []string) error {
			ev := &AuditEvent{}
			_, err := f.s.ApplyStackUpdate(context.Background(), f.user, testGrant, testStackName,
				&UpdateApplyRequest{ConfirmNonce: nonce, Acknowledged: ack}, ev)
			return err
		}
		f.ae.mu.Lock()
		f.ae.calls = nil
		f.ae.mu.Unlock()
		for code := range codes {
			ack := slices.DeleteFunc(slices.Clone(allWarnings), func(w string) bool { return w == code })
			if err := apply(f.updateNonce(t), ack); !isCode(err, ErrCodeAckRequired) {
				t.Errorf("without %s: %v", code, err)
			}
		}
		if err := apply(f.updateNonce(t), nil); !isCode(err, ErrCodeAckRequired) {
			t.Errorf("without any: %v", err)
		}

		// The same code on a service that did not have it is new.
		nonce := f.updateNonce(t)
		setChanges(f.e.fakeEngine, ids["db"], ownFile)
		if err := apply(nonce, allWarnings); !isCode(err, ErrCodeConflict) {
			t.Errorf("new warning of db: %v", err)
		}
		setChanges(f.e.fakeEngine, ids["db"], `[]`)

		nonce = f.updateNonce(t)
		f.src.containers = []string{"other"}
		if err := apply(nonce, allWarnings); !isCode(err, ErrCodeConflict) {
			t.Errorf("new shared_tag: %v", err)
		}
		f.src.containers = nil
		f.ae.mu.Lock()
		calls := len(f.ae.calls)
		f.ae.mu.Unlock()
		if calls != 0 || f.tag(t) != jfImg {
			t.Errorf("refused applies wrote to docker: %d calls", calls)
		}

		// Other files alone are no conflict.
		nonce = f.updateNonce(t)
		setChanges(f.e.fakeEngine, ids["app"], `[{"Path":"/b","Kind":2}]`)
		if err := apply(nonce, allWarnings); err != nil {
			t.Fatal(errText(err))
		}
		f.s.Wait()
	})
}

func TestDecodeUpdateApply(t *testing.T) {
	const nonce = `"confirmNonce":"abcdefghijklmnopqrstuv"`
	for _, body := range []string{
		`{` + nonce + `}`, `{` + nonce + `,"acknowledged":[]}`, `{` + nonce + `,"acknowledged":["writable_layer"],"confirmName":"x"}`,
	} {
		if _, err := DecodeUpdateApply(strings.NewReader(body)); err != nil {
			t.Errorf("DecodeUpdateApply(%s): %v", body, err)
		}
	}
	for _, body := range []string{
		`{}`, `{"confirmNonce":"short"}`, `{` + nonce + `,"x":1}`, `{` + nonce + `,"acknowledged":"writable_layer"}`,
		`{` + nonce + `,"acknowledged":["Upper"]}`, `{` + nonce + `,"acknowledged":[""]}`,
		`{` + nonce + `,"acknowledged":[` + strings.Repeat(`"a",`, maxAcknowledged) + `"a"]}`,
		`{` + nonce + `,"confirmName":"` + strings.Repeat("a", 129) + `"}`, `{` + nonce + `}{}`,
		`{` + nonce + strings.Repeat(" ", MaxUpdateApplyBody) + `}`,
	} {
		if _, err := DecodeUpdateApply(strings.NewReader(body)); err == nil {
			t.Errorf("DecodeUpdateApply(%.80s) accepted", body)
		}
	}
}

// An apply asks the check for the origin only: a status that changed since the
// preview, e.g. after a failed check run, does not stop it.
func TestStackUpdateApplyIgnoresCheckStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		nonce := f.updateNonce(t)
		f.src.cand.Status = "error"
		if _, _, err := f.updateApply(t, nonce); err != nil {
			t.Fatal(errText(err))
		}
		f.s.Wait()
	})
}

// §6.2 rule 4: a change list that does not arrive before the budget of the
// preview or the apply ends warns; neither fails for it.
func TestStackUpdateSlowChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		f.e.mu.Lock()
		f.e.onChanges = func(ctx context.Context, _ string) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		f.e.mu.Unlock()
		// Less than the 10 s of one list is left of either budget.
		f.src.sharedDelay = StackUpdatePreviewBudget - 8*time.Second
		res, err := f.updatePreview(t, stackUpdateReq())
		if err != nil {
			t.Fatal(errText(err))
		}
		for _, sv := range res.Services {
			if !slices.Contains(sv.Warnings, WarnWritableLayer) || sv.Impact.Changes == nil || sv.Impact.Changes.Complete {
				t.Errorf("%s: %v %+v", sv.Service, sv.Warnings, sv.Impact.Changes)
			}
		}
		f.src.sharedDelay = StackPreviewBudget - 8*time.Second
		if _, _, err := f.updateApply(t, res.ConfirmNonce); err != nil {
			t.Fatal(errText(err))
		}
		f.s.Wait()
	})
}
