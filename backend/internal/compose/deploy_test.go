package compose

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// upFake stands for the up unit.
type upFake struct {
	runs    []upRun
	envFile string
	run     func(ctx context.Context, emit func(string, bool)) upResult
}

func (f *upFake) Settle() bool { return true }

func (f *upFake) Run(ctx context.Context, r upRun, emit func(string, bool)) upResult {
	f.runs = append(f.runs, r)
	data, err := os.ReadFile(r.envFile)
	if err != nil {
		return upResult{inactive: true, err: err}
	}
	f.envFile = string(data)
	return f.run(ctx, emit)
}

// folderLog records what a job does with folders.
type folderLog struct {
	folderFake
	made, removed []dockeredit.StackFolderEntry
}

func (f *folderLog) Make(ctx context.Context, user string, uid uint32,
	folders []dockeredit.StackFolderEntry) ([]dockeredit.StackFolderID, error) {
	f.made = folders
	return f.folderFake.Make(ctx, user, uid, folders)
}

func (f *folderLog) Remove(_ context.Context, _ string, _ uint32, folders []dockeredit.StackFolderEntry) ([]string, error) {
	f.removed = folders
	return nil, nil
}

type deployEnv struct {
	*env
	up     *upFake
	events []AuditEvent
	rev    string
}

var grant = sha256.Sum256([]byte("grant"))

func deployed1(t *testing.T, model string) *deployEnv {
	t.Helper()
	e, rev := checkEnv(t, model)
	d := &deployEnv{env: e, up: &upFake{}, rev: rev}
	e.s.up = d.up
	e.s.socket = func() (string, uint32, bool) { return "/run/docker.sock", 999, true }
	e.s.runDir = filepath.Join(t.TempDir(), "run")
	e.s.audit = func(ev AuditEvent) { d.events = append(d.events, ev) }
	e.s.auditSync = func(ev AuditEvent) error { d.events = append(d.events, ev); return nil }
	// up creates one running container for "app".
	d.up.run = func(_ context.Context, emit func(string, bool)) upResult {
		emit(" Container web-app-1  Started", false)
		d.container("running", 0, "unless-stopped", "")
		return upResult{ended: true, inactive: true}
	}
	return d
}

// container sets the one container of the service app.
func (d *deployEnv) container(status string, exit int, policy, health string) {
	d.containers = []dockeredit.StackContainer{{ID: testContainerID, ImageID: "sha256:1", Labels: map[string]string{
		labelProject: "web", labelService: "app", labelWorkingDir: "/home/alice/compose/web"}}}
	h := ""
	if health != "" {
		h = `,"Health":{"Status":"` + health + `"}`
	}
	code, _ := json.Marshal(exit)
	d.inspects = map[string]string{testContainerID: `{"RestartCount":0,"State":{"Status":"` + status +
		`","ExitCode":` + string(code) + h + `},"HostConfig":{"RestartPolicy":{"Name":"` + policy + `"}}}`}
}

func (d *deployEnv) request(t *testing.T) DeployRequest {
	t.Helper()
	res, err := d.check("alice", d.rev)
	if err != nil {
		t.Fatal(err)
	}
	return DeployRequest{ConfirmNonce: res.ConfirmNonce, Acknowledged: res.NeedsAck}
}

func (d *deployEnv) deploy(req DeployRequest, record func(AuditEvent) error) (DeployResult, error) {
	if record == nil {
		record = func(ev AuditEvent) error { d.events = append(d.events, ev); return nil }
	}
	return d.s.Deploy(context.Background(), "alice", grant, "web", req, &AuditEvent{}, record)
}

