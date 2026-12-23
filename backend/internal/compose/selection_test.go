package compose

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The service update of a stack (registry spec §6.3, UR-T-9).

func TestDecodeCheckServices(t *testing.T) {
	ok, err := DecodeCheck(strings.NewReader(`{"source":"deployed","pull":"always","services":["web","db"]}`))
	if err != nil || !slices.Equal(ok.Services, []string{"db", "web"}) {
		t.Errorf("request = %+v, %v", ok, err)
	}
	many := make([]string, 65)
	for i := range many {
		many[i] = `"s` + strings.Repeat("a", i) + `"`
	}
	for _, body := range []string{
		`{"source":"deployed","pull":"always","services":[]}`,
		`{"source":"deployed","pull":"always","services":["-d"]}`,
		`{"source":"deployed","pull":"always","services":["a b"]}`,
		`{"source":"deployed","pull":"always","services":["a","a"]}`,
		`{"source":"deployed","pull":"always","services":["` + strings.Repeat("a", 129) + `"]}`,
		`{"source":"deployed","pull":"always","services":[` + strings.Join(many, ",") + `]}`,
		`{"source":"deployed","services":["a"]}`,
		`{"source":"file","pull":"always","revision":"` + strings.Repeat("0", 43) + `","services":["a"]}`,
	} {
		_, err := DecodeCheck(strings.NewReader(body))
		wantCode(t, err, CodeBadRequest)
	}
}

func FuzzValidService(f *testing.F) {
	for _, s := range []string{"web", "-x", "a b", "a.b_c-1", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if ValidService(s) && (s == "" || s[0] == '-' || len(s) > 128 || strings.ContainsAny(s, " \t\n\x00=")) {
			t.Errorf("accepted %q", s)
		}
	})
}

