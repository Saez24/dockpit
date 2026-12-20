package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// stackTestHost adds the netlink fixture of ST-20 to the edit fake host.
type stackTestHost struct {
	*fakeHost
	records []stackHostPrefix
	err     error
	reads   atomic.Int32
	bridges map[string][]netip.Prefix
}

func (h *stackTestHost) stackNetworksByBridge(_ context.Context, bridges map[string][]netip.Prefix) (stackHostNetworks, error) {
	h.reads.Add(1)
	h.bridges = bridges
	if h.err != nil {
		return stackHostNetworks{}, h.err
	}
	return buildStackHostNetworks(h.records)
}

func hostRoute(prefix string) stackHostPrefix {
	return stackHostPrefix{prefix: netip.MustParsePrefix(prefix), route: true}
}

type stackPlanFixture struct {
	s    *Service
	e    *fakeStackEngine
	h    *stackTestHost
	def  *StackDefinition
	rev  string
	user string
}

func stackTestService(name, image string, networks ...string) StackService {
	spec := EditSpec{Name: "media-" + name + "-1", Image: image, RestartPolicy: RestartPolicy{Name: "no"}, Logging: Logging{Driver: "json-file"}}
	spec.Network.Mode = "custom"
	for _, n := range networks {
		spec.Network.Networks = append(spec.Network.Networks, NetworkAttachment{Name: n})
	}
	return StackService{Spec: spec}
}

// newStackPlanFixture saves a draft for "media" whose parsed form is def.
// The fake parser returns a deep copy, so tests may edit f.def freely.
func newStackPlanFixture(t *testing.T) *stackPlanFixture {
	t.Helper()
	s, e := newStackService(t)
	h := &stackTestHost{fakeHost: s.Host.(*fakeHost), records: []stackHostPrefix{
		{prefix: netip.MustParsePrefix("192.168.178.20/24")},
		hostRoute("192.168.178.0/24"),
		hostRoute("0.0.0.0/0"),
	}}
	s.Host = h
	f := &stackPlanFixture{s: s, e: e, h: h, user: "anna"}
	f.def = &StackDefinition{
		Name:     testStackName,
		Services: map[string]StackService{"app": stackTestService("app", "jellyfin/jellyfin:10.10", "media_default")},
		Networks: map[string]StackNetwork{"default": {Name: "media_default", Driver: "bridge"}},
		Volumes:  map[string]StackVolume{},
		Order:    []string{"app"},
	}
	s.StackParse = func(_ context.Context, _ []byte, name string) (*StackDefinition, []StackFinding, bool) {
		data, err := json.Marshal(f.def)
		if err != nil {
			t.Fatal(err)
		}
		var def StackDefinition
		if err := json.Unmarshal(data, &def); err != nil {
			t.Fatal(err)
		}
		def.Name = name
		return &def, nil, true
	}
	f.rev = saveTestStack(t, s, testStackName)
	return f
}

func (f *stackPlanFixture) preview(t *testing.T) (*StackPreviewResult, error) {
	t.Helper()
	// The 6/min rate is covered by TestStackCheckGate; tests preview often.
	f.s.stackChecks.mu.Lock()
	f.s.stackChecks.rate = stackRate{}
	f.s.stackChecks.mu.Unlock()
	return f.s.PreviewStack(t.Context(), f.user, testGrant, testStackName, &StackPreviewRequest{Revision: f.rev, WaitSeconds: 30})
}

// deploy registers an existing service container in Docker and the label
// inventory, built from the edit fixture.
func (f *stackPlanFixture) deploy(t *testing.T, service, state, hash string) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(readFixture(t, "inspect_jellyfin.json"), &doc); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{
		composeProjectLabel: testStackName, dockpitStackLabel: testStackName,
		composeServiceLabel: service, composeHashLabel: hash,
		"com.docker.compose.foo": "x", "io.dockpit.bar": "y",
	}
	cfg := doc["Config"].(map[string]any)
	for k, v := range labels {
		cfg["Labels"].(map[string]any)[k] = v
	}
	doc["Name"] = "/media-" + service + "-1"
	st := doc["State"].(map[string]any)
	st["Status"], st["Running"] = state, state == "running"
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	f.e.containers[jfID] = raw
	f.e.list = slices.DeleteFunc(f.e.list, func(c ContainerSummary) bool { return c.ID == jfID })
	f.e.list = append(f.e.list, summary(jfID, "media-"+service+"-1", state))
	f.e.containersByLabel = []StackContainer{{ID: jfID, Names: []string{"/media-" + service + "-1"}, ImageID: jfImg, State: state, Labels: labels}}
}

func stackErrCode(err error) (string, *StackFailure) {
	var e *Error
	if !errors.As(err, &e) {
		return "", nil
	}
	return e.Code, e.Stack
}