// start deploys and waits for the end of the job.
func (d *deployEnv) start(t *testing.T) JobStatus {
	t.Helper()
	out, err := d.deploy(d.request(t), nil)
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

func (d *deployEnv) stateFile(name string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(d.state, projectsDir, "web", name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		d.t.Fatal(err)
	}
	return string(data), true
}

func TestDeploy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, service(`"volumes":[{"type":"bind","source":"/home/alice/data/db","target":"/d"}]`))
		folders := &folderLog{}
		d.s.folders = folders
		st := d.start(t)
		if st.Outcome != JobApplied || st.Reason != "" || st.Phase != PhaseDone || st.FinishedAt == nil ||
			!slices.Equal(st.CreatedFolders, []string{"/home/alice/data", "/home/alice/data/db"}) ||
			!slices.Equal(st.Lines, []string{" Container web-app-1  Started"}) || st.Next != 1 {
			t.Fatalf("status = %+v", st)
		}
		if s := st.Services; len(s) != 1 || s[0].State != ServiceRunning || !s[0].OK || s[0].Containers != 1 {
			t.Errorf("services = %+v", st.Services)
		}
		if f := folders.made; len(f) != 2 || f[0].AnchorIno == 0 || f[1].AnchorIno != 0 || folders.removed != nil {
			t.Errorf("folders made %+v, removed %+v", f, folders.removed)
		}
		if _, ok := d.stateFile(jobFileName); ok {
			t.Error("job.json left")
		}
		modelFile, envFile := deployedFiles(st.JobID)
		model, ok := d.stateFile(modelFile)
		if !ok || model != string(d.up.runs[0].plan.Model) {
			t.Error("the stored model is not the one that ran")
		}
		if _, ok := d.stateFile(envFile); !ok {
			t.Error("no deployed.env")
		}
		if left, _ := os.ReadDir(d.s.runDir); len(left) != 0 {
			t.Errorf("runtime files left: %v", left)
		}
		got, err := d.get("alice", "web")
		if err != nil || got.LastOutcome != JobApplied || got.LastJobID != st.JobID || got.Deployed == nil ||
			got.Deployed.By != "alice" || got.Deployed.Revision != d.rev {
			t.Errorf("get = %+v, %v", got, err)
		}
		var ops []string
		for _, ev := range d.events {
			ops = append(ops, ev.Operation+" "+ev.Outcome)
		}
		if !slices.Equal(ops, []string{"deploy_start success", "deploy success"}) {
			t.Errorf("audit = %v", ops)
		}
		// The job of someone else does not exist.
		_, err = d.s.Job("bob", st.JobID, 0)
		wantCode(t, err, CodeJobNotFound)
		_, err = d.s.Cancel("bob", st.JobID, &AuditEvent{})
		wantCode(t, err, CodeJobNotFound)
		// Cancelling a finished job changes nothing.
		if _, err := d.s.Cancel("alice", st.JobID, &AuditEvent{}); err != nil {
			t.Error(err)
		}
	})
}

// SC-T-10: whatever changed since the check refuses the deployment.
func TestDeployRefused(t *testing.T) {
	const file = "/home/alice/compose/web/compose.yaml"
	for _, c := range []struct {
		name   string
		model  string
		change func(d *deployEnv, req *DeployRequest)
		code   string
	}{
		{"file", "", func(d *deployEnv, _ *DeployRequest) { d.file(file, "services: {}\n", 0o644) }, CodeConflict},
		{"variables", "", func(d *deployEnv, _ *DeployRequest) {
			if _, err := d.setVars("alice", "web", map[string]string{"A": "1"}, ""); err != nil {
				d.t.Fatal(err)
			}
		}, CodeConflict},
		{"model", "", func(d *deployEnv, _ *DeployRequest) {
			d.answer = func(ConfigPlan) ConfigAnswer {
				return ConfigAnswer{Code: ConfigOK, Model: json.RawMessage(service(`"hostname":"x"`))}
			}
		}, CodeConflict},
		{"docker state", "", func(d *deployEnv, _ *DeployRequest) { d.container("running", 0, "", "") }, CodeConflict},
		{"missing acknowledgement", service(`"privileged":true`), func(_ *deployEnv, r *DeployRequest) {
			r.Acknowledged = nil
		}, CodeAckRequired},
		{"unknown nonce", "", func(_ *deployEnv, r *DeployRequest) { r.ConfirmNonce = strings.Repeat("x", 22) },
			CodeDenied},
		{"no socket", "", func(d *deployEnv, _ *DeployRequest) {
			d.s.socket = func() (string, uint32, bool) { return "", 0, false }
		}, CodeUnavailableStack},
	} {
		t.Run(c.name, func(t *testing.T) {
			model := c.model
			if model == "" {
				model = service("")
			}
			d := deployed1(t, model)
			req := d.request(t)
			c.change(d, &req)
			_, err := d.deploy(req, nil)
			code := c.code
			if c.name == "no socket" {
				code = CodeUnavailable
			}
			wantCode(t, err, code)
			d.s.wg.Wait()
			if _, ok := d.stateFile(jobFileName); ok || len(d.up.runs) != 0 || len(d.events) != 0 {
				t.Errorf("job.json %t, %d runs, audit %+v", ok, len(d.up.runs), d.events)
			}
		})
	}
}