func modelOf(t *testing.T, services string) *model {
	t.Helper()
	m, err := decodeModel([]byte(`{"name":"web","services":{` + services + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestExpandSelection(t *testing.T) {
	const services = `"vpn":{"image":"a"},
		"net":{"image":"a","network_mode":"service:vpn"},
		"ipc":{"image":"a","ipc":"service:net"},
		"pid":{"image":"a","pid":"service:vpn"},
		"vol":{"image":"a","volumes_from":["ipc:ro"]},
		"dep":{"image":"a","depends_on":{"vpn":{"condition":"service_started","restart":true}}},
		"plain":{"image":"a","depends_on":{"vpn":{"condition":"service_started"}}},
		"other":{"image":"a","network_mode":"container:outside","volumes_from":["container:outside:ro"]}`
	for _, c := range []struct {
		selected, added []string
	}{
		{[]string{"vpn"}, []string{"dep", "ipc", "net", "pid", "vol"}},
		{[]string{"net"}, []string{"ipc", "vol"}},
		{[]string{"plain"}, []string{}},
		{[]string{"dep", "vpn"}, []string{"ipc", "net", "pid", "vol"}},
	} {
		if got := expand(modelOf(t, services), c.selected); !slices.Equal(got, c.added) {
			t.Errorf("expand(%v) = %v, want %v", c.selected, got, c.added)
		}
	}
}

func TestReferencesSlash(t *testing.T) {
	m := modelOf(t, `"a":{"image":"a","network_mode":"container:/x","volumes_from":["container:/y:ro"]}`)
	var got []string
	for _, r := range references(m.services["a"]) {
		got = append(got, r.container)
	}
	if !slices.Equal(got, []string{"x", "y"}) {
		t.Errorf("references = %v", got)
	}
}

// ctr is one container of the fake stack.
type ctr struct{ service, state, image, gen string }

func (c ctr) id() string { return hashHex([]byte(c.service + "/" + c.gen)) }

// set replaces the containers of the project "web".
func (d *deployEnv) set(list ...ctr) {
	d.containers, d.all, d.inspects = nil, nil, map[string]string{}
	for _, c := range list {
		name := "web-" + c.service + "-1" + c.gen
		if c.gen == "" {
			name = "web-" + c.service + "-1"
		}
		d.containers = append(d.containers, dockeredit.StackContainer{ID: c.id(), ImageID: c.image, State: c.state,
			Labels: map[string]string{labelProject: "web", labelService: c.service,
				labelWorkingDir: "/home/alice/compose/web"}})
		d.all = append(d.all, dockeredit.ContainerSummary{ID: c.id(), Names: []string{"/" + name}, State: c.state})
		d.inspects[c.id()] = `{"RestartCount":0,"State":{"Status":"` + c.state +
			`","ExitCode":0},"HostConfig":{"RestartPolicy":{"Name":"unless-stopped"}}}`
	}
}

// deployedStack has deployed services once, with the containers of list
// running the old image.
func deployedStack(t *testing.T, services string, list ...ctr) *deployEnv {
	t.Helper()
	model := `{"name":"web","services":{` + services + `}}`
	d := deployed1(t, model)
	d.images = map[string]string{"nginx": imageInspect(oldImage), "redis": imageInspect(oldImage),
		oldImage: imageInspect(oldImage), newImage: imageInspect(newImage)}
	d.up.run = func(context.Context, func(string, bool)) upResult {
		var all []ctr
		for _, name := range slices.Sorted(maps.Keys(modelOf(t, services).services)) {
			all = append(all, ctr{service: name, state: "running", image: oldImage})
		}
		d.set(all...)
		return upResult{ended: true, inactive: true}
	}
	if st := d.start(t); st.Outcome != JobApplied {
		t.Fatalf("first deploy = %+v", st)
	}
	d.set(list...)
	d.answer = func(ConfigPlan) ConfigAnswer { return ConfigAnswer{Code: ConfigOK} }
	return d
}

func (d *deployEnv) checkServices(services ...string) (CheckResult, error) {
	req := CheckRequest{Source: SourceDeployed, Pull: PullAlways, Services: services}
	return d.s.Check(d.t.Context(), "alice", grant, "web", req, &AuditEvent{})
}

const (
	svcVPN    = `"vpn":{"image":"nginx"},`
	svcClient = `"client":{"image":"redis","network_mode":"service:vpn"},`
	svcOther  = `"other":{"image":"redis"}`
)

func runs(service string) ctr  { return ctr{service: service, state: "running", image: oldImage} }
func idles(service string) ctr { return ctr{service: service, state: "exited", image: oldImage} }

func TestCheckSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployedStack(t, svcVPN+svcClient+svcOther, runs("vpn"), runs("client"), idles("other"))
		res, err := d.checkServices("vpn", "other")
		if err != nil {
			t.Fatal(err)
		}
		want := &Selection{Selected: []string{"other", "vpn"}, Added: []string{"client"}, Stopped: []string{"other"}}
		if got := res.Selection; got == nil || !slices.Equal(got.Selected, want.Selected) ||
			!slices.Equal(got.Added, want.Added) || !slices.Equal(got.Stopped, want.Stopped) {
			t.Errorf("selection = %+v", res.Selection)
		}
		whole, err := d.checkDeployed("alice", PullAlways)
		if err != nil || whole.Selection != nil {
			t.Errorf("whole = %+v, %v", whole.Selection, err)
		}
		_, err = d.checkServices("nope")
		if got := findingCodes(t, err); !slices.Equal(got, []string{FindServiceUnknown}) {
			t.Errorf("findings = %v", got)
		}
	})
}

func TestSelectionRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, c := range []struct {
			name, services string
			list           []ctr
			selected, want string
		}{
			{"container name", `"vpn":{"image":"nginx","container_name":"gate"},
				"client":{"image":"redis","network_mode":"container:gate"}`,
				[]ctr{runs("vpn"), runs("client")}, "vpn", FindServiceContainerRef},
			{"generated name", `"vpn":{"image":"nginx"},"client":{"image":"redis","pid":"container:web-vpn-1"}`,
				[]ctr{runs("vpn"), runs("client")}, "vpn", FindServiceContainerRef},
			{"volumes_from", `"vpn":{"image":"nginx"},"client":{"image":"redis","volumes_from":["container:web-vpn-1:ro"]}`,
				[]ctr{runs("vpn"), runs("client")}, "vpn", FindServiceContainerRef},
			{"added one referenced", svcVPN + svcClient + `"x":{"image":"redis","ipc":"container:web-client-1"}`,
				[]ctr{runs("vpn"), runs("client"), runs("x")}, "vpn", FindServiceContainerRef},
			{"target stopped", svcVPN + svcClient + svcOther,
				[]ctr{idles("vpn"), runs("client")}, "client", FindServiceDependency},
			{"target missing", svcVPN + svcClient + svcOther,
				[]ctr{runs("client")}, "client", FindServiceDependency},
			{"stopped selected target", svcVPN + svcClient + svcOther,
				[]ctr{idles("vpn"), runs("client")}, "vpn", FindServiceDependency},
			{"container target gone", `"app":{"image":"nginx","network_mode":"container:outside"}`,
				[]ctr{runs("app")}, "app", FindServiceDependency},
			{"volumes_from source gone", `"app":{"image":"nginx","volumes_from":["data"]},"data":{"image":"redis"}`,
				[]ctr{runs("app")}, "app", FindServiceDependency},
		} {
			d := deployedStack(t, c.services, c.list...)
			_, err := d.checkServices(c.selected)
			if got := findingCodes(t, err); !slices.Contains(got, c.want) {
				t.Errorf("%s: findings = %v", c.name, got)
			}
		}
		// Allowed: the reference goes to a running one that is not selected, a
		// stopped volumes_from source, and a stopped dependent.
		for _, c := range []struct {
			name, services string
			list           []ctr
			selected       string
		}{
			{"own reference", `"vpn":{"image":"nginx"},"client":{"image":"redis","network_mode":"container:web-vpn-1"}`,
				[]ctr{runs("vpn"), runs("client")}, "client"},
			{"stopped source", `"app":{"image":"nginx","volumes_from":["data"]},"data":{"image":"redis"}`,
				[]ctr{runs("app"), idles("data")}, "app"},
			{"stopped dependent", svcVPN + svcClient + svcOther,
				[]ctr{idles("vpn"), idles("client")}, "client"},
		} {
			d := deployedStack(t, c.services, c.list...)
			if _, err := d.checkServices(c.selected); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		}
	})
}

// runServices checks and deploys a selection and waits for the job.
func (d *deployEnv) runServices(t *testing.T, services ...string) JobStatus {
	t.Helper()
	res, err := d.checkServices(services...)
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
	return st
}

// after lets the next up leave the containers list.
func (d *deployEnv) after(list ...ctr) {
	d.up.run = func(context.Context, func(string, bool)) upResult {
		d.set(list...)
		return upResult{ended: true, inactive: true}
	}
}

func replaced(service, state string) ctr {
	return ctr{service: service, state: state, image: newImage, gen: "2"}
}

func TestUpdateSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployedStack(t, svcVPN+svcClient+svcOther+`,"idle":{"image":"redis"}`,
			runs("vpn"), runs("client"), runs("other"), idles("idle"))
		before, _, _ := d.s.store.load("web")
		d.images["nginx"], d.images["redis"] = imageInspect(newImage), imageInspect(newImage)
		d.after(replaced("vpn", "running"), replaced("client", "running"), runs("other"), replaced("idle", "created"))
		st := d.runServices(t, "vpn", "idle")
		if st.Outcome != JobApplied {
			t.Fatalf("status = %+v", st)
		}
		var names []string
		for _, s := range st.Services {
			names = append(names, s.Name)
		}
		if s := st.Services; len(s) == 3 && (s[1].State != ServiceCreated || !s[1].OK) {
			t.Errorf("stopped one = %+v", s[1])
		}
		if !slices.Equal(names, []string{"client", "idle", "vpn"}) {
			t.Errorf("services = %+v", st.Services)
		}
		plan := d.up.runs[len(d.up.runs)-1].plan
		if !slices.Equal(plan.Services, []string{"client", "vpn"}) || !slices.Equal(plan.Stopped, []string{"idle"}) ||
			plan.Pull != PullAlways || plan.ForceRecreate {
			t.Errorf("plan = %+v", plan)
		}
		after, _, _ := d.s.store.load("web")
		old, now := before.Deployed, after.Deployed
		if now.State != st.JobID || now.ModelHash != old.ModelHash || !slices.Equal(now.Warnings, old.Warnings) ||
			!slices.Equal(now.Secrets, old.Secrets) || !slices.Equal(now.Inputs, old.Inputs) {
			t.Errorf("record = %+v, was %+v", now, old)
		}
		for _, s := range now.Services {
			want := newImage
			if s.Name == "other" {
				want = oldImage
			}
			if s.ImageID != want {
				t.Errorf("image of %s = %s", s.Name, s.ImageID)
			}
		}
		modelFile, envFile := deployedFiles(st.JobID)
		if stored, ok := d.stateFile(modelFile); !ok || hashHex([]byte(stored)) != now.ModelHash {
			t.Error("stored model does not match")
		}
		if _, ok := d.stateFile(envFile); !ok {
			t.Error("no env file")
		}
		for _, ev := range d.events[len(d.events)-2:] {
			if !slices.Equal(ev.Services, []string{"client", "idle", "vpn"}) {
				t.Errorf("audit %s services = %v", ev.Operation, ev.Services)
			}
		}
	})
}

func TestUpdateSelectionVerify(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, c := range []struct {
			name, failed string
			after        []ctr
		}{
			{"another one stopped", "other", []ctr{replaced("vpn", "running"), idles("other"), idles("idle")}},
			{"another one gone", "other", []ctr{replaced("vpn", "running"), idles("idle")}},
			{"stopped one started", "idle", []ctr{replaced("vpn", "running"), runs("other"), replaced("idle", "running")}},
			{"stopped one not renewed", "idle", []ctr{replaced("vpn", "running"), runs("other"), idles("idle")}},
			{"selected one created", "vpn", []ctr{replaced("vpn", "created"), runs("other"), replaced("idle", "created")}},
		} {
			d := deployedStack(t, svcVPN+svcOther+`,"idle":{"image":"redis"}`,
				runs("vpn"), runs("other"), idles("idle"))
			d.images["nginx"], d.images["redis"] = imageInspect(newImage), imageInspect(newImage)
			d.after(c.after...)
			st := d.runServices(t, "vpn", "idle")
			if st.Outcome != JobFailed || st.Reason != JobReasonVerify ||
				!slices.ContainsFunc(st.Services, func(s ServiceStatus) bool { return s.Name == c.failed && !s.OK }) {
				t.Errorf("%s: status = %+v", c.name, st)
			}
		}
		// Without a new image a stopped service keeps its container.
		d := deployedStack(t, svcVPN+svcOther, runs("vpn"), idles("other"))
		d.after(runs("vpn"), idles("other"))
		if st := d.runServices(t, "other"); st.Outcome != JobApplied {
			t.Errorf("unchanged = %+v", st)
		}
	})
}

// A change between check and deploy, also of what runs, refuses.
func TestSelectionBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployedStack(t, svcVPN+svcOther, runs("vpn"), runs("other"))
		res, err := d.checkServices("vpn")
		if err != nil {
			t.Fatal(err)
		}
		d.set(idles("vpn"), runs("other"))
		_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}, nil)
		wantCode(t, err, CodeConflict)
	})
}

