package compose

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

var (
	oldImage = "sha256:" + strings.Repeat("a", 64)
	newImage = "sha256:" + strings.Repeat("b", 64)
)

func imageInspect(id string) string { return `{"Id":"` + id + `"}` }

// applied deploys once with the old image; the service app runs it.
func applied(t *testing.T, model string) *deployEnv {
	t.Helper()
	d := deployed1(t, model)
	d.images = map[string]string{"nginx": imageInspect(oldImage), oldImage: imageInspect(oldImage)}
	run := d.up.run
	d.up.run = func(ctx context.Context, emit func(string, bool)) upResult {
		res := run(ctx, emit)
		d.containers[0].ImageID = oldImage
		return res
	}
	if st := d.start(t); st.Outcome != JobApplied {
		t.Fatalf("first deploy = %+v", st)
	}
	d.answer = func(p ConfigPlan) ConfigAnswer {
		if p.Access == nil {
			return ConfigAnswer{Code: ConfigOK, Model: json.RawMessage(model)}
		}
		out := ConfigAnswer{Code: ConfigOK}
		for _, f := range p.Access.Files {
			data, err := os.ReadFile(filepath.Join(d.base, f))
			if err != nil {
				out.Files = append(out.Files, ModelFile{Path: f, State: FileReadMissing})
				continue
			}
			out.Files = append(out.Files, ModelFile{Path: f, State: FileReadOK, SHA256: hashHex(data)})
		}
		return out
	}
	return d
}

func (d *deployEnv) checkDeployed(actor, pull string) (CheckResult, error) {
	return d.s.Check(d.t.Context(), actor, grant, "web", CheckRequest{Source: SourceDeployed, Pull: pull}, &AuditEvent{})
}

func (d *deployEnv) startDeployed(t *testing.T, pull string) (CheckResult, JobStatus) {
	t.Helper()
	res, err := d.checkDeployed("alice", pull)
	if err != nil {
		t.Fatal(err)
	}
	out, err := d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.s.wg.Wait()
	st, err := d.s.Job("alice", out.JobID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return res, st
}

// SC-T-14: the deployed state comes back, without files and Compose.
func TestPrevious(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := applied(t, service(""))
		// The file changed, and a partly failed update moved the tag.
		if err := os.WriteFile(filepath.Join(d.base, "/home/alice/compose/web/compose.yaml"), []byte("broken: ["), 0o640); err != nil {
			t.Fatal(err)
		}
		d.images["nginx"] = imageInspect(newImage)
		runs := len(d.configPlans)
		res, st := d.startDeployed(t, "")
		if st.Outcome != JobApplied {
			t.Fatalf("status = %+v", st)
		}
		if len(res.NeedsAck) != 0 || len(res.Findings) != 0 || res.Revision != d.rev || res.Pull != PullMissing ||
			len(res.Plan.Services) != 1 || res.Plan.Services[0].Image != "nginx" || res.Plan.Services[0].PreviousImage != oldImage {
			t.Errorf("check = %+v", res)
		}
		if p := d.configPlans[runs]; p.Access == nil || len(p.YAML) != 0 {
			t.Errorf("worker plan = %+v", p)
		}
		up := d.up.runs[len(d.up.runs)-1].plan
		if up.Pull != PullNever || !strings.Contains(string(up.Model), `"image":"`+oldImage+`"`) {
			t.Errorf("up = %s %s", up.Pull, up.Model)
		}
		// The start and the end name the effective pull policy.
		for _, ev := range d.events[len(d.events)-2:] {
			if ev.Pull != PullNever {
				t.Errorf("audit %s pull = %q", ev.Operation, ev.Pull)
			}
		}
		// The state keeps the reference, so the next run judges it again.
		modelFile, _ := deployedFiles(st.JobID)
		stored, ok := d.stateFile(modelFile)
		if !ok || !strings.Contains(stored, `"image":"nginx"`) {
			t.Errorf("stored model = %s", stored)
		}
		if got := d.s.Registrations()["web"]; got.Images["app"] != "nginx" || got.Dir != "/home/alice/compose/web" {
			t.Errorf("registration = %+v", got)
		}
		// Another tag state between check and deploy refuses the confirmation.
		res, err := d.checkDeployed("alice", "")
		if err != nil {
			t.Fatal(err)
		}
		d.images["nginx"] = imageInspect(oldImage)
		_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce}, nil)
		wantCode(t, err, CodeConflict)
		// The image is gone.
		d.images = map[string]string{"nginx": imageInspect(newImage)}
		_, err = d.checkDeployed("alice", "")
		wantCode(t, err, CodePreviousUnavailable)
	})
}