func TestDeployNeedsStartRecord(t *testing.T) {
	d := deployed1(t, service(""))
	req := d.request(t)
	_, err := d.deploy(req, func(AuditEvent) error { return errors.New("journal down") })
	wantCode(t, err, CodeInternal)
	d.s.wg.Wait()
	if _, ok := d.stateFile(jobFileName); ok || len(d.up.runs) != 0 {
		t.Error("something ran without a start record")
	}
	// The nonce works once.
	_, err = d.deploy(req, nil)
	wantCode(t, err, CodeDenied)
	// And the lock is free again.
	if st := d.start(t); st.Outcome == "" {
		t.Errorf("status = %+v", st)
	}
}

// SC-T-11: success needs running and healthy containers, or a one-off that
// ended with 0.
func TestDeployVerify(t *testing.T) {
	for _, c := range []struct {
		name, status, policy, health string
		exit                         int
		outcome, state               string
	}{
		{"running", "running", "unless-stopped", "", 0, JobApplied, ServiceRunning},
		{"healthy", "running", "always", "healthy", 0, JobApplied, ServiceRunning},
		{"one-off", "exited", "no", "", 0, JobApplied, ServiceCompleted},
		{"always restarted exit 0", "exited", "always", "", 0, JobFailed, ServiceExited},
		{"one-off failed", "exited", "no", "", 2, JobFailed, ServiceExited},
		{"unhealthy", "running", "always", "unhealthy", 0, JobFailed, ServiceUnhealthy},
		{"never healthy", "running", "always", "starting", 0, JobFailed, ServiceStarting},
		{"restart loop", "restarting", "always", "", 1, JobFailed, ServiceRestarting},
		{"only created", "created", "", "", 0, JobFailed, ServiceCreated},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := deployed1(t, service(""))
				d.up.run = func(context.Context, func(string, bool)) upResult {
					d.container(c.status, c.exit, c.policy, c.health)
					return upResult{ended: true, inactive: true}
				}
				st := d.start(t)
				reason := ""
				if c.outcome == JobFailed {
					reason = JobReasonVerify
				}
				if st.Outcome != c.outcome || st.Reason != reason || st.Services[0].State != c.state {
					t.Errorf("status = %+v", st)
				}
				modelFile, _ := deployedFiles(st.JobID)
				if _, ok := d.stateFile(modelFile); ok != (c.outcome == JobApplied) {
					t.Errorf("model stored = %t", ok)
				}
			})
		})
	}
}

func TestDeployMissingAndDisabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, `{"name":"web","services":{"app":{"image":"nginx","scale":0},"db":{"image":"nginx"}}}`)
		d.up.run = func(context.Context, func(string, bool)) upResult {
			return upResult{ended: true, inactive: true}
		}
		st := d.start(t)
		if st.Outcome != JobFailed || st.Services[0].State != ServiceDisabled || !st.Services[0].OK ||
			st.Services[1].State != ServiceMissing {
			t.Errorf("status = %+v", st)
		}
	})
}

func TestDeployUpResults(t *testing.T) {
	for _, c := range []struct {
		name   string
		result upResult
		after  time.Duration
		reason string
		// removed: folders may only go while up never ran.
		removed bool
	}{
		{"error", upResult{ended: true, inactive: true, exit: 1}, 0, JobReasonUp, false},
		{"sandbox", upResult{ended: true, inactive: true, code: upSandbox}, 0, JobReasonSandbox, false},
		{"unit", upResult{inactive: true}, 0, JobReasonUnit, false},
		{"open unit", upResult{}, 0, JobReasonUnit, false},
		{"timeout", upResult{inactive: true}, upRuntimeMax, JobReasonTimeout, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := deployed1(t, bindService("/home/alice/data"))
				folders := &folderLog{}
				d.s.folders = folders
				d.up.run = func(context.Context, func(string, bool)) upResult {
					time.Sleep(c.after)
					return c.result
				}
				st := d.start(t)
				if st.Outcome != JobFailed || st.Reason != c.reason || (folders.removed != nil) != c.removed {
					t.Errorf("status = %+v, removed %v", st, folders.removed)
				}
				got, err := d.get("alice", "web")
				if err != nil || got.LastOutcome != JobFailed || got.Deployed != nil {
					t.Errorf("get = %+v, %v", got, err)
				}
			})
		})
	}
}