// writable_layer and origin_unverified concern the selection only and are asked
// for on every run.
func TestSelectionWarnings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployedStack(t, svcVPN+svcOther, runs("vpn"), runs("other"))
		d.s.proofs = &proofsFake{}
		d.changes = map[string]string{runs("vpn").id(): `[{"Path":"/etc/x","Kind":1}]`,
			runs("other").id(): `[{"Path":"/etc/y","Kind":1}]`}
		d.images[oldImage] = `{"Id":"` + oldImage + `","RepoDigests":["nginx@` + newImage + `"]}`
		for range 2 {
			res, err := d.checkServices("vpn")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, w := range res.Warnings {
				got = append(got, w.Code+":"+w.Service)
			}
			if !slices.Equal(got, []string{"origin_unverified:vpn", "writable_layer:vpn"}) ||
				!slices.Contains(res.NeedsAck, AckOriginUnverified) || !slices.Contains(res.NeedsAck, AckWritableLayer) {
				t.Errorf("warnings = %v, needsAck %v", got, res.NeedsAck)
			}
			_, err = d.deploy(DeployRequest{ConfirmNonce: res.ConfirmNonce}, nil)
			wantCode(t, err, CodeAckRequired)
		}
	})
}

func TestChangedSecrets(t *testing.T) {
	// The record holds another hash for the config of "vpn".
	m := modelOf(t, `"vpn":{"image":"nginx","configs":[{"source":"c"}]},"other":{"image":"redis"}`)
	last := []deployedSecret{{"configs/c", hashHex([]byte("one"))}}
	now := []deployedSecret{{"configs/c", hashHex([]byte("two"))}}
	got := changedSecrets(m, []string{"vpn"}, last, now)
	if !maps.EqualFunc(got, map[string][]string{"vpn": {"configs/c"}}, slices.Equal) {
		t.Errorf("changed = %v", got)
	}
	if got := changedSecrets(m, []string{"other"}, last, now); len(got) != 0 {
		t.Errorf("changed of other = %v", got)
	}
	if got := changedSecrets(m, []string{"vpn"}, now, now); len(got) != 0 {
		t.Errorf("unchanged = %v", got)
	}
}

// A changed secrets file asks on every run and recreates the selection; the
// stored hashes stay.
func TestSelectionSecrets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const secret = "/home/alice/data/token"
		model := `{"name":"web","services":{"app":{"image":"nginx","secrets":[{"source":"t"}]}},` +
			`"secrets":{"t":{"name":"web_t","file":"` + secret + `"}}}`
		d := deployed1(t, model)
		d.mkdir("/home/alice/data")
		if err := os.WriteFile(d.base+secret, []byte("one"), 0o600); err != nil {
			t.Fatal(err)
		}
		content := hashHex([]byte("one"))
		answer := d.answer
		d.answer = func(p ConfigPlan) ConfigAnswer {
			out := answer(p)
			out.Files = []ModelFile{{Path: secret, State: FileReadOK, SHA256: content}}
			return out
		}
		d.images = map[string]string{"nginx": imageInspect(oldImage)}
		d.up.run = func(context.Context, func(string, bool)) upResult {
			d.set(runs("app"))
			return upResult{ended: true, inactive: true}
		}
		if st := d.start(t); st.Outcome != JobApplied {
			t.Fatalf("first = %+v", st)
		}
		before, _, _ := d.s.store.load("web")
		d.answer = func(ConfigPlan) ConfigAnswer {
			return ConfigAnswer{Code: ConfigOK, Files: []ModelFile{{Path: secret, State: FileReadOK, SHA256: content}}}
		}
		content = hashHex([]byte("two"))
		for range 2 {
			res, err := d.checkServices("app")
			if err != nil {
				t.Fatal(err)
			}
			if !res.Plan.ForceRecreate || !slices.Contains(res.NeedsAck, AckInputsChanged) ||
				!slices.Contains(warningCodes(res), WarnInputsChanged) {
				t.Fatalf("result = %+v", res)
			}
			if st := d.runServices(t, "app"); st.Outcome != JobApplied {
				t.Fatalf("status = %+v", st)
			}
			if !d.up.runs[len(d.up.runs)-1].plan.ForceRecreate {
				t.Error("not recreated")
			}
			after, _, _ := d.s.store.load("web")
			if !slices.Equal(after.Deployed.Secrets, before.Deployed.Secrets) {
				t.Errorf("secrets = %+v", after.Deployed.Secrets)
			}
		}
		// The whole stack is as before: recreate without this warning.
		res, err := d.checkDeployed("alice", PullAlways)
		if err != nil || !res.Plan.ForceRecreate || slices.Contains(res.NeedsAck, AckInputsChanged) {
			t.Errorf("whole = %+v, %v", res, err)
		}
	})
}

