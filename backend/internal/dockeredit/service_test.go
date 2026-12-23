package dockeredit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	jfID  = strings.Repeat("a", 64)
	jfImg = "sha256:" + strings.Repeat("b", 64)
)

// fakeEngine models Docker for the edit flow. Reads come from fixtures;
// the write side (executor_test.go) mutates the stored inspect documents.
type fakeEngine struct {
	mu         sync.Mutex
	version    VersionInfo
	info       EngineInfo
	containers map[string][]byte
	images     map[string][]byte
	networks   map[string][]byte
	volumes    map[string][]byte
	list       []ContainerSummary

	calls     []string       // mutating calls in order, e.g. "remove <id> force=true"
	failN     map[string]int // op -> remaining failures (op: update stop rename create start remove inspect-new)
	startExit bool           // a started new container exits with code 1
	exitAll   bool           // every started or restarted container exits (checked start)
	// startErr is returned by start and restart after the state changed
	// (a call that timed out although dockerd started the container);
	// onStart runs before, with the call's context (E-1 test seams).
	startErr    error
	onStart     func(ctx context.Context)
	startCtxErr error // ctx.Err() of the last start call, seen after onStart
	down        bool  // docker unreachable
	created     int
	// createImage, if set, is the image ID of every created container
	// regardless of the reference (M-4 test seam).
	createImage string

	// Remove test seams: onRemove runs before ContainerRemoveKeepVolumes
	// with its context and may return an error instead of removing (it
	// may also block or panic); onSize runs before a size inspect.
	// rawRemoves records the request lines built by removeCall.
	onRemove   func(ctx context.Context, id string) error
	onSize     func(ctx context.Context) error
	sizeCalls  int
	rawRemoves []string
	listErr    error
	// onTag runs before ImageTag changes anything (update test seam).
	onTag func(imageID, ref string) error
	// changes are the answers of /changes by container ID, "[]" without
	// one; onChanges replaces them.
	changes   map[string]string
	onChanges func(ctx context.Context, id string) ([]byte, error)
}

func (e *fakeEngine) ContainerChanges(ctx context.Context, id string) ([]byte, error) {
	e.mu.Lock()
	hook, raw, ok := e.onChanges, e.changes[id], false
	_, ok = e.changes[id]
	e.mu.Unlock()
	switch {
	case hook != nil:
		return hook(ctx, id)
	case ok:
		return []byte(raw), nil
	}
	return []byte("[]"), nil
}