// SC-T-13 and the lock: while a job runs the stack is busy; cancel and a
// stopping helper end it and keep the state.
func TestDeployCancelAndInterrupt(t *testing.T) {
	for _, outcome := range []string{JobCancelled, JobInterrupted} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := deployed1(t, service(""))
				d.up.run = func(ctx context.Context, _ func(string, bool)) upResult {
					<-ctx.Done()
					return upResult{inactive: true, err: ctx.Err()}
				}
				out, err := d.deploy(d.request(t), nil)
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				_, err = d.deploy(d.request(t), nil)
				wantCode(t, err, CodeBusy)
				_, err = d.save("alice", "web", "services: {}\n", d.rev)
				wantCode(t, err, CodeBusy)
				_, err = d.setVars("alice", "web", map[string]string{"A": "1"}, "")
				wantCode(t, err, CodeBusy)
				if _, ok := d.stateFile(jobFileName); !ok {
					t.Error("no job.json while running")
				}
				if outcome == JobCancelled {
					if _, err := d.s.Cancel("alice", out.JobID, &AuditEvent{}); err != nil {
						t.Fatal(err)
					}
				} else {
					d.s.Interrupt()
				}
				d.s.wg.Wait()
				st, err := d.s.Job("alice", out.JobID, 0)
				if err != nil || st.Outcome != outcome || st.Reason != "" || st.Services[0].State != ServiceMissing {
					t.Errorf("status = %+v, %v", st, err)
				}
				if _, ok := d.stateFile(jobFileName); ok {
					t.Error("job.json left")
				}
				if last := d.events[len(d.events)-1]; last.Operation != OpDeploy || last.Outcome != outcome {
					t.Errorf("audit = %+v", last)
				}
			})
		})
	}
}