// F-5: updating pulls for the references of the deployed state.
func TestUpdateImages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := applied(t, service(""))
		d.images["nginx"] = imageInspect(newImage)
		res, st := d.startDeployed(t, PullAlways)
		up := d.up.runs[len(d.up.runs)-1].plan
		if st.Outcome != JobApplied || up.Pull != PullAlways || res.Plan.Services[0].PreviousImage != "" ||
			!strings.Contains(string(up.Model), `"image":"nginx"`) {
			t.Errorf("update = %+v, %s %s", st, up.Pull, up.Model)
		}
	})
}

func TestMergeInputs(t *testing.T) {
	last := []deployedInput{{Path: "a", Resolved: "x", Content: "1"}, {Path: "b", Resolved: "y", Content: "1"},
		{Path: "l", Resolved: "y", Content: "1"}}
	got := mergeInputs(last, []deployedInput{{Path: "b", Resolved: "y", Content: "2"}, {Path: "c", Resolved: "z", Content: "2"}})
	want := []deployedInput{{Path: "a", Resolved: "x", Content: "1"}, {Path: "b", Resolved: "y", Content: "2"},
		{Path: "l", Resolved: "y", Content: "2"}}
	if !slices.Equal(got, want) || last[1].Content != "1" {
		t.Errorf("mergeInputs = %+v, last %+v", got, last)
	}
}

func TestPreviousUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, service(""))
		_, err := d.checkDeployed("alice", "")
		wantCode(t, err, CodePreviousUnavailable)

		d = applied(t, service(""))
		p, _, err := d.s.store.load("web")
		if err != nil {
			t.Fatal(err)
		}
		modelFile, _ := deployedFiles(p.Deployed.State)
		if err := d.s.store.write("web", modelFile, []byte(`{"services":{}}`)); err != nil {
			t.Fatal(err)
		}
		_, err = d.checkDeployed("alice", "")
		wantCode(t, err, CodeStorage)

		// A record without an image ID does not vouch for the image of today.
		d = applied(t, service(""))
		if p, _, err = d.s.store.load("web"); err != nil {
			t.Fatal(err)
		}
		p.Deployed.Services[0].ImageID = ""
		data, err := encodeJSON(p)
		if err == nil {
			err = d.s.store.write("web", projectFile, data)
		}
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.checkDeployed("alice", "")
		wantCode(t, err, CodePreviousUnavailable)
	})
}

// The owner brings the state back without the file, nobody else does (§3.3).
func TestPreviousWithoutFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := applied(t, service(""))
		if err := os.Remove(filepath.Join(d.base, "/home/alice/compose/web/compose.yaml")); err != nil {
			t.Fatal(err)
		}
		_, err := d.checkDeployed("bob", "")
		wantCode(t, err, CodeFileUnreadable)
		if _, st := d.startDeployed(t, ""); st.Outcome != JobApplied {
			t.Errorf("status = %+v", st)
		}
	})
}

