package compose

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// References from outside (registry spec §6.3, N-15).

// outside adds a container with the given host config that the run does not
// replace.
func (d *deployEnv) outside(name, key, value string) {
	id := hashHex([]byte("outside " + name))
	d.all = append(d.all, dockeredit.ContainerSummary{ID: id, Names: []string{"/" + name}, State: "running"})
	d.inspects[id] = `{"HostConfig":{"` + key + `":"` + value + `"}}`
}

func external(t *testing.T, res CheckResult) (names []string, total int, complete, found bool) {
	t.Helper()
	for _, w := range res.Warnings {
		if w.Code != WarnContainerReference {
			continue
		}
		var v struct {
			Containers []string `json:"containers"`
			Total      int      `json:"total"`
			Complete   bool     `json:"complete"`
		}
		if err := json.Unmarshal([]byte(w.Value), &v); err != nil {
			t.Fatalf("value %q: %v", w.Value, err)
		}
		if !w.New || !slices.Contains(res.NeedsAck, AckContainerReference) {
			t.Errorf("not asked for: %+v %v", w, res.NeedsAck)
		}
		return v.Containers, v.Total, v.Complete, true
	}
	if slices.Contains(res.NeedsAck, AckContainerReference) {
		t.Error("asked without warning")
	}
	return nil, 0, false, false
}

func TestExternalReferences(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		vpn := runs("vpn").id()
		for _, c := range []struct {
			name, key, value string
			want             bool
		}{
			{"by id", "NetworkMode", "container:" + vpn, true},
			{"by short id", "IpcMode", "container:" + vpn[:12], true},
			{"by name", "PidMode", "container:web-vpn-1", true},
			{"by name with slash", "NetworkMode", "container:/web-vpn-1", true},
			{"other target", "NetworkMode", "container:web-other-1", false},
			{"no reference", "NetworkMode", "bridge", false},
		} {
			d := deployedStack(t, svcVPN+svcClient+svcOther, runs("vpn"), runs("client"), runs("other"))
			d.outside("lone", c.key, c.value)
			// A service update and the update of the whole stack.
			for _, whole := range []bool{false, true} {
				res, err := d.checkServices("vpn")
				if whole {
					res, err = d.checkDeployed("alice", PullAlways)
				}
				if err != nil {
					t.Fatal(err)
				}
				names, total, complete, found := external(t, res)
				want := c.want || whole && c.value == "container:web-other-1"
				if found != want || want && (!slices.Equal(names, []string{"lone"}) || total != 1 || !complete) {
					t.Errorf("%s, whole %v: %v %d %v %v", c.name, whole, names, total, complete, found)
				}
			}
		}
	})
}

// Who belongs to the stack: a dependent by service: is replaced with its
// target, one by container:, an orphan and one outside the selection are not.
func TestExternalReferencesOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		services := svcVPN + svcClient + `"ref":{"image":"redis","network_mode":"container:web-vpn-1"}`
		d := deployedStack(t, services, runs("vpn"), runs("client"), runs("ref"), runs("orphan"))
		vpn := runs("vpn").id()
		for _, c := range []ctr{runs("client"), runs("ref"), runs("orphan")} {
			d.inspects[c.id()] = `{"HostConfig":{"NetworkMode":"container:` + vpn + `"}}`
		}
		res, err := d.checkDeployed("alice", PullAlways)
		if err != nil {
			t.Fatal(err)
		}
		if names, _, _, _ := external(t, res); !slices.Equal(names, []string{"web-orphan-1", "web-ref-1"}) {
			t.Errorf("names = %v", names)
		}
		// Bringing the unchanged state back replaces nothing.
		res, err = d.checkDeployed("alice", PullMissing)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, found := external(t, res); found {
			t.Error("warned without a replacement")
		}
		// Another image behind a running container is a replacement.
		d.containers[slices.IndexFunc(d.containers, func(c dockeredit.StackContainer) bool { return c.ID == vpn })].ImageID = newImage
		res, err = d.checkDeployed("alice", PullMissing)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, found := external(t, res); !found {
			t.Error("image change not seen")
		}
	})
}

func TestExternalReferencesFailClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployedStack(t, svcVPN+svcOther, runs("vpn"), runs("other"))
		d.outside("lone", "NetworkMode", "bridge")
		d.inspects[hashHex([]byte("outside lone"))] = `broken`
		res, err := d.checkServices("vpn")
		if err != nil {
			t.Fatal(err)
		}
		if _, total, complete, found := external(t, res); !found || complete || total != 0 {
			t.Errorf("unreadable: %d %v %v", total, complete, found)
		}
		d.set(runs("vpn"), runs("other"))
		for i := range maxReferenceInspects + 1 {
			d.outside("c"+strconv.Itoa(i), "NetworkMode", "bridge")
		}
		res, err = d.checkServices("vpn")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, complete, found := external(t, res); !found || complete {
			t.Errorf("limit: %v %v", complete, found)
		}
	})
}