// A killed helper leaves job.json; the start ends the job and runs nothing.
func TestRecoverJobs(t *testing.T) {
	d := deployed1(t, service(""))
	id := newJobID()
	marker, err := encodeJSON(jobFile{Version: 1, JobID: id, Stack: "web", User: "alice", StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.s.store.write("web", jobFileName, marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.s.runDir, 0o750); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(d.s.runDir, id+".env")
	if err := os.WriteFile(env, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.s.recoverJobs()
	got, err := d.get("alice", "web")
	if err != nil || got.LastOutcome != JobInterrupted || got.LastJobID != id {
		t.Errorf("get = %+v, %v", got, err)
	}
	_, jobLeft := d.stateFile(jobFileName)
	if _, err := os.Stat(env); !errors.Is(err, fs.ErrNotExist) || jobLeft || len(d.up.runs) != 0 {
		t.Errorf("env file: %v, job.json %t, %d runs", err, jobLeft, len(d.up.runs))
	}
}

// SC-T-4, SC-T-12, SC-T-15: values reach Compose only through the env file;
// output is masked; a changed secret forces new containers.
func TestDeploySecrets(t *testing.T) {
	const marker = "sup3r-secret-value"
	synctest.Test(t, func(t *testing.T) {
		model := `{"name":"web","services":{"app":{"image":"nginx","secrets":[{"source":"s"}]}},` +
			`"secrets":{"s":{"name":"web_s","environment":"TOKEN"}}}`
		d := deployed1(t, model)
		vars, err := d.setVars("alice", "web", map[string]string{"TOKEN": marker, "OTHER": "not-needed"}, "")
		if err != nil {
			t.Fatal(err)
		}
		up := d.up.run
		d.up.run = func(ctx context.Context, emit func(string, bool)) upResult {
			emit("\x1b[31mtoken is "+marker+"\x07", false)
			emit(strings.Repeat("a", 3*maxLineBytes), false)
			return up(ctx, emit)
		}
		st := d.start(t)
		if st.Outcome != JobApplied || st.ForceRecreate {
			t.Fatalf("status = %+v", st)
		}
		if d.up.envFile != "TOKEN='"+marker+"'\n" && !strings.Contains(d.up.envFile, marker) ||
			strings.Contains(d.up.envFile, "OTHER") {
			t.Errorf("env file = %q", d.up.envFile)
		}
		if st.Lines[0] != "token is •••" || len(st.Lines[1]) != maxLineBytes {
			t.Errorf("lines = %q", st.Lines[0])
		}
		data, err := json.Marshal([]any{st, d.events})
		if err != nil {
			t.Fatal(err)
		}
		project, _ := d.stateFile("project.json")
		for where, text := range map[string]string{"answer and audit": string(data), "project.json": project,
			"log": d.log.String()} {
			if strings.Contains(text, marker) {
				t.Errorf("%s holds a value", where)
			}
		}
		if _, err := d.setVars("alice", "web", map[string]string{"TOKEN": marker + "2"}, vars.VarsRevision); err != nil {
			t.Fatal(err)
		}
		if st := d.start(t); !st.ForceRecreate || !d.up.runs[1].plan.ForceRecreate {
			t.Errorf("status = %+v", st)
		}
	})
}

func TestOutputRing(t *testing.T) {
	var r outputRing
	for range maxOutputLines + 10 {
		r.add("x")
	}
	for _, c := range []struct{ ask, from, n int64 }{
		{0, 10, maxOutputLines}, {500, 500, 10}, {510, 510, 0}, {9999, 510, 0},
	} {
		lines, from := r.since(c.ask)
		if from != c.from || int64(len(lines)) != c.n || lines == nil {
			t.Errorf("since(%d) = %d lines from %d", c.ask, len(lines), from)
		}
	}
}

func TestMaskLineCut(t *testing.T) {
	// A cut line may end in half a value.
	line := strings.Repeat("a", 100) + "half-of-a-value"
	if got := maskLine(line, true, nil, false); strings.Contains(got, "half") {
		t.Errorf("maskLine = %q", got)
	}
}

func TestPlannedFoldersLimit(t *testing.T) {
	var mounts []string
	for i := range maxNewFolders + 1 {
		mounts = append(mounts, `{"type":"bind","source":"/home/alice/d/`+path.Base(strings.Repeat("x", i+1))+
			`","target":"/`+strings.Repeat("y", i+1)+`"}`)
	}
	e, rev := checkEnv(t, service(`"volumes":[`+strings.Join(mounts, ",")+`]`))
	_, err := e.check("alice", rev)
	if got := findingCodes(t, err); !slices.Contains(got, FindModelLimit) {
		t.Errorf("findings = %v", got)
	}
}

func TestDecodeDeploy(t *testing.T) {
	for _, c := range []struct {
		body string
		ok   bool
	}{
		{`{"confirmNonce":"n","acknowledged":["warnings","takeover","foreign_draft"],"confirmName":"web"}`, true},
		{`{"confirmNonce":"n"}`, true},
		{`{}`, false},
		{`{"confirmNonce":"n","acknowledged":["all"]}`, false},
		{`{"confirmNonce":"n","yaml":"x"}`, false},
		{`{"confirmNonce":"` + strings.Repeat("n", MaxDeployBody) + `"}`, false},
	} {
		if _, err := DecodeDeploy(strings.NewReader(c.body)); (err == nil) != c.ok {
			t.Errorf("DecodeDeploy(%.60s) = %v", c.body, err)
		}
	}
}

// takenOver is a stack with one foreign container the admin confirms.
func takenOver(t *testing.T, model string) (*deployEnv, DeployRequest) {
	t.Helper()
	d := deployed1(t, model)
	d.container("running", 0, "always", "")
	d.containers[0].Labels[labelWorkingDir] = "/srv/other"
	req := d.request(t)
	req.ConfirmName = "web"
	if !slices.Contains(req.Acknowledged, AckTakeover) {
		t.Fatalf("needsAck = %v", req.Acknowledged)
	}
	return d, req
}

func (d *deployEnv) confirmedIDs(t *testing.T) []string {
	t.Helper()
	p, _, err := d.s.store.load("web")
	if err != nil {
		t.Fatal(err)
	}
	return p.takeoverIDs()
}

type brokenFolders struct {
	folderFake
	e *env
}

// Make creates the first folder and fails.
func (f brokenFolders) Make(_ context.Context, _ string, _ uint32,
	folders []dockeredit.StackFolderEntry) ([]dockeredit.StackFolderID, error) {
	f.e.mkdir(folders[0].Path)
	return nil, errors.New("worker failed")
}

// The takeover is stored only when up may have run.
func TestDeployTakeover(t *testing.T) {
	for _, c := range []struct {
		name    string
		result  upResult
		folders bool
		kept    bool
	}{
		{"folder error", upResult{}, true, false},
		{"sandbox", upResult{ended: true, inactive: true, code: upSandbox}, false, false},
		{"not started", upResult{inactive: true, notStarted: true}, false, false},
		{"up failed", upResult{ended: true, inactive: true, exit: 1}, false, true},
		{"not proven inactive", upResult{}, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, req := takenOver(t, bindService("/home/alice/data/db"))
				if c.folders {
					d.s.folders = brokenFolders{e: d.env}
				}
				d.up.run = func(context.Context, func(string, bool)) upResult { return c.result }
				out, err := d.deploy(req, nil)
				if err != nil {
					t.Fatal(err)
				}
				d.s.wg.Wait()
				st, err := d.s.Job("alice", out.JobID, 0)
				if err != nil || st.Outcome != JobFailed {
					t.Fatalf("status = %+v, %v", st, err)
				}
				if got := len(d.confirmedIDs(t)) == 1; got != c.kept {
					t.Errorf("takeover stored = %t, want %t", got, c.kept)
				}
				again, err := d.check("alice", d.rev)
				if err != nil || slices.Contains(again.NeedsAck, AckTakeover) == c.kept {
					t.Errorf("needsAck = %v, %v", again.NeedsAck, err)
				}
				last := d.events[len(d.events)-1]
				if !slices.Equal(last.OriginDirs, []string{"/srv/other"}) || len(last.Images) != 1 {
					t.Errorf("audit = %+v", last)
				}
				if c.folders && (!slices.Equal(last.CreatedDirs, []string{"/home/alice/data"}) ||
					!slices.Equal(st.CreatedFolders, last.CreatedDirs) || len(d.up.runs) != 0) {
					t.Errorf("folders = %v, %v", last.CreatedDirs, st.CreatedFolders)
				}
			})
		})
	}
}