// SC-T-15 and A-9: a changed secrets file recreates everything, and asks if
// others can have changed it.
func TestPreviousSecrets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const secret = "/home/alice/data/token"
		model := `{"name":"web","services":{"app":{"image":"nginx","secrets":[{"source":"t"}]}},` +
			`"secrets":{"t":{"name":"web_t","file":"` + secret + `"}}}`
		e, rev := checkEnv(t, model)
		e.mkdir("/home/alice/data")
		full := filepath.Join(e.base, secret)
		write := func(v string) {
			if err := os.WriteFile(full, []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write("one")
		answer := e.answer
		// The worker reports a secrets file as an input too.
		e.answer = func(p ConfigPlan) ConfigAnswer {
			out := answer(p)
			out.Files = []ModelFile{{Path: secret, State: FileReadOK, SHA256: hashHex([]byte("one"))}}
			out.Inputs = []InputFile{{Path: secret, SHA256: hashHex([]byte("one"))}}
			return out
		}
		d := &deployEnv{env: e, up: &upFake{}, rev: rev}
		base := deployed1(t, service(""))
		e.s.up, e.s.socket, e.s.runDir = d.up, base.s.socket, filepath.Join(t.TempDir(), "run")
		e.s.audit = func(AuditEvent) {}
		e.images = map[string]string{"nginx": imageInspect(oldImage)}
		d.up.run = func(context.Context, func(string, bool)) upResult {
			d.container("running", 0, "unless-stopped", "")
			d.containers[0].ImageID = oldImage
			return upResult{ended: true, inactive: true}
		}
		if st := d.start(t); st.Outcome != JobApplied {
			t.Fatalf("first = %+v", st)
		}
		changed := hashHex([]byte("one"))
		e.answer = func(p ConfigPlan) ConfigAnswer {
			return ConfigAnswer{Code: ConfigOK, Files: []ModelFile{{Path: secret, State: FileReadOK, SHA256: changed}}}
		}
		res, err := d.checkDeployed("alice", "")
		if err != nil || res.Plan.ForceRecreate || len(res.NeedsAck) != 0 {
			t.Fatalf("unchanged = %+v, %v", res, err)
		}
		changed = hashHex([]byte("two"))
		res, err = d.checkDeployed("alice", "")
		if err != nil || !res.Plan.ForceRecreate || res.Draft != nil {
			t.Fatalf("private file = %+v, %v", res, err)
		}
		if err := os.Chmod(full, 0o666); err != nil {
			t.Fatal(err)
		}
		res, err = d.checkDeployed("alice", "")
		if err != nil || !slices.Contains(res.NeedsAck, AckForeignDraft) || len(res.Inputs) != 1 {
			t.Fatalf("shared file = %+v, %v", res, err)
		}
		changed = hashHex([]byte("one"))
		if res, err = d.checkDeployed("alice", ""); err != nil || res.Draft != nil {
			t.Fatalf("shared, unchanged = %+v, %v", res, err)
		}

		// Deploying the state again keeps one entry per input path.
		inputs := func() int {
			p, _, err := e.s.store.load("web")
			if err != nil {
				t.Fatal(err)
			}
			return len(p.Deployed.Inputs)
		}
		first := inputs()
		for _, content := range []string{"two", "three"} {
			changed = hashHex([]byte(content))
			if _, st := d.startDeployed(t, ""); st.Outcome != JobApplied || inputs() != first {
				t.Fatalf("%s: %+v, inputs %d, first %d", content, st, inputs(), first)
			}
		}
		// The file source sees the same inputs: nothing changed, no draft.
		e.answer = func(p ConfigPlan) ConfigAnswer {
			out := answer(p)
			out.Files = []ModelFile{{Path: secret, State: FileReadOK, SHA256: changed}}
			out.Inputs = []InputFile{{Path: secret, SHA256: changed}}
			return out
		}
		if res, err = d.check("alice", d.rev); err != nil || res.Draft != nil {
			t.Fatalf("file check = %+v, %v", res, err)
		}
	})
}

// B4-5: the secrets file is a link to a file the files read as well. After
// deploying the deployed state with its new content, the check of the folder
// sees no change under either path.
func TestPreviousSecretsLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const target, link = "/home/alice/data/token", "/home/alice/data/link"
		model := `{"name":"web","services":{"app":{"image":"nginx","secrets":[{"source":"t"}]}},` +
			`"secrets":{"t":{"name":"web_t","file":"` + link + `"}}}`
		e, rev := checkEnv(t, model)
		e.mkdir("/home/alice/data")
		e.file(target, "one", 0o666)
		if err := os.Symlink("token", e.real(link)); err != nil {
			t.Fatal(err)
		}
		content := hashHex([]byte("one"))
		base := e.answer
		fromFiles := func(p ConfigPlan) ConfigAnswer {
			out := base(p)
			out.Files = []ModelFile{{Path: link, State: FileReadOK, SHA256: content}}
			out.Inputs = []InputFile{{Path: target, SHA256: content}, {Path: link, SHA256: content}}
			return out
		}
		e.answer = fromFiles
		d := &deployEnv{env: e, up: &upFake{}, rev: rev}
		s := deployed1(t, service(""))
		e.s.up, e.s.socket, e.s.runDir = d.up, s.s.socket, filepath.Join(t.TempDir(), "run")
		e.s.audit = func(AuditEvent) {}
		e.images = map[string]string{"nginx": imageInspect(oldImage)}
		d.up.run = func(context.Context, func(string, bool)) upResult {
			d.container("running", 0, "unless-stopped", "")
			d.containers[0].ImageID = oldImage
			return upResult{ended: true, inactive: true}
		}
		if st := d.start(t); st.Outcome != JobApplied {
			t.Fatalf("first = %+v", st)
		}
		content = hashHex([]byte("two"))
		// The deployed model names the resolved file.
		e.answer = func(ConfigPlan) ConfigAnswer {
			return ConfigAnswer{Code: ConfigOK, Files: []ModelFile{{Path: target, State: FileReadOK, SHA256: content}}}
		}
		if _, st := d.startDeployed(t, ""); st.Outcome != JobApplied {
			t.Fatalf("deployed = %+v", st)
		}
		e.answer = fromFiles
		if res, err := d.check("alice", d.rev); err != nil || res.Draft != nil {
			t.Fatalf("file check = %+v, %v", res, err)
		}
	})
}