// Names are bounded and clean, the confirmation is needed on every run and a
// new referrer refuses it.
func TestExternalReferencesConfirmed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployedStack(t, svcVPN+svcOther, runs("vpn"), runs("other"))
		for i := range 25 {
			d.outside(string(rune('a'+i))+"\u202e"+strings.Repeat("x", 300), "NetworkMode", "container:web-vpn-1")
		}
		res, err := d.checkServices("vpn")
		if err != nil {
			t.Fatal(err)
		}
		names, total, complete, _ := external(t, res)
		if len(names) != maxReferenceNames || total != 25 || !complete ||
			slices.ContainsFunc(names, func(n string) bool { return len(n) > maxReferenceName || strings.ContainsRune(n, '\u202e') }) {
			t.Errorf("names = %v, %d", names, total)
		}
		_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce}, nil)
		wantCode(t, err, CodeAckRequired)
		res, err = d.checkServices("vpn")
		if err != nil {
			t.Fatal(err)
		}
		// Sorts behind the shown ones: still part of what was confirmed.
		d.outside("zzz", "NetworkMode", "container:web-vpn-1")
		_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}, nil)
		wantCode(t, err, CodeConflict)
		d.after(replaced("vpn", "running"), runs("other"))
		for range 2 {
			if st := d.runServices(t, "vpn"); st.Outcome != JobApplied {
				t.Fatalf("status = %+v", st)
			}
			d.outside("lone", "NetworkMode", "container:web-vpn-12")
		}
		res, err = d.checkServices("vpn")
		if err != nil || !slices.Contains(res.NeedsAck, AckContainerReference) {
			t.Errorf("third run: %v, %v", res.NeedsAck, err)
		}
	})
}

// A takeover of a service update covers the selection only (N4); the rest is
// named as remaining.
func TestSelectionTakeover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployedStack(t, svcVPN+svcOther, runs("vpn"), runs("other"))
		for i := range d.containers {
			c := &d.containers[i]
			c.Labels[labelWorkingDir] = "/elsewhere"
			d.inspects[c.ID] = `{"Name":"/web-` + c.Labels[labelService] + `-1","Config":{"Image":"nginx"}}`
		}
		if err := d.s.update("web", func(p *project) { p.Takeover = nil }); err != nil {
			t.Fatal(err)
		}
		res, err := d.checkServices("vpn")
		if err != nil {
			t.Fatal(err)
		}
		tk := res.Takeover
		if tk == nil || len(tk.Services) != 1 || tk.Services[0].Service != "vpn" ||
			!slices.Equal(tk.Remaining, []string{"other"}) || !slices.Contains(res.NeedsAck, AckTakeover) {
			t.Fatalf("takeover = %+v, %v", tk, res.NeedsAck)
		}
		d.up.run = func(context.Context, func(string, bool)) upResult {
			return upResult{ended: true, inactive: true, exit: 1}
		}
		_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck,
			ConfirmName: "web"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		d.s.wg.Wait()
		p, _, _ := d.s.store.load("web")
		if !slices.Equal(p.takeoverIDs(), []string{runs("vpn").id()}) {
			t.Errorf("taken over = %v", p.takeoverIDs())
		}
	})
}

// The audit of a refused deployment names the services and what was asked;
// that of a failed one the services that lost containers (N2).
func TestSelectionAudit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployedStack(t, svcVPN+svcClient+svcOther, runs("vpn"), runs("client"), runs("other"))
		d.outside("lone", "NetworkMode", "container:web-vpn-1")
		res, err := d.checkServices("vpn")
		if err != nil {
			t.Fatal(err)
		}
		refused := func(req DeployRequest, code string) {
			t.Helper()
			ev := &AuditEvent{}
			_, err := d.s.Deploy(t.Context(), "alice", grant, "web", req, ev, nil)
			wantCode(t, err, code)
			if !slices.Equal(ev.Services, []string{"client", "vpn"}) || !slices.Contains(ev.NeedsAck, AckContainerReference) {
				t.Errorf("%s: services %v, needsAck %v", code, ev.Services, ev.NeedsAck)
			}
		}
		refused(DeployRequest{ConfirmNonce: res.ConfirmNonce}, CodeAckRequired)
		if res, err = d.checkServices("vpn"); err != nil {
			t.Fatal(err)
		}
		d.engineErr = context.Canceled
		refused(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}, CodeDockerUnavailable)
		d.engineErr = nil
		d.after(replaced("vpn", "running"), replaced("client", "running"), idles("other"))
		if st := d.runServices(t, "vpn"); st.Outcome != JobFailed {
			t.Fatalf("status = %+v", st)
		}
		if ev := d.events[len(d.events)-1]; !slices.Equal(ev.Lost, []string{"other"}) {
			t.Errorf("lost = %v", ev.Lost)
		}
	})
}