func findingCodes(fs []StackFinding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return out
}

// ST-T-25, ST-T-56, ST-T-69: rejections of the preview in the order of §9.
func TestStackPreviewRejections(t *testing.T) {
	ipam := func(subnet string) []StackIPAM {
		return []StackIPAM{{Subnet: netip.MustParsePrefix(subnet)}}
	}
	for _, tt := range []struct {
		name     string
		edit     func(t *testing.T, f *stackPlanFixture)
		code     string
		findings []string
	}{
		{"stale revision", func(_ *testing.T, f *stackPlanFixture) {
			f.rev = stackRevision([]byte("services: {}\n"))
		}, ErrCodeStackRevision, nil},
		{"unsupported engine", func(_ *testing.T, f *stackPlanFixture) {
			f.e.version = VersionInfo{APIVersion: "1.41", MinAPIVersion: "1.12"}
		}, ErrCodeStackUnsupported, nil},
		{"parser unavailable", func(_ *testing.T, f *stackPlanFixture) {
			f.s.StackParse = nil
		}, ErrCodeStackUnavailable, nil},
		{"parser slots busy", func(_ *testing.T, f *stackPlanFixture) {
			f.s.StackParse = func(context.Context, []byte, string) (*StackDefinition, []StackFinding, bool) { return nil, nil, false }
		}, ErrCodeRateLimited, nil},
		{"parser findings", func(_ *testing.T, f *stackPlanFixture) {
			f.s.StackParse = func(context.Context, []byte, string) (*StackDefinition, []StackFinding, bool) {
				return nil, []StackFinding{{Code: "yaml_anchor", Path: "services"}}, true
			}
		}, ErrCodeStackInvalid, []string{"yaml_anchor"}},
		{"foreign compose project", func(_ *testing.T, f *stackPlanFixture) {
			f.e.containersByLabel = []StackContainer{{ID: jfID, Labels: map[string]string{composeProjectLabel: testStackName}}}
		}, ErrCodeStackForeign, nil},
		{"image missing", func(_ *testing.T, f *stackPlanFixture) {
			svc := f.def.Services["app"]
			svc.Spec.Image = "missing/image:1"
			f.def.Services["app"] = svc
		}, ErrCodeImageMissing, nil},
		{"netlink unreadable", func(_ *testing.T, f *stackPlanFixture) {
			f.h.err = errors.New("netlink")
		}, ErrCodeStackUnsupported, nil},
		{"subnet equals LAN", func(_ *testing.T, f *stackPlanFixture) {
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: ipam("192.168.178.0/24")}
		}, ErrCodeStackInvalid, []string{CodeNetworkHostOverlap}},
		{"subnet under static route", func(_ *testing.T, f *stackPlanFixture) {
			f.h.records = append(f.h.records, hostRoute("10.8.0.0/16"))
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: ipam("10.8.1.0/24")}
		}, ErrCodeStackInvalid, []string{CodeNetworkHostOverlap}},
		{"subnet under blackhole route", func(_ *testing.T, f *stackPlanFixture) {
			r := hostRoute("10.50.0.0/16")
			r.rejectRoute = true
			f.h.records = append(f.h.records, r)
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: ipam("10.50.0.0/24")}
		}, ErrCodeStackInvalid, []string{CodeNetworkHostOverlap}},
		{"subnet of a Docker network", func(_ *testing.T, f *stackPlanFixture) {
			n := StackNetworkInfo{ID: strings.Repeat("9", 64), Name: "proxy", Driver: "bridge"}
			n.IPAM.Config = []IPAMPool{{Subnet: "172.20.0.0/16"}}
			f.e.networkList = append(f.e.networkList, n)
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: ipam("172.20.5.0/24")}
		}, ErrCodeStackInvalid, []string{CodeNetworkSubnetOverlap}},
		{"public subnet", func(_ *testing.T, f *stackPlanFixture) {
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: ipam("100.64.0.0/24")}
		}, ErrCodeStackInvalid, []string{CodeNetworkNotPrivate}},
		{"subnet too large", func(_ *testing.T, f *stackPlanFixture) {
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: ipam("10.0.0.0/8")}
		}, ErrCodeStackInvalid, []string{CodeInvalidValue}},
		{"IPv6 without subnet", func(_ *testing.T, f *stackPlanFixture) {
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", EnableIPv6: true}
		}, ErrCodeStackInvalid, []string{CodeNetworkIPv6Subnet}},
		{"two stack networks overlap", func(_ *testing.T, f *stackPlanFixture) {
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: ipam("10.1.0.0/24")}
			f.def.Networks["back"] = StackNetwork{Name: "media_back", Driver: "bridge", IPAM: ipam("10.1.0.0/25")}
		}, ErrCodeStackInvalid, []string{CodeNetworkSubnetOverlap, CodeNetworkSubnetOverlap}},
		{"gateway is broadcast", func(_ *testing.T, f *stackPlanFixture) {
			c := ipam("10.1.0.0/24")
			c[0].Gateway = netip.MustParseAddr("10.1.0.255")
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: c}
		}, ErrCodeStackInvalid, []string{CodeInvalidValue}},
		{"missing external network", func(_ *testing.T, f *stackPlanFixture) {
			f.def.Networks["proxy"] = StackNetwork{Name: "media_proxy", External: true}
		}, ErrCodeStackInvalid, []string{CodeNetworkExternalMissing}},
		{"foreign network with project name", func(t *testing.T, f *stackPlanFixture) {
			raw, _ := json.Marshal(map[string]any{"Id": strings.Repeat("8", 64), "Name": "media_default", "Driver": "bridge", "Scope": "local"})
			f.e.networks["media_default"] = raw
		}, ErrCodeStackInvalid, []string{CodeNetworkNameConflict}},
		{"two services share a host port", func(_ *testing.T, f *stackPlanFixture) {
			app := f.def.Services["app"]
			app.Spec.Ports = []Port{{ContainerPort: 80, HostPort: 8080, Protocol: "tcp"}}
			web := stackTestService("web", "jellyfin/jellyfin:10.10", "media_default")
			web.Spec.Ports = app.Spec.Ports
			f.def.Services["app"], f.def.Services["web"] = app, web
			f.def.Order = []string{"app", "web"}
		}, ErrCodePortInUse, []string{CodePortInUse}},
		{"port of another container", func(_ *testing.T, f *stackPlanFixture) {
			app := f.def.Services["app"]
			app.Spec.Ports = []Port{{ContainerPort: 80, HostPort: 9000, Protocol: "tcp"}}
			f.def.Services["app"] = app
		}, ErrCodePortInUse, []string{CodePortInUse}},
		{"network outside the plan", func(_ *testing.T, f *stackPlanFixture) {
			app := f.def.Services["app"]
			app.Spec.Network.Networks = append(app.Spec.Network.Networks, NetworkAttachment{Name: "elsewhere"})
			f.def.Services["app"] = app
		}, ErrCodePolicy, []string{CodeNetworkUnsupported}},
		{"service_healthy without health check", func(_ *testing.T, f *stackPlanFixture) {
			db := stackTestService("db", "jellyfin/jellyfin:10.10", "media_default")
			db.Spec.Healthcheck = &Healthcheck{Test: []string{"NONE"}}
			app := f.def.Services["app"]
			app.DependsOn = map[string]string{"db": "service_healthy"}
			f.def.Services["app"], f.def.Services["db"] = app, db
			f.def.Order = []string{"db", "app"}
		}, ErrCodeStackInvalid, []string{CodeDependsOnHealthcheck}},
		{"paused service", func(t *testing.T, f *stackPlanFixture) {
			f.deploy(t, "app", "paused", strings.Repeat("0", 64))
		}, ErrCodeStackServiceState, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newStackPlanFixture(t)
			tt.edit(t, f)
			got, err := f.preview(t)
			code, failure := stackErrCode(err)
			if got != nil || code != tt.code {
				t.Fatalf("PreviewStack = (%v, %v), want %s", got, err, tt.code)
			}
			if tt.findings != nil && (failure == nil || !slices.Equal(findingCodes(failure.Findings), tt.findings)) {
				t.Errorf("findings = %+v, want %v", failure, tt.findings)
			}
			if code == ErrCodeImageMissing && (failure == nil || len(failure.MissingImages) != 1 || failure.MissingImages[0].Service != "app") {
				t.Errorf("missingImages = %+v", failure)
			}
			if code == ErrCodeStackServiceState && (failure.Service != "app" || failure.State != "paused") {
				t.Errorf("service state failure = %+v", failure)
			}
			if f.s.Nonces.entries != nil && len(f.s.Nonces.entries) != 0 {
				t.Error("a failed preview issued a nonce")
			}
		})
	}
}