// SC-19: the takeover check also runs for the deployed state.
func TestPreviousTakeover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := applied(t, service(""))
		d.containers[0].Labels[labelWorkingDir] = "/srv/other"
		res, err := d.checkDeployed("alice", "")
		if err != nil || !slices.Contains(res.NeedsAck, AckTakeover) || res.Takeover == nil {
			t.Fatalf("check = %+v, %v", res, err)
		}
		_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}, nil)
		wantCode(t, err, CodeDenied)
	})
}

// A held job lock answers busy before anything of a job is stopped.
func TestDeployLocksBeforeRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, service(""))
		req := d.request(t)
		up := &stuckUp{upFake: d.up}
		d.s.up = up
		d.s.lock = func() (func(), bool) { return nil, false }
		d.s.recovering.Store(true)
		_, err := d.deploy(req, nil)
		wantCode(t, err, CodeBusy)
		if !d.s.recovering.Load() {
			t.Error("recovered without the lock")
		}
	})
}

func (d *deployEnv) missing(t *testing.T) (string, []string) {
	t.Helper()
	res, err := d.check("alice", d.rev)
	if err != nil {
		t.Fatal(err)
	}
	return res.ConfirmNonce, res.ParentInterfaces
}

// SC-T-16: only missing external resources of the confirmed check are made.
func TestCreateResources(t *testing.T) {
	d := deployed1(t, `{"name":"web","services":{"app":{"image":"nginx","networks":{"lan":null},`+
		`"volumes":[{"type":"volume","source":"data","target":"/d"}]}},`+
		`"networks":{"lan":{"name":"lan-net","external":true}},"volumes":{"data":{"name":"media","external":true}}}`)
	sys := t.TempDir()
	for _, file := range []string{"eth0/device", "br0/bridge", "bond0/bonding", "docker0/bridge", "br-0123456789ab/bridge",
		"veth1/ifindex", "eth0.5/uevent"} {
		full := filepath.Join(sys, file)
		if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o755), os.WriteFile(full, []byte("DEVTYPE=vlan\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	// Only eth0.5 is a VLAN.
	if err := os.WriteFile(filepath.Join(sys, "veth1/uevent"), []byte("INTERFACE=veth1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d.s.sysNet = sys
	nonce, parents := d.missing(t)
	if !slices.Equal(parents, []string{"bond0", "br0", "eth0", "eth0.5"}) {
		t.Fatalf("parents = %v", parents)
	}
	d.netList = append(d.netList, netInfo("other", "10.9.0.0/24"))
	good := NetworkCreateRequest{Network: "lan-net", Driver: DriverMacvlan, Parent: "eth0", Subnet: "192.168.1.0/24",
		Gateway: "192.168.1.1", IPRange: "192.168.1.192/27", ConfirmNonce: nonce}
	create := func(change func(*NetworkCreateRequest)) error {
		in := good
		change(&in)
		_, err := d.s.NetworkCreate(t.Context(), "alice", grant, "web", in, &AuditEvent{})
		return err
	}
	for name, c := range map[string]struct {
		change       func(*NetworkCreateRequest)
		code, reason string
	}{
		"name":     {func(r *NetworkCreateRequest) { r.Network = "other" }, CodeInvalidInput, ReasonName},
		"driver":   {func(r *NetworkCreateRequest) { r.Driver = "host" }, CodeInvalidInput, ReasonDriver},
		"bridge":   {func(r *NetworkCreateRequest) { r.Driver = DriverBridge }, CodeInvalidInput, ReasonDriver},
		"parent":   {func(r *NetworkCreateRequest) { r.Parent = "docker0" }, CodeInvalidInput, ReasonParent},
		"subnet":   {func(r *NetworkCreateRequest) { r.Subnet = "192.168.1.5/24" }, CodeInvalidInput, ReasonSubnet},
		"loopback": {func(r *NetworkCreateRequest) { r.Subnet = "127.0.0.0/8" }, CodeInvalidInput, ReasonSubnet},
		"gateway":  {func(r *NetworkCreateRequest) { r.Gateway = "192.168.2.1" }, CodeInvalidInput, ReasonGateway},
		"broad":    {func(r *NetworkCreateRequest) { r.Gateway = "192.168.1.255" }, CodeInvalidInput, ReasonGateway},
		"range":    {func(r *NetworkCreateRequest) { r.IPRange = "192.168.0.0/16" }, CodeInvalidInput, ReasonIPRange},
		"overlap": {func(r *NetworkCreateRequest) { r.Subnet, r.Gateway, r.IPRange = "10.9.0.0/16", "10.9.0.1", "" },
			CodeInvalidInput, ReasonOverlap},
		"nonce": {func(r *NetworkCreateRequest) { r.ConfirmNonce = "x" }, CodeDenied, ""},
	} {
		t.Run(name, func(t *testing.T) {
			err := create(c.change)
			var e *Error
			if !errors.As(err, &e) || e.Code != c.code || e.Reason != c.reason {
				t.Errorf("error = %v (%+v)", err, e)
			}
		})
	}
	if len(d.madeNets) != 0 {
		t.Fatalf("made = %v", d.madeNets)
	}
	// The nonce is not used up.
	var ev AuditEvent
	if _, err := d.s.NetworkCreate(t.Context(), "alice", grant, "web", good, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Gateway != "192.168.1.1" || ev.IPRange != "192.168.1.192/27" {
		t.Errorf("audit = %+v", ev)
	}
	if n := d.madeNets; len(n) != 1 || n[0].Parent != "eth0" || n[0].Pool.IPRange != "192.168.1.192/27" {
		t.Errorf("made = %+v", n)
	}
	in := VolumeCreateRequest{Volume: "media", ConfirmNonce: nonce}
	if _, err := d.s.VolumeCreate(t.Context(), "alice", grant, "web", in, &AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(map[string]bool{"media": true}, set(d.madeVolumes...)) {
		t.Errorf("volumes = %v", d.madeVolumes)
	}
	d.volumes = map[string]string{"media": `{"Name":"media","Driver":"local"}`}
	_, err := d.s.VolumeCreate(t.Context(), "alice", grant, "web", in, &AuditEvent{})
	wantCode(t, err, CodeConflict)
	in.Volume = "else"
	_, err = d.s.VolumeCreate(t.Context(), "alice", grant, "web", in, &AuditEvent{})
	wantCode(t, err, CodeInvalidInput)
}

func FuzzDecodeEnv(f *testing.F) {
	f.Add([]byte("A='x'\nB='it\\'s'\n"))
	f.Add([]byte("A='x\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		vars, err := decodeEnv(data)
		if err != nil {
			return
		}
		if got := string(encodeEnv(vars)); got != string(data) {
			t.Errorf("encodeEnv(decodeEnv(%q)) = %q", data, got)
		}
	})
}

func TestDecodeEnv(t *testing.T) {
	for _, vars := range []map[string]string{{}, {"A": "", "B": "it's", "C": `a\b "$x" =' `}} {
		got, err := decodeEnv(encodeEnv(vars))
		if err != nil || !maps.Equal(got, vars) {
			t.Errorf("decodeEnv(encodeEnv(%q)) = %q, %v", vars, got, err)
		}
	}
}

func netInfo(name, subnet string) dockeredit.StackNetworkInfo {
	n := dockeredit.StackNetworkInfo{Name: name}
	n.IPAM.Config = []dockeredit.IPAMPool{{Subnet: subnet}}
	return n
}
