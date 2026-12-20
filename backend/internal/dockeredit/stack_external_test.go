package dockeredit

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

// EF-T-17: which missing external networks apply may create.
func TestExternalNetworkCreatable(t *testing.T) {
	f := newApplyFixture(t)
	for _, tt := range []struct {
		name string
		want bool
	}{
		{"proxy", true},
		{"proxy_net", true},
		{"0123456789ab-net", true},
		{"0123456789a", true},
		{"bridge", false},
		{"host", false},
		{"none", false},
		{"0123456789ab", false},
		{strings.Repeat("a", 64), false},
		{testStackName + "_back", false},
	} {
		got, err := f.s.externalNetworkCreatable(testStackName, tt.name)
		if err != nil || got != tt.want {
			t.Errorf("externalNetworkCreatable(%q) = (%v, %v), want %v", tt.name, got, err, tt.want)
		}
	}
}

func (f *applyFixture) addExternalNetwork() {
	f.def.Networks["proxy"] = StackNetwork{Name: "proxy", External: true}
	app := f.def.Services["app"]
	app.Spec.Network.Networks = append(app.Spec.Network.Networks, NetworkAttachment{Name: "proxy"})
	f.def.Services["app"] = app
}

// EF-T-10: the missing external network is announced, created without
// project or stack labels and journalled with version 9.
func TestStackApplyCreatesExternalNetwork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		f.addExternalNetwork()
		checked, err := f.s.ValidateStack(t.Context(), f.user, testStackName, "ignored by the fake parser")
		if err != nil || !checked.Valid || !slices.ContainsFunc(checked.Findings, func(x StackFinding) bool {
			return x.Code == CodeNetworkExternalCreate && x.Path == "networks.proxy"
		}) {
			t.Fatalf("ValidateStack = (%+v, %v)", checked, err)
		}
		preview, err := f.preview(t)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(preview.NetworksCreated, func(n StackNetworkCreated) bool { return n.Name == "proxy" })
		if i < 0 || !preview.NetworksCreated[i].External || len(preview.NetworksCreated[i].Subnets) != 0 {
			t.Fatalf("networksCreated = %+v", preview.NetworksCreated)
		}
		_, st := f.run(t)
		if st.Outcome == nil || *st.Outcome != OutcomeApplied {
			t.Fatalf("status = %+v", st)
		}
		n := f.ae.nets["proxy"]
		if n == nil || n.Internal || n.EnableIPv6 || len(n.Labels) != 1 || n.Labels[JobLabel] == "" {
			t.Fatalf("network = %+v", n)
		}
	})
}

// EF-T-10: the rollback removes the network the job created; EF-T-17: also
// after a crash before the journal learned its ID.
func TestStackApplyExternalNetworkUndone(t *testing.T) {
	t.Run("failed check", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newApplyFixture(t)
			f.addExternalNetwork()
			// default takes the first subnet, proxy a public one.
			f.ae.assign = []string{"10.60.0.0/24", "100.64.0.0/24"}
			_, st := f.run(t)
			if st.Outcome == nil || *st.Outcome != OutcomeRolledBack || st.Code != CodeNetworkNotPrivate {
				t.Fatalf("status = %+v", st)
			}
			if len(f.ae.nets) != 0 {
				t.Errorf("networks left: %v", f.ae.nets)
			}
		})
	})
	t.Run("crash without id", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newApplyFixture(t)
			delete(f.def.Networks, "default")
			for name, svc := range f.def.Services {
				svc.Spec.Network.Networks = []NetworkAttachment{{Name: "proxy"}}
				f.def.Services[name] = svc
			}
			f.def.Networks["proxy"] = StackNetwork{Name: "proxy", External: true}
			f.s.jobs.crash = func(p string) bool { return p == "call:"+stackIntentNetwork }
			if _, _, err := f.apply(t, f.previewNonce(t)); err != nil {
				t.Fatal(err)
			}
			f.s.Wait()
			js := openStackJournals(t, f.s)
			if len(js) != 1 || js[0].Version != journalVersionStackExternal ||
				!js[0].NetworksCreated[0].External || js[0].NetworksCreated[0].ID != "" {
				t.Fatalf("journal = %+v", js)
			}
			s2 := f.restart(t)
			s2.recoverAll(t.Context())
			if len(f.ae.nets) != 0 || len(openStackJournals(t, s2)) != 0 {
				t.Errorf("left: %v, journal %v", f.ae.nets, openStackJournals(t, s2))
			}
		})
	})
}