// ST-T-27: action per service.
func TestStackPreviewActions(t *testing.T) {
	f := newStackPlanFixture(t)
	first, err := f.preview(t)
	if err != nil {
		t.Fatal(err)
	}
	if first.Services[0].Action != StackActionCreate || len(first.NetworksCreated) != 1 || first.NetworksCreated[0].Name != "media_default" {
		t.Fatalf("new stack: %+v", first)
	}
	hash := f.configHash(t)
	for _, tt := range []struct {
		name, state, hash, image, want string
	}{
		{"unchanged and running", "running", hash, jfImg, ""},
		{"unchanged and stopped", "exited", hash, jfImg, StackActionStart},
		{"created", "created", hash, jfImg, StackActionStart},
		{"other hash", "running", strings.Repeat("1", 64), jfImg, StackActionReplace},
		{"other image", "running", hash, "sha256:" + strings.Repeat("f", 64), StackActionReplace},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newStackPlanFixture(t)
			f.deploy(t, "app", tt.state, tt.hash)
			f.e.containersByLabel[0].ImageID = tt.image
			// The project network exists already, so only the service decides.
			f.ownNetwork(t)
			got, err := f.preview(t)
			if tt.want == "" {
				if code, _ := stackErrCode(err); code != ErrCodeNoChanges {
					t.Fatalf("PreviewStack = (%v, %v), want no_changes", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			sv := got.Services[0]
			if sv.Action != tt.want || sv.OldID != jfID {
				t.Fatalf("action = %s (old %s), want %s", sv.Action, sv.OldID, tt.want)
			}
			if tt.want == StackActionReplace && (sv.Impact == nil || !sv.Impact.Downtime || len(got.Calls) == 0) {
				t.Errorf("replace without impact or calls: %+v", sv)
			}
		})
	}
}

// configHash is the config hash the plan of the fixture definition gives the
// first service.
func (f *stackPlanFixture) configHash(t *testing.T) string {
	t.Helper()
	info, err := f.s.stackEngineInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checked, err := f.s.checkStack(t.Context(), f.user, f.def, info, true, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildStackPlan(f.def, stackRevision([]byte(testStackYAML)), checked)
	if err != nil {
		t.Fatal(err)
	}
	return plan.Services[0].ConfigHash
}

// ownNetwork registers media_default as an existing project network.
func (f *stackPlanFixture) ownNetwork(t *testing.T) {
	t.Helper()
	labels := map[string]string{composeProjectLabel: testStackName, composeNetworkLabel: "default", dockpitStackLabel: testStackName}
	info := StackNetworkInfo{ID: strings.Repeat("6", 64), Name: "media_default", Driver: "bridge", Scope: "local", Labels: labels}
	info.IPAM.Config = []IPAMPool{{Subnet: "172.30.0.0/16", Gateway: "172.30.0.1"}}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	f.e.networks["media_default"] = raw
	f.e.networkList = append(f.e.networkList, info)
	f.e.networksByLabel = []StackResource{{ID: info.ID, Name: info.Name, Labels: labels}}
}

// ST-T-28, ST-T-29 (in part), SA-11: nonce binding and a stable digest.
func TestStackPreviewNonceAndDigest(t *testing.T) {
	f := newStackPlanFixture(t)
	issue := func() *Plan {
		t.Helper()
		res, err := f.preview(t)
		if err != nil {
			t.Fatal(err)
		}
		if res.ConfirmName != testStackName || len(res.ConfirmNonce) != 22 {
			t.Fatalf("confirmation fields: %+v", res)
		}
		p, err := f.s.Nonces.Take(res.ConfirmNonce, f.user, testGrant, KindStack, testStackName, f.s.now())
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := issue()
	if a.Revision != f.rev || a.WaitSeconds != 30 || a.Name != testStackName || a.PlanHash == ([32]byte{}) {
		t.Errorf("unbound plan: %+v", a)
	}
	// Volatile values do not move the digest: a temporary IPv6 address
	// and a cloned route appear between the previews.
	f.h.records = append(f.h.records,
		stackHostPrefix{prefix: netip.MustParsePrefix("fd00::1234/128"), temporary: true},
		stackHostPrefix{prefix: netip.MustParsePrefix("fd00::99/128"), route: true, cloned: true})
	if b := issue(); b.PlanHash != a.PlanHash {
		t.Error("digest changed without a real change")
	}
	f.h.records = append(f.h.records, hostRoute("10.9.0.0/16"))
	if c := issue(); c.PlanHash == a.PlanHash {
		t.Error("digest ignores a new host route (hostNetHash)")
	}
	// ST-T-29: a project volume created by someone else in the meantime.
	f.def.Volumes["data"] = StackVolume{Name: "media_data", Driver: "local"}
	before := issue()
	f.e.volumes["media_data"] = []byte(`{"Name":"media_data","Driver":"local","Labels":{"com.docker.compose.project":"media","com.docker.compose.volume":"data","io.dockpit.stack":"media"}}`)
	if after := issue(); after.PlanHash == before.PlanHash {
		t.Error("digest ignores a volume that now exists")
	}

	res, err := f.preview(t)
	if err != nil {
		t.Fatal(err)
	}
	other := testGrant
	other[0] ^= 1
	for _, tt := range []struct {
		name, user, kind, stack string
		grant                   [32]byte
	}{
		{"edit kind", f.user, KindEdit, testStackName, testGrant},
		{"discard kind", f.user, KindStackDiscard, testStackName, testGrant},
		{"other user", "bert", KindStack, testStackName, testGrant},
		{"other grant", f.user, KindStack, testStackName, other},
		{"other stack", f.user, KindStack, "other", testGrant},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := f.preview(t)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.Nonces.Take(res.ConfirmNonce, tt.user, tt.grant, tt.kind, tt.stack, f.s.now()); !errors.Is(err, ErrNonceInvalid) {
				t.Errorf("Take = %v, want ErrNonceInvalid", err)
			}
		})
	}
	f.s.Nonces.DropGrant(testGrant)
	if _, err := f.s.Nonces.Take(res.ConfirmNonce, f.user, testGrant, KindStack, testStackName, f.s.now()); !errors.Is(err, ErrNonceInvalid) {
		t.Errorf("nonce survived elevate/drop: %v", err)
	}
}

// SA-15, ST-T-66: the generated alias exists only in project networks.
func TestStackPreviewAliases(t *testing.T) {
	f := newStackPlanFixture(t)
	proxy := StackNetworkInfo{ID: strings.Repeat("5", 64), Name: "proxy", Driver: "bridge", Scope: "local"}
	raw, err := json.Marshal(proxy)
	if err != nil {
		t.Fatal(err)
	}
	f.e.networks["proxy"] = raw
	f.def.Networks["proxy"] = StackNetwork{Name: "proxy", Driver: "bridge", External: true}
	f.def.Services["app"] = stackTestService("app", "jellyfin/jellyfin:10.10", "media_default", "proxy")
	res, err := f.preview(t)
	if err != nil {
		t.Fatal(err)
	}
	want := []StackServiceNetwork{
		{Name: "media_default", Project: true, Aliases: []string{"app"}},
		{Name: "proxy", Project: false, Aliases: []string{}},
	}
	got := res.Services[0].Networks
	if len(got) != len(want) {
		t.Fatalf("networks = %+v", got)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Project != want[i].Project || !slices.Equal(got[i].Aliases, want[i].Aliases) {
			t.Errorf("networks[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// SA-6, ST-32: reserved labels never enter the baseline; only the own name
// and port of the existing container stay exempt.
func TestStackBaselineDropsReservedLabels(t *testing.T) {
	f := newStackPlanFixture(t)
	f.deploy(t, "app", "running", strings.Repeat("0", 64))
	b, old, err := f.s.stackBaseline(t.Context(), testStackName, "app", f.e.containersByLabel[0], "/var/lib/docker", nil)
	if err != nil {
		t.Fatal(err)
	}
	for k := range b.OldLabels {
		if reservedLabelKey(k) {
			t.Errorf("reserved label %s in baseline", k)
		}
	}
	if b.Kind != KindStack || b.ContainerID != jfID || old.diffUnavailable || old.revision == "" {
		t.Errorf("baseline = %+v, old = %+v", b, old)
	}
	// A reserved user label is rejected even though the old container has it.
	spec := f.def.Services["app"].Spec
	spec.Labels = map[string]string{"com.docker.compose.foo": "x"}
	fs := checkFields(&spec, DefaultPolicy(), hostState{NumCPU: 4})
	if vs := exempt(b, fs); !slices.ContainsFunc(vs, func(v Violation) bool { return v.Code == CodeLabelReserved }) {
		t.Errorf("label_reserved exempted: %v", vs)
	}

	for _, tt := range []struct {
		name   string
		labels map[string]string
		code   string
	}{
		{"other service", map[string]string{composeServiceLabel: "db"}, ErrCodeStackAmbiguous},
		{"swarm", map[string]string{"com.docker.swarm.task": "x"}, ErrCodeStackAmbiguous},
		{"stack namespace", map[string]string{"com.docker.stack.namespace": "x"}, ErrCodeStackAmbiguous},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal(f.e.containers[jfID], &doc); err != nil {
				t.Fatal(err)
			}
			labels := doc["Config"].(map[string]any)["Labels"].(map[string]any)
			for k, v := range tt.labels {
				labels[k] = v
			}
			raw, _ := json.Marshal(doc)
			e := &fakeStackEngine{fakeEngine: &fakeEngine{containers: map[string][]byte{jfID: raw}, images: f.e.images}}
			s := &Service{Engine: e, Host: f.h, Policy: DefaultPolicy()}
			if _, _, err := s.stackBaseline(t.Context(), testStackName, "app", f.e.containersByLabel[0], "", nil); !isCode(err, tt.code) {
				t.Errorf("stackBaseline = %v, want %s", err, tt.code)
			}
		})
	}
}

// ST-T-27 (diff_unavailable) and SA-6: an unusable normalisation falls back
// to the create baseline.
func TestStackBaselineUnsupportedField(t *testing.T) {
	f := newStackPlanFixture(t)
	f.deploy(t, "app", "running", strings.Repeat("0", 64))
	var doc map[string]any
	if err := json.Unmarshal(f.e.containers[jfID], &doc); err != nil {
		t.Fatal(err)
	}
	doc["HostConfig"].(map[string]any)["CpuQuota"] = 50000
	raw, _ := json.Marshal(doc)
	f.e.containers[jfID] = raw
	b, old, err := f.s.stackBaseline(t.Context(), testStackName, "app", f.e.containersByLabel[0], "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != KindCreate || b.ContainerID != jfID || len(b.OldLabels) != 0 || !old.diffUnavailable {
		t.Errorf("baseline = %+v, old = %+v", b, old)
	}
}

// ST-T-60 (estimate) and SA-10: worst-case durations.
func TestStackBudget(t *testing.T) {
	replace := stackServicePlan{Action: StackActionReplace, old: &stackOld{stopTimeout: 300, running: true}}
	p := &stackPlan{Networks: []stackNetworkPlan{{Create: true}}, Volumes: []stackVolumeDigest{{Exists: false}}}
	for range 16 {
		p.Services = append(p.Services, replace)
	}
	forward, rollback := stackBudget(p, 120)
	// replace: 10+300+15+10+5+30+30+120+30 = 550 per service, plus 60.
	if forward != 16*550+60 || rollback != 16*80+20 {
		t.Errorf("stackBudget = (%d, %d)", forward, rollback)
	}
	if forward <= StackJobBudgetSeconds {
		t.Error("16 replacements with 300 s stop timeouts fit the budget")
	}
	small := &stackPlan{Services: []stackServicePlan{{Action: StackActionCreate}, {Action: StackActionStart, old: &stackOld{stopTimeout: 10}}}}
	if forward, rollback := stackBudget(small, 30); forward != 60+30+30+30 || rollback != 30+25 {
		t.Errorf("stackBudget(small) = (%d, %d)", forward, rollback)
	}
}

// ST-T-30 (call list part): one line per Docker call, bounded.
func TestStackCalls(t *testing.T) {
	p := &stackPlan{
		Networks: []stackNetworkPlan{{Name: "media_default", Create: true}, {Name: "proxy"}},
		Volumes:  []stackVolumeDigest{{Name: "media_data"}, {Name: "media_kept", Exists: true}},
		Services: []stackServicePlan{
			{Action: StackActionCreate, ContainerName: "media-db-1"},
			{Action: StackActionUnchanged, OldID: jfID},
			{Action: StackActionReplace, ContainerName: "media-app-1", OldID: jfID, old: &stackOld{running: true, stopTimeout: 20}},
		},
	}
	got := stackCalls(p, false, 30)
	want := []string{
		"POST /v1.44/networks/create  name=media_default",
		"POST /v1.44/volumes/create  name=media_data",
		"POST /v1.44/containers/create?name=media-db-1",
		"POST /v1.44/containers/<new>/start",
		"GET  /v1.44/containers/<new>/json  (bis zu 30 s)",
		"POST /v1.44/containers/" + jfID + "/update  RestartPolicy=no",
		"POST /v1.44/containers/" + jfID + "/stop?t=20",
		"POST /v1.44/containers/" + jfID + "/rename?name=media-app-1-dockpit-bak-<…>",
		"POST /v1.44/containers/create?name=media-app-1",
		"POST /v1.44/containers/<new>/start",
		"GET  /v1.44/containers/<new>/json  (bis zu 30 s)",
		"DELETE /v1.44/containers/" + jfID + "?v=false&force=false",
	}
	if !slices.Equal(got, want) {
		t.Errorf("stackCalls =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for range 600 {
		p.Services = append(p.Services, stackServicePlan{Action: StackActionCreate, ContainerName: "x"})
	}
	if n := len(stackCalls(p, true, 30)); n != maxStackCalls {
		t.Errorf("call list length = %d, want %d", n, maxStackCalls)
	}
}

// §8.3: validate reports content problems as a result and never issues a
// nonce; missing images are a hint.
func TestStackValidate(t *testing.T) {
	f := newStackPlanFixture(t)
	got, err := f.s.ValidateStack(t.Context(), f.user, testStackName, "ignored by the fake parser")
	if err != nil || !got.Valid || len(got.Findings) != 0 || len(got.MissingImages) != 0 {
		t.Fatalf("ValidateStack = (%+v, %v)", got, err)
	}
	web := stackTestService("web", "missing/image:1", "media_default")
	f.def.Services["web"] = web
	f.def.Order = []string{"app", "web"}
	f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: []StackIPAM{{Subnet: netip.MustParsePrefix("10.20.0.0/24")}}}
	got, err = f.s.ValidateStack(t.Context(), f.user, testStackName, "")
	if err != nil || !got.Valid || len(got.MissingImages) != 1 || got.MissingImages[0].Ref != "missing/image:1" {
		t.Fatalf("missing image: (%+v, %v)", got, err)
	}
	f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", IPAM: []StackIPAM{{Subnet: netip.MustParsePrefix("192.168.178.0/25")}}}
	got, err = f.s.ValidateStack(t.Context(), f.user, testStackName, "")
	if err != nil || got.Valid || !slices.Equal(findingCodes(got.Findings), []string{CodeNetworkHostOverlap}) {
		t.Fatalf("host overlap: (%+v, %v)", got, err)
	}
	if len(f.s.Nonces.entries) != 0 {
		t.Error("validate issued a nonce")
	}
}

// Step 3: validate and preview share one gate per user.
func TestStackCheckGateShared(t *testing.T) {
	f := newStackPlanFixture(t)
	_, release, err := f.s.beginStackCheck(t.Context(), f.user)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := f.preview(t); !isCode(err, ErrCodeRateLimited) {
		t.Errorf("preview during validate = %v, want rate_limited", err)
	}
	if _, err := f.s.ValidateStack(t.Context(), f.user, testStackName, ""); !isCode(err, ErrCodeRateLimited) {
		t.Errorf("second validate = %v, want rate_limited", err)
	}
}

// The netlink reader receives the Docker bridges so their routes are
// judged by rule 6 instead of rule 5.
func TestStackNetworksPassBridges(t *testing.T) {
	f := newStackPlanFixture(t)
	n := StackNetworkInfo{ID: strings.Repeat("4", 64), Name: "bridge", Driver: "bridge", Options: map[string]string{bridgeNameOption: "docker0"}}
	n.IPAM.Config = []IPAMPool{{Subnet: "172.17.0.0/16"}}
	m := StackNetworkInfo{ID: strings.Repeat("3", 64), Name: "web", Driver: "bridge"}
	m.IPAM.Config = []IPAMPool{{Subnet: "172.18.0.0/16"}}
	f.e.networkList = append(f.e.networkList, n, m)
	if _, err := f.s.planStackNetworks(t.Context(), f.def, nil); err != nil {
		t.Fatal(err)
	}
	want := map[string][]netip.Prefix{
		"docker0":                       {netip.MustParsePrefix("172.17.0.0/16")},
		"br-" + strings.Repeat("3", 12): {netip.MustParsePrefix("172.18.0.0/16")},
	}
	if !maps.EqualFunc(f.h.bridges, want, slices.Equal) {
		t.Errorf("bridges = %v, want %v", f.h.bridges, want)
	}
}

func TestStackSubnetCode(t *testing.T) {
	for _, tt := range []struct{ prefix, code string }{
		{"10.1.0.0/16", ""},
		{"10.1.0.0/29", ""},
		{"10.1.0.0/30", CodeInvalidValue},
		{"10.0.0.0/8", CodeInvalidValue},
		{"172.16.0.0/12", CodeInvalidValue},
		{"172.32.0.0/16", CodeNetworkNotPrivate},
		{"8.8.8.0/24", CodeNetworkNotPrivate},
		{"100.64.0.0/24", CodeNetworkNotPrivate},
		{"fd00:1::/64", ""},
		{"fd00::/47", CodeInvalidValue},
		{"2001:db8::/64", CodeNetworkNotPrivate},
		{"::ffff:10.0.0.0/112", CodeInvalidValue},
	} {
		if got := stackSubnetCode(netip.MustParsePrefix(tt.prefix)); got != tt.code {
			t.Errorf("stackSubnetCode(%s) = %q, want %q", tt.prefix, got, tt.code)
		}
	}
	if got := stackSubnetCode(netip.MustParsePrefix("10.1.0.1/24")); got != CodeInvalidValue {
		t.Errorf("unmasked prefix = %q", got)
	}
	for _, tt := range []struct {
		gw   string
		want bool
	}{{"10.1.0.1", true}, {"10.1.0.0", false}, {"10.1.0.255", false}, {"10.1.1.1", false}} {
		if got := validStackGateway(netip.MustParsePrefix("10.1.0.0/24"), netip.MustParseAddr(tt.gw)); got != tt.want {
			t.Errorf("validStackGateway(%s) = %t", tt.gw, got)
		}
	}
}

// Review F1: only known baseline kinds pass checkSpec.
func TestCheckSpecRejectsUnknownBaselineKind(t *testing.T) {
	f := newStackPlanFixture(t)
	spec := f.def.Services["app"].Spec
	for _, kind := range []string{"", "remove", KindStackDiscard} {
		_, e := f.s.checkSpecIn(t.Context(), f.user, &baseline{Kind: kind}, &spec, nil)
		if e == nil || e.Code != ErrCodeInvalid {
			t.Errorf("checkSpecIn(kind %q) = %v, want invalid_input", kind, e)
		}
	}
	if _, e := f.s.checkSpecIn(t.Context(), f.user, &baseline{Kind: KindCreate}, &spec, nil); e != nil && e.Code == ErrCodeInvalid {
		t.Errorf("create baseline rejected: %v", e)
	}
}

// Review F2: an existing project network or volume is reused only with the
// declared user labels and the default IPAM driver.
func TestStackExistingResourcesFailClosed(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(f *stackPlanFixture)
		code string
	}{
		{"matching network", func(*stackPlanFixture) {}, ""},
		{"job label ignored", func(f *stackPlanFixture) {
			f.setNetwork(func(n *StackNetworkInfo) { n.Labels[JobLabel] = strings.Repeat("J", 22) })
		}, ""},
		{"extra user label", func(f *stackPlanFixture) {
			f.setNetwork(func(n *StackNetworkInfo) { n.Labels["traefik.enable"] = "true" })
		}, CodeNetworkConfigChanged},
		{"changed user label", func(f *stackPlanFixture) {
			f.def.Networks["default"] = StackNetwork{Name: "media_default", Driver: "bridge", Labels: map[string]string{"team": "a"}}
			f.setNetwork(func(n *StackNetworkInfo) { n.Labels["team"] = "b" })
		}, CodeNetworkConfigChanged},
		{"foreign IPAM driver", func(f *stackPlanFixture) {
			f.setNetwork(func(n *StackNetworkInfo) { n.IPAM.Driver = "dhcp" })
		}, CodeNetworkConfigChanged},
		{"volume with extra label", func(f *stackPlanFixture) {
			f.def.Volumes["data"] = StackVolume{Name: "media_data", Driver: "local"}
			f.e.volumes["media_data"] = []byte(`{"Name":"media_data","Driver":"local","Labels":{"com.docker.compose.project":"media","com.docker.compose.volume":"data","io.dockpit.stack":"media","backup":"no"}}`)
		}, "volume_name_conflict"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newStackPlanFixture(t)
			f.ownNetwork(t)
			tt.edit(f)
			_, err := f.preview(t)
			if tt.code == "" {
				if err != nil {
					t.Fatalf("preview = %v", err)
				}
				return
			}
			code, failure := stackErrCode(err)
			if code != ErrCodeStackInvalid || failure == nil || !slices.Equal(findingCodes(failure.Findings), []string{tt.code}) {
				t.Errorf("preview = %v (%+v), want %s", err, failure, tt.code)
			}
		})
	}
}

// setNetwork rewrites the inspect document of media_default.
func (f *stackPlanFixture) setNetwork(edit func(*StackNetworkInfo)) {
	info, err := parseStackNetwork(f.e.networks["media_default"])
	if err != nil {
		panic(err)
	}
	edit(info)
	raw, err := json.Marshal(info)
	if err != nil {
		panic(err)
	}
	f.e.networks["media_default"] = raw
}

// Review F3: a subnet of an existing Docker network that cannot be parsed
// fails closed; an empty one is skipped.
func TestStackNetworksUnparsableDockerSubnet(t *testing.T) {
	for _, tt := range []struct {
		subnet string
		code   string
	}{{"", ""}, {"not-a-prefix", ErrCodeStackUnsupported}, {"10.0.0.0/33", ErrCodeStackUnsupported}} {
		t.Run(tt.subnet, func(t *testing.T) {
			f := newStackPlanFixture(t)
			n := StackNetworkInfo{ID: strings.Repeat("2", 64), Name: "odd", Driver: "bridge"}
			n.IPAM.Config = []IPAMPool{{Subnet: tt.subnet}}
			f.e.networkList = append(f.e.networkList, n)
			_, err := f.s.planStackNetworks(t.Context(), f.def, nil)
			if code, _ := stackErrCode(err); code != tt.code {
				t.Errorf("planStackNetworks = %v, want %q", err, tt.code)
			}
		})
	}
}

// Review F4: two keys naming one engine network or volume.
func TestStackDuplicateEngineNames(t *testing.T) {
	f := newStackPlanFixture(t)
	f.def.Networks["ext"] = StackNetwork{Name: "media_default", Driver: "bridge", External: true}
	_, err := f.preview(t)
	if code, failure := stackErrCode(err); code != ErrCodeStackInvalid || failure == nil ||
		!slices.Equal(findingCodes(failure.Findings), []string{CodeNetworkNameConflict}) || failure.Findings[0].Path != "networks.ext" {
		t.Errorf("duplicate network = %v (%+v)", err, failure)
	}
	f = newStackPlanFixture(t)
	f.def.Volumes["data"] = StackVolume{Name: "media_data", Driver: "local"}
	f.def.Volumes["other"] = StackVolume{Name: "media_data", External: true}
	_, err = f.preview(t)
	if code, failure := stackErrCode(err); code != ErrCodeStackInvalid || failure == nil ||
		!slices.Equal(findingCodes(failure.Findings), []string{"volume_name_conflict"}) {
		t.Errorf("duplicate volume = %v (%+v)", err, failure)
	}
}