func (e *fakeEngine) Version(context.Context) (VersionInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.down {
		return VersionInfo{}, ErrEngine
	}
	return e.version, nil
}
func (e *fakeEngine) Info(context.Context) (EngineInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.info, nil
}
func (e *fakeEngine) ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error) {
	if size {
		e.mu.Lock()
		e.sizeCalls++
		hook := e.onSize
		e.mu.Unlock()
		if hook != nil {
			if err := hook(ctx); err != nil {
				return nil, err
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.down {
		return nil, ErrEngine
	}
	if b, ok := e.containers[id]; ok {
		return b, nil
	}
	return nil, ErrNotFound
}
func (e *fakeEngine) ImageInspect(_ context.Context, ref string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if b, ok := e.lookup(ref); ok {
		return b, nil
	}
	return nil, ErrNotFound
}
func (e *fakeEngine) NetworkInspect(_ context.Context, name string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if b, ok := e.networks[name]; ok {
		return b, nil
	}
	return nil, ErrNotFound
}
func (e *fakeEngine) VolumeInspect(_ context.Context, name string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if b, ok := e.volumes[name]; ok {
		return b, nil
	}
	return nil, ErrNotFound
}
func (e *fakeEngine) ContainerList(context.Context) ([]ContainerSummary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.list, nil
}
func (e *fakeEngine) ContainerListMax(context.Context, int64) ([]ContainerSummary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.list, e.listErr
}

type fakeHost struct {
	mu        sync.Mutex
	table     *MountTable
	ports     PortSet
	addrs     []netip.Addr
	walkFail  map[string]string // bind source -> violation code
	container *MountTable       // container mountinfo; nil = matching the plan
}

func (h *fakeHost) Mounts(context.Context) (*MountTable, *MountTable, error) {
	return h.table, h.table, nil
}
func (h *fakeHost) Accounts() (Accounts, LoginDefs, error) {
	return PasswdFile{"anna": {Name: "anna", UID: 1000, Home: "/home/anna"}}, DefaultLoginDefs, nil
}
func (h *fakeHost) Walker() PathWalker {
	h.mu.Lock()
	defer h.mu.Unlock()
	return &fakeWalker{self: h.table, fail: maps.Clone(h.walkFail)}
}
func (h *fakeHost) ContainerMounts(context.Context, int) (*MountTable, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.container != nil {
		return h.container, nil
	}
	return NewMountTable([]MountEntry{
		{ID: 1, ParentID: 0, Major: 0, Minor: 50, Root: "/", MountPoint: "/", FSType: "overlay"},
		{ID: 2, ParentID: 1, Major: 8, Minor: 17, Root: "/media", MountPoint: "/media", FSType: "ext4"},
	}), nil
}
func (h *fakeHost) Ports() (PortSet, error)      { return h.ports, nil }
func (h *fakeHost) Addrs() ([]netip.Addr, error) { return h.addrs, nil }
func (h *fakeHost) NumCPU() int                  { return 4 }
func (h *fakeHost) Devices() (DirLister, DeviceStatFunc) {
	return fakeDRI, fakeDevStat
}

func summary(id, name, state string, ports ...int) ContainerSummary {
	c := ContainerSummary{ID: id, Names: []string{"/" + name}, State: state}
	for _, p := range ports {
		c.Ports = append(c.Ports, struct {
			PublicPort int    `json:"PublicPort"`
			Type       string `json:"Type"`
		}{p, "tcp"})
	}
	return c
}

func newTestService(t *testing.T) (*Service, *fakeEngine) {
	t.Helper()
	img := readFixture(t, "image_jellyfin.json")
	newImg := bytes.Replace(img, []byte(strings.Repeat("b", 64)), []byte(strings.Repeat("c", 64)), 1)
	e := &fakeEngine{
		version:    VersionInfo{APIVersion: "1.57", MinAPIVersion: "1.40"},
		info:       EngineInfo{DockerRootDir: "/var/lib/docker"},
		containers: map[string][]byte{jfID: readFixture(t, "inspect_jellyfin.json")},
		networks:   map[string][]byte{},
		images:     map[string][]byte{jfImg: img, "jellyfin/jellyfin:10.10": img, "jellyfin/jellyfin:10.11": newImg},
		volumes: map[string][]byte{
			"jf-config":             []byte(`{"Name":"jf-config","Driver":"local","Options":null}`),
			strings.Repeat("7", 64): []byte(`{"Name":"x","Driver":"local"}`),
		},
		list: []ContainerSummary{
			summary(jfID, "jellyfin", "running", 8096),
			summary(strings.Repeat("d", 64), "minio", "running", 9000),
			summary(strings.Repeat("e", 64), "old", "exited", 9100),
		},
	}
	reserved, err := ParseReservedPorts("8443/tcp")
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{
		Engine:   e,
		Host:     &fakeHost{table: mustTable(t, baseHost...), ports: PortSet{{3306, "tcp"}: {}, {8096, "tcp"}: {}}},
		Policy:   DefaultPolicy(),
		Roots:    []string{"/srv", "/mnt", "/media"},
		Reserved: reserved,
	}
	return s, e
}

func TestServiceInspect(t *testing.T) {
	s, e := newTestService(t)
	ctx := t.Context()
	res, err := s.Inspect(ctx, "anna", jfID)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Editable || res.Name != "jellyfin" || res.Revision == "" || len(res.Impact.AnonymousVolumes) != 1 {
		t.Errorf("Inspect = %+v", res)
	}

	if _, err := s.Inspect(ctx, "anna", "jellyfin"); !isCode(err, ErrCodeNotFound) {
		t.Errorf("name instead of id: err = %v", err)
	}
	if _, err := s.Inspect(ctx, "anna", strings.Repeat("f", 64)); !isCode(err, ErrCodeNotFound) {
		t.Errorf("unknown id: err = %v", err)
	}

	e.version = VersionInfo{APIVersion: "1.41", MinAPIVersion: "1.12"}
	if _, err := s.Inspect(ctx, "anna", jfID); !isCode(err, ErrCodeUnsupported) {
		t.Errorf("api 1.41: err = %v", err)
	}
	e.version = VersionInfo{APIVersion: "1.57", MinAPIVersion: "1.45"}
	if _, err := s.Inspect(ctx, "anna", jfID); !isCode(err, ErrCodeUnsupported) {
		t.Errorf("min api 1.45: err = %v", err)
	}
	e.version = VersionInfo{APIVersion: "1.57", MinAPIVersion: "1.40"}
	e.info.SecurityOptions = []string{"name=seccomp,profile=builtin", "name=rootless"}
	if _, err := s.Inspect(ctx, "anna", jfID); !isCode(err, ErrCodeUnsupported) {
		t.Errorf("rootless: err = %v", err)
	}
	e.info.SecurityOptions = nil
	e.info.DockerRootDir = ""
	if _, err := s.Inspect(ctx, "anna", jfID); !isCode(err, ErrCodeUnsupported) {
		t.Errorf("empty DockerRootDir: err = %v", err)
	}
}

func TestServiceInspectHostChecks(t *testing.T) {
	// F6: a bind outside the roots makes the existing container read-only.
	s, e := newTestService(t)
	var m map[string]any
	json.Unmarshal(e.containers[jfID], &m)
	m["HostConfig"].(map[string]any)["Binds"] = []string{"/srv/media:/media:ro", "/var/run/docker.sock:/var/run/docker.sock"}
	e.containers[jfID], _ = json.Marshal(m)
	res, err := s.Inspect(t.Context(), "anna", jfID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Editable || !hasCode(res.Violations, CodeBindNotUnderRoot) {
		t.Errorf("docker.sock bind: editable=%v violations=%v", res.Editable, res.Violations)
	}
}

func TestServiceInspectRealPortainer(t *testing.T) {
	s, e := newTestService(t)
	data := readReal(t, "Portainer")
	var w struct {
		ID    string `json:"Id"`
		Image string `json:"Image"`
	}
	json.Unmarshal(data, &w)
	e.containers[w.ID] = data
	e.images[w.Image] = []byte(`{"Id":"` + w.Image + `","Config":{}}`)
	e.volumes["portainer_data"] = []byte(`{"Name":"portainer_data","Driver":"local"}`)
	e.networks["proxy-net"] = []byte(`{"Name":"proxy-net","Id":"bc0bdb4e50b1d6a2f35979ef34b78ac88aabf6ef19c31f3b982089073ea98fa6","Driver":"bridge","Scope":"local","IPAM":{"Config":[{"Subnet":"172.23.0.0/16","Gateway":"172.23.0.1"}]}}`)
	res, err := s.Inspect(t.Context(), "admin", w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Editable || !hasCode(res.Violations, CodeComposeManaged) || !hasCode(res.Violations, CodeBindNotUnderRoot) {
		t.Errorf("Portainer: editable=%v violations=%v", res.Editable, res.Violations)
	}
}

func previewReq(t *testing.T, s *Service, mod func(sp *EditSpec)) *PreviewRequest {
	t.Helper()
	res, err := s.Inspect(t.Context(), "anna", jfID)
	if err != nil {
		t.Fatal(err)
	}
	sp := *res.Spec
	sp.Env = append([]EnvVar(nil), sp.Env...)
	sp.Labels = map[string]string{}
	for k, v := range res.Spec.Labels {
		sp.Labels[k] = v
	}
	sp.Ports = append([]Port(nil), sp.Ports...)
	if mod != nil {
		mod(&sp)
	}
	return &PreviewRequest{Revision: res.Revision, Spec: &sp, WaitSeconds: 30}
}

var testGrant = sha256.Sum256([]byte("grant"))

func TestServicePreview(t *testing.T) {
	s, _ := newTestService(t)
	req := previewReq(t, s, func(sp *EditSpec) {
		sp.Env = []EnvVar{{"TZ", "Asia/Tokyo"}}
		sp.Image = "jellyfin/jellyfin:10.11"
		sp.Ports = []Port{{8096, "tcp", "127.0.0.1", 8096}} // own port: exempt from the host check
	})
	res, ev, err := s.Preview(t.Context(), "anna", testGrant, jfID, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ConfirmNonce) != 22 || res.ConfirmName != "jellyfin" || !res.ExpiresAt.After(time.Now()) {
		t.Errorf("nonce fields: %+v", res)
	}
	paths := map[string]Change{}
	for _, c := range res.Changes {
		paths[c.Path] = c
	}
	if c := paths["env.TZ"]; !c.Sensitive || c.New != "Asia/Tokyo" {
		t.Errorf("env.TZ change = %+v", c)
	}
	if c := paths["image"]; c.Sensitive || c.New != "jellyfin/jellyfin:10.11" {
		t.Errorf("image change = %+v", c)
	}
	if strings.Contains(string(res.CreateBody), "Asia/Tokyo") || !strings.Contains(string(res.CreateBody), `"TZ=***"`) {
		t.Errorf("create body not masked: %s", res.CreateBody)
	}
	if !strings.Contains(strings.Join(res.Calls, "\n"), "/v1.44/containers/"+jfID+"/stop?t=10") || !strings.Contains(strings.Join(res.Calls, "\n"), res.Impact.BackupName) {
		t.Errorf("calls = %q", res.Calls)
	}
	if !res.Impact.Downtime || len(res.Impact.AnonymousVolumesKept) != 1 {
		t.Errorf("impact = %+v", res.Impact)
	}

	// Audit (M3): paths always, values only for privileged non-secret ones.
	if ev.Outcome != "success" || ev.ImageIDNew != "sha256:"+strings.Repeat("c", 64) {
		t.Errorf("audit = %+v", ev)
	}
	auditText := fmt.Sprintf("%+v", ev)
	if strings.Contains(auditText, "Asia/Tokyo") || strings.Contains(auditText, "Europe/Berlin") {
		t.Errorf("env value leaked into audit: %s", auditText)
	}
	if _, ok := ev.Values["ports[8096/tcp]"]; !ok {
		t.Errorf("port values missing from audit: %v", ev.Values)
	}

	// The plan is stored under the nonce and bound to grant and container.
	if _, err := s.Nonces.Take(res.ConfirmNonce, "anna", sha256.Sum256([]byte("other")), KindEdit, jfID, time.Now()); err == nil {
		t.Error("nonce accepted with a foreign grant")
	}
	if _, err := s.Nonces.Take(res.ConfirmNonce, "anna", testGrant, KindEdit, jfID, time.Now()); err == nil {
		t.Error("nonce reusable after a failed attempt")
	}
}

func TestServicePreviewRejections(t *testing.T) {
	tests := []struct {
		name string
		mod  func(s *Service, e *fakeEngine, req *PreviewRequest)
		code string
	}{
		{"no changes", func(*Service, *fakeEngine, *PreviewRequest) {}, ErrCodeNoChanges},
		{"revision", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Revision = "x"; r.Spec.Env = nil }, ErrCodeConflict},
		{"wait seconds", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.WaitSeconds = 5; r.Spec.Env = nil }, ErrCodeInvalid},
		{"invalid spec", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Spec.CapAdd = []string{"SYS_ADMIN"} }, ErrCodeInvalid},
		{"privileged label", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Spec.Labels["traefik.enable"] = "true" }, ErrCodeInvalid},
		{"image missing", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Spec.Image = "nginx:latest" }, ErrCodeImageMissing},
		{"name in use", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Spec.Name = "minio" }, ErrCodeInvalid},
		{"host port in use", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Spec.Ports = []Port{{80, "tcp", "", 3306}} }, ErrCodePortInUse},
		{"container port in use", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Spec.Ports = []Port{{80, "tcp", "", 9000}} }, ErrCodePortInUse},
		{"reserved port", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Spec.Ports = []Port{{80, "tcp", "", 8443}} }, ErrCodePortInUse},
		{"stopped container port is free", func(_ *Service, _ *fakeEngine, r *PreviewRequest) { r.Spec.Ports = []Port{{80, "tcp", "", 9100}} }, ""},
		{"bind outside roots", func(_ *Service, _ *fakeEngine, r *PreviewRequest) {
			r.Spec.Mounts = append(r.Spec.Mounts, Mount{Type: "bind", Source: "/etc/ssh", Target: "/x"})
		}, ErrCodePolicy},
		{"volume with bind device", func(_ *Service, e *fakeEngine, r *PreviewRequest) {
			e.volumes["evil"] = []byte(`{"Name":"evil","Driver":"local","Options":{"type":"none","o":"bind","device":"/etc"}}`)
			r.Spec.Mounts = append(r.Spec.Mounts, Mount{Type: "volume", Source: "evil", Target: "/x"})
		}, ErrCodePolicy},
		{"reserved label removed", func(_ *Service, e *fakeEngine, r *PreviewRequest) {
			// The container carries a reserved label the image does not; the
			// spec built before omits it, i.e. removes it (L-2).
			var m map[string]any
			json.Unmarshal(e.containers[jfID], &m)
			m["Config"].(map[string]any)["Labels"].(map[string]any)["com.docker.foo"] = "a"
			e.containers[jfID], _ = json.Marshal(m)
			in, _ := ParseInspect(e.containers[jfID])
			r.Revision = in.Revision
		}, ErrCodeInvalid},
		{"existing container not editable", func(_ *Service, e *fakeEngine, r *PreviewRequest) {
			var m map[string]any
			json.Unmarshal(e.containers[jfID], &m)
			m["HostConfig"].(map[string]any)["Privileged"] = true
			e.containers[jfID], _ = json.Marshal(m)
			in, _ := ParseInspect(e.containers[jfID])
			r.Revision = in.Revision
		}, ErrCodePolicy},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e := newTestService(t)
			req := previewReq(t, s, func(sp *EditSpec) { sp.Env = []EnvVar{{"TZ", "UTC"}} })
			if tc.name == "no changes" {
				req = previewReq(t, s, nil)
			}
			tc.mod(s, e, req)
			_, ev, err := s.Preview(t.Context(), "anna", testGrant, jfID, req)
			if tc.code == "" {
				if err != nil {
					t.Errorf("err = %v, want success", err)
				}
				return
			}
			if !isCode(err, tc.code) {
				t.Errorf("err = %v, want %s", err, tc.code)
			}
			if ev == nil || ev.Outcome == "success" || ev.Outcome == "" {
				t.Errorf("audit event = %+v", ev)
			}
		})
	}
}

func isCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

func TestPreviewGate(t *testing.T) {
	var g previewGate
	now := time.Unix(1000, 0)
	rel, err := g.acquire("anna", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.acquire("anna", now); !errors.Is(err, ErrPreviewBusy) {
		t.Errorf("second preview of the same user: %v", err)
	}
	rel2, err := g.acquire("ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.acquire("carl", now); !errors.Is(err, ErrPreviewBusy) {
		t.Errorf("third global preview: %v", err)
	}
	rel()
	rel2()
	for i := range 5 {
		r, err := g.acquire("anna", now)
		if err != nil {
			t.Fatalf("preview %d: %v", i+2, err)
		}
		r()
	}
	if _, err := g.acquire("anna", now); !errors.Is(err, ErrPreviewRate) {
		t.Errorf("7th preview within a minute: %v", err)
	}
	r, err := g.acquire("anna", now.Add(10*time.Second))
	if err != nil {
		t.Errorf("after 10 s: %v", err)
	} else {
		r()
	}
}

func TestNonceStore(t *testing.T) {
	var s NonceStore
	now := time.Unix(1000, 0)
	plan := func(user string, grant [32]byte) *Plan {
		return &Plan{Kind: KindEdit, User: user, GrantHash: grant, ContainerID: jfID}
	}

	n, exp, err := s.Issue(plan("anna", testGrant), now)
	if err != nil || len(n) != 22 || !exp.Equal(now.Add(NonceTTL)) {
		t.Fatalf("Issue = %q, %v, %v", n, exp, err)
	}
	if _, err := s.Take(n, "anna", testGrant, KindEdit, strings.Repeat("f", 64), now); err == nil {
		t.Error("nonce accepted for another container")
	}
	n, _, _ = s.Issue(plan("anna", testGrant), now)
	if _, err := s.Take(n, "ben", testGrant, KindEdit, jfID, now); err == nil {
		t.Error("nonce accepted for another user")
	}
	n, _, _ = s.Issue(plan("anna", testGrant), now)
	if _, err := s.Take(n, "anna", testGrant, KindEdit, jfID, now.Add(NonceTTL)); err == nil {
		t.Error("expired nonce accepted")
	}
	n, _, _ = s.Issue(plan("anna", testGrant), now)
	if p, err := s.Take(n, "anna", testGrant, KindEdit, jfID, now); err != nil || p == nil {
		t.Errorf("valid nonce: %v", err)
	}
	if _, err := s.Take(n, "anna", testGrant, KindEdit, jfID, now); err == nil {
		t.Error("nonce used twice")
	}

	n, _, _ = s.Issue(plan("anna", testGrant), now)
	s.DropGrant(testGrant)
	if _, err := s.Take(n, "anna", testGrant, KindEdit, jfID, now); err == nil {
		t.Error("nonce valid after elevate/drop")
	}

	for i := range noncePerUser {
		if _, _, err := s.Issue(plan("anna", testGrant), now); err != nil {
			t.Fatalf("nonce %d: %v", i, err)
		}
	}
	if _, _, err := s.Issue(plan("anna", testGrant), now); !errors.Is(err, ErrNonceLimit) {
		t.Errorf("5th nonce of a user: %v", err)
	}
	for i := range nonceTotal - noncePerUser {
		if _, _, err := s.Issue(plan(fmt.Sprintf("u%d", i), testGrant), now); err != nil {
			t.Fatalf("global nonce %d: %v", i, err)
		}
	}
	if _, _, err := s.Issue(plan("zed", testGrant), now); !errors.Is(err, ErrNonceLimit) {
		t.Errorf("33rd nonce: %v", err)
	}
	if _, _, err := s.Issue(plan("zed", testGrant), now.Add(NonceTTL)); err != nil {
		t.Errorf("after expiry: %v", err)
	}
}

func TestDecodePreview(t *testing.T) {
	if _, err := DecodePreview(strings.NewReader(`{"revision":"r","waitSeconds":30}`)); err == nil {
		t.Error("preview without spec accepted")
	}
	if _, err := DecodePreview(strings.NewReader(`{"revision":"r","spec":{},"Spec":{}}`)); err == nil {
		t.Error("case-folded duplicate accepted")
	}
	if _, err := DecodePreview(strings.NewReader(`{"revision":"r","spec":{},"apply":true}`)); err == nil {
		t.Error("unknown field accepted")
	}
	if _, err := DecodePreview(strings.NewReader(`{"revision":"r","spec":{"name":"x"},"waitSeconds":30}`)); err != nil {
		t.Errorf("valid body: %v", err)
	}
}

func TestDiff(t *testing.T) {
	a := validSpec()
	b := validSpec()
	b.Env = []EnvVar{{"TZ", "UTC"}, {"NEW", "1"}}
	b.Labels["app"] = "other"
	b.Mounts[0].ReadOnly = false
	b.CapAdd = []string{"NET_ADMIN"}
	cs := Diff(a, b)
	got := map[string]bool{}
	for _, c := range cs {
		got[c.Path] = c.Sensitive
	}
	want := map[string]bool{"env.TZ": true, "env.NEW": true, "labels.app": true, "mounts[/media]": false, "capAdd": false}
	for p, sens := range want {
		if s, ok := got[p]; !ok || s != sens {
			t.Errorf("Diff lacks %s (sensitive=%v): %v", p, sens, cs)
		}
	}
	if len(cs) != len(want) {
		t.Errorf("Diff = %v", cs)
	}
	if len(Diff(a, validSpec())) != 0 {
		t.Error("Diff of equal specs not empty")
	}
}

func TestAPISupported(t *testing.T) {
	tests := []struct {
		v    VersionInfo
		want bool
	}{
		{VersionInfo{APIVersion: "1.44", MinAPIVersion: "1.24"}, true},
		{VersionInfo{APIVersion: "1.57", MinAPIVersion: "1.40"}, true},
		{VersionInfo{APIVersion: "1.45", MinAPIVersion: ""}, true},
		{VersionInfo{APIVersion: "1.41", MinAPIVersion: "1.12"}, false},
		{VersionInfo{APIVersion: "1.57", MinAPIVersion: "1.45"}, false},
		{VersionInfo{APIVersion: "garbage", MinAPIVersion: "1.12"}, false},
		{VersionInfo{APIVersion: "2.0", MinAPIVersion: "1.44"}, true},
	}
	for _, tc := range tests {
		if got := apiSupported(tc.v); got != tc.want {
			t.Errorf("apiSupported(%+v) = %v, want %v", tc.v, got, tc.want)
		}
	}
}

func TestServicePreviewRemovedReservedLabelViolation(t *testing.T) {
	s, e := newTestService(t)
	var m map[string]any
	json.Unmarshal(e.containers[jfID], &m)
	m["Config"].(map[string]any)["Labels"].(map[string]any)["com.docker.foo"] = "a"
	e.containers[jfID], _ = json.Marshal(m)
	req := previewReq(t, s, func(sp *EditSpec) { delete(sp.Labels, "com.docker.foo") })
	_, _, err := s.Preview(t.Context(), "anna", testGrant, jfID, req)
	var ee *Error
	if !errors.As(err, &ee) || ee.Code != ErrCodeInvalid {
		t.Fatalf("Preview(removed reserved label) err = %v, want %s", err, ErrCodeInvalid)
	}
	want := []Violation{{Code: CodeLabelReserved, Path: "labels.com.docker.foo"}}
	if !slices.Equal(ee.Violations, want) {
		t.Errorf("violations = %v, want %v", ee.Violations, want)
	}
}

func TestDiffRemovedLabel(t *testing.T) {
	a := validSpec()
	a.Labels["com.docker.foo"] = "x"
	b := validSpec()
	got := Diff(a, b)
	want := []Change{{Path: "labels.com.docker.foo", Old: "x", New: "", Sensitive: true, kind: ChangeRemoved}}
	if !slices.Equal(got, want) {
		t.Errorf("Diff(removed label) = %v, want %v", got, want)
	}
}

func TestServicePreviewDeviceAdjustment(t *testing.T) {
	s, _ := newTestService(t)
	s.Policy.AllowDevices = []string{"/dev/dri"}
	req := previewReq(t, s, func(sp *EditSpec) { sp.Devices = []Device{{Path: "/dev/dri", Permissions: "rw"}} })
	res, ev, err := s.Preview(t.Context(), "anna", testGrant, jfID, req)
	if err != nil {
		t.Fatal(err)
	}
	want := []Adjustment{{Path: "devices[/dev/dri]", Old: "/dev/dri", New: "/dev/dri/renderD128", Sensitive: false}}
	if !slices.Equal(res.Adjustments, want) {
		t.Errorf("Adjustments = %+v, want %+v", res.Adjustments, want)
	}
	// S-2: the audit event names the adjustment path, never its values.
	if !slices.Equal(ev.AdjustmentPaths, []string{"devices[/dev/dri]"}) || ev.AdjustmentsDropped != 0 {
		t.Errorf("preview audit AdjustmentPaths = %q (dropped %d), want [devices[/dev/dri]]", ev.AdjustmentPaths, ev.AdjustmentsDropped)
	}
}

// TestServicePreviewRenameReserved covers N10a: renaming a container in
// edit to a reserved name is 422 invalid_input with name_reserved (S-2).
func TestServicePreviewRenameReserved(t *testing.T) {
	for _, name := range []string{"foo-dockpit-bak-1a2b3c4d", "foo-dockpit-bak-x", "a-dockpit-bak-b", "a-DockPit-BAK-b"} {
		t.Run(name, func(t *testing.T) {
			s, e := newTestService(t)
			req := previewReq(t, s, func(sp *EditSpec) { sp.Name = name })
			_, ev, err := s.Preview(t.Context(), "anna", testGrant, jfID, req)
			var ee *Error
			if !errors.As(err, &ee) || ee.Code != ErrCodeInvalid || !slices.Contains(ee.Violations, Violation{Code: CodeNameReserved, Path: "name"}) {
				t.Fatalf("Preview(name=%q) err = %v, want %s with %s", name, err, ErrCodeInvalid, CodeNameReserved)
			}
			if ev == nil || ev.Outcome != "invalid" || !slices.Contains(ev.Codes, CodeNameReserved) {
				t.Errorf("audit = %+v", ev)
			}
			if slices.ContainsFunc(e.callLog(), func(c string) bool { return strings.HasPrefix(c, "create") }) {
				t.Error("create called")
			}
		})
	}
}

// RM-18 review: a container with only com.docker.stack.namespace is a
// Swarm container and not editable.
func TestServicePreviewStackNamespace(t *testing.T) {
	s, e := newTestService(t)
	editDoc(t, e, jfID, func(m map[string]any) {
		m["Config"].(map[string]any)["Labels"].(map[string]any)["com.docker.stack.namespace"] = "media"
	})
	req := previewReq(t, s, func(sp *EditSpec) { sp.Env = []EnvVar{{"TZ", "UTC"}} })
	_, ev, err := s.Preview(t.Context(), "anna", testGrant, jfID, req)
	if !isCode(err, ErrCodePolicy) {
		t.Fatalf("Preview err = %v, want %s", err, ErrCodePolicy)
	}
	if ev == nil || !slices.Contains(ev.Codes, CodeSwarmManaged) {
		t.Errorf("audit = %+v, want code %s", ev, CodeSwarmManaged)
	}
	if hasCall(e, "create") {
		t.Error("create called")
	}
}

// Each warning appears once: the projection of dockpitd rejects repeats.
func TestWarningsOnce(t *testing.T) {
	got := warnings(&EditSpec{Mounts: []Mount{{Type: "bind", Source: "/home/a/x"}, {Type: "bind", Source: "/home/a/y"}}}, nil)
	if !slices.Equal(got, []string{WarnWritableHome, WarnWritableBind}) {
		t.Errorf("warnings = %v", got)
	}
}