// A unit that is not proven inactive is a failure, whatever stopped the job.
func TestDeployUnprovenAfterStop(t *testing.T) {
	for _, stop := range []string{JobCancelled, JobInterrupted} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := deployed1(t, service(""))
				d.up.run = func(ctx context.Context, _ func(string, bool)) upResult {
					<-ctx.Done()
					return upResult{inactive: false, err: ctx.Err()}
				}
				out, err := d.deploy(d.request(t), nil)
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if stop == JobCancelled {
					if _, err := d.s.Cancel("alice", out.JobID, &AuditEvent{}); err != nil {
						t.Fatal(err)
					}
				} else {
					d.s.Interrupt()
				}
				d.s.wg.Wait()
				st, err := d.s.Job("alice", out.JobID, 0)
				if err != nil || st.Outcome != JobFailed || st.Reason != JobReasonUnit {
					t.Errorf("status = %+v, %v", st, err)
				}
			})
		})
	}
}

// A failing write of project.json keeps the earlier state whole.
func TestDeployedStateSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, service(""))
		first := d.start(t)
		d.containers = nil
		second := d.start(t)
		if first.Outcome != JobApplied || second.Outcome != JobApplied {
			t.Fatalf("outcomes %s %s", first.Outcome, second.Outcome)
		}
		oldModel, oldEnv := deployedFiles(first.JobID)
		newModel, newEnv := deployedFiles(second.JobID)
		for name, want := range map[string]bool{oldModel: false, oldEnv: false, newModel: true, newEnv: true} {
			if _, ok := d.stateFile(name); ok != want {
				t.Errorf("%s exists = %t", name, ok)
			}
		}
		// Files of a job that never reached project.json go at the next start.
		orphan, _ := deployedFiles(newJobID())
		if err := d.s.store.write("web", orphan, []byte("{}")); err != nil {
			t.Fatal(err)
		}
		d.s.recoverJobs()
		if _, ok := d.stateFile(orphan); ok {
			t.Error("orphan left")
		}
		if _, ok := d.stateFile(newModel); !ok {
			t.Error("state removed")
		}
	})
}

type stuckUp struct {
	*upFake
	stuck bool
}

func (s *stuckUp) Settle() bool { return !s.stuck }

// Without the proof that the unit is inactive nothing is deployed until a
// later attempt has it.
func TestDeployAfterFailedRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, service(""))
		up := &stuckUp{upFake: d.up, stuck: true}
		d.s.up = up
		d.s.recovering.Store(true)
		if d.s.recover() {
			t.Fatal("recovered")
		}
		if ev := d.events[0]; ev.Operation != OpRecovery || ev.Outcome != OutcomeFailed {
			t.Errorf("audit = %+v", ev)
		}
		_, err := d.deploy(d.request(t), nil)
		wantCode(t, err, CodeBusy)
		up.stuck = false
		if st := d.start(t); st.Outcome != JobApplied {
			t.Errorf("status = %+v", st)
		}
	})
}