func TestSelectionLogins(t *testing.T) {
	m := modelOf(t, `"a":{"image":"ghcr.io/x/a","volumes":[{"type":"image","source":"quay.io/x/v","target":"/v"}]},
		"b":{"image":"lscr.io/x/b","use_api_socket":true}`)
	part := m.restrict([]string{"a"})
	if got := imageRegistries(part); !slices.Equal(got, []string{"ghcr.io", "quay.io"}) {
		t.Errorf("registries = %v", got)
	}
	if len(part.services) != 1 || len(m.services) != 2 || !usesAPISocket(m, nil) {
		t.Errorf("restrict changed the model: %v", m.services)
	}
}

// The argv of the two runs (golden).
func TestUpArgsServices(t *testing.T) {
	p := testUpPlan
	p.Pull, p.Services, p.Stopped, p.ForceRecreate = PullAlways, []string{"client", "vpn"}, []string{"idle"}, true
	const head = "--ansi never --progress plain -p web --project-directory /home/alice/compose/web " +
		"--env-file /run/credentials/dockpit-compose-up.service/env --profile extra -f - "
	var got []string
	for _, args := range upCommands(p) {
		got = append(got, strings.Join(args, " "))
	}
	want := []string{
		head + "up -d --no-build --no-deps --pull always --force-recreate -- client vpn",
		head + "up --no-start --no-build --no-deps --pull always --force-recreate -- idle",
	}
	if !slices.Equal(got, want) {
		t.Errorf("args = %q", got)
	}
	p.Services = nil
	if c := upCommands(p); len(c) != 1 || !slices.Contains(c[0], "--no-start") {
		t.Errorf("stopped only = %v", c)
	}
	p.Services, p.Stopped = []string{"vpn"}, nil
	if c := upCommands(p); len(c) != 1 || !slices.Contains(c[0], "-d") {
		t.Errorf("running only = %v", c)
	}
	if c := upCommands(testUpPlan); len(c) != 1 || slices.Contains(c[0], "--no-deps") {
		t.Errorf("whole stack = %v", c)
	}
}

func TestUpPlanServices(t *testing.T) {
	good := testUpPlan
	good.Pull, good.Services = PullAlways, []string{"a"}
	if err := good.validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(p *upPlan){
		"pull":   func(p *upPlan) { p.Pull = PullMissing },
		"option": func(p *upPlan) { p.Services = []string{"--rmi"} },
		"both":   func(p *upPlan) { p.Stopped = []string{"a"} },
		"twice":  func(p *upPlan) { p.Services = []string{"a", "a"} },
	} {
		p := good
		change(&p)
		if p.validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// The second run does not follow a failed first one.
func TestUpWorkerTwoRuns(t *testing.T) {
	p := testUpPlan
	p.Pull, p.Services, p.Stopped = PullAlways, []string{"a"}, []string{"b"}
	for _, exit := range []int{0, 1} {
		var runs [][]string
		w := upWorker{sandbox: lockedView(),
			readFile: func(string) ([]byte, error) { return nil, nil },
			run: func(_ context.Context, args, _ []string, stdin []byte, _ io.Writer) (int, error) {
				if !json.Valid(stdin) {
					t.Error("no model")
				}
				runs = append(runs, args)
				return exit, nil
			}}
		got := serveUp(t, w, p)
		if len(runs) != 2-exit || got[len(got)-1].Exit != exit {
			t.Errorf("exit %d: %d runs, %+v", exit, len(runs), got)
		}
	}
}
