package compose

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

const testContainerID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// folderFake allows every folder the check itself would allow.
type folderFake struct{ reserved string }

func (folderFake) Creatable(string, string) bool           { return true }
func (f folderFake) Reserved(p string) bool                { return p == f.reserved }
func (folderFake) Available(context.Context, string) error { return nil }
func (folderFake) Settle() bool                            { return true }

func (folderFake) Make(_ context.Context, _ string, _ uint32,
	folders []dockeredit.StackFolderEntry) ([]dockeredit.StackFolderID, error) {
	return make([]dockeredit.StackFolderID, len(folders)), nil
}

func (folderFake) Remove(context.Context, string, uint32, []dockeredit.StackFolderEntry) ([]string, error) {
	return nil, nil
}

// checkEnv is a project "web" of alice whose config worker returns model.
func checkEnv(t *testing.T, model string) (*env, string) {
	t.Helper()
	e := newEnv(t)
	e.s.folders = folderFake{}
	e.s.policy = &dockeredit.Policy{BindRoots: []string{"/home"}, Registries: &[]string{"docker.io"}}
	rev := e.project("web", "services:\n  app:\n    image: nginx\n")
	e.answer = func(ConfigPlan) ConfigAnswer {
		return ConfigAnswer{Code: ConfigOK, Model: json.RawMessage(model)}
	}
	return e, rev
}

func (e *env) check(actor, rev string) (CheckResult, error) {
	return e.s.Check(e.t.Context(), actor, sha256.Sum256([]byte("grant")), "web",
		CheckRequest{Source: SourceFile, Revision: rev}, &AuditEvent{})
}

// service is a model with the one service "app"; extra are further keys of it.
func service(extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return `{"name":"web","services":{"app":{"image":"nginx"` + extra + `}}}`
}

func bindService(source string) string {
	return service(`"volumes":[{"type":"bind","source":"` + source + `","target":"/data"}]`)
}

func findingCodes(t *testing.T, err error) []string {
	t.Helper()
	e, ok := errors.AsType[*Error](err)
	if !ok || e.Code != CodeInvalid {
		t.Fatalf("error = %v, want compose_invalid", err)
	}
	var out []string
	for _, f := range e.Findings {
		out = append(out, f.Code)
	}
	return out
}

func warningCodes(r CheckResult) []string {
	var out []string
	for _, w := range r.Warnings {
		out = append(out, w.Code)
	}
	return out
}

func TestCheck(t *testing.T) {
	e, rev := checkEnv(t, service(""))
	got, err := e.check("alice", rev)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfirmNonce == "" || got.ModelHash == "" || len(got.NeedsAck) != 0 || got.Revision != rev ||
		got.Pull != PullMissing || got.WaitSeconds != 60 || len(got.Plan.Services) != 1 || got.Draft != nil {
		t.Errorf("result = %+v", got)
	}
	plan := e.configPlans[0]
	if plan.Home != "/home/alice" || plan.UID != 1000 || plan.Dir != "/home/alice/compose/web" || plan.Name != "web" {
		t.Errorf("plan = %+v", plan)
	}
	// Another admin gets Compose run with the home of the owner, but sees the
	// draft of someone else.
	other, err := e.check("bob", rev)
	if err != nil {
		t.Fatal(err)
	}
	if p := e.configPlans[1]; p.Home != "/home/alice" || p.UID != 1001 {
		t.Errorf("plan of bob = %+v", p)
	}
	if other.Draft == nil || !slices.Contains(other.Draft.Reasons, DraftNotOwner) ||
		!slices.Contains(other.NeedsAck, AckForeignDraft) {
		t.Errorf("draft = %+v, needsAck %v", other.Draft, other.NeedsAck)
	}
}

func TestCheckRefused(t *testing.T) {
	e, rev := checkEnv(t, service(""))
	_, err := e.check("alice", strings.Repeat("0", 43))
	wantCode(t, err, CodeRevision)
	_, err = e.s.Check(t.Context(), "alice", [32]byte{}, "web", CheckRequest{Source: SourceDeployed}, &AuditEvent{})
	wantCode(t, err, CodePreviousUnavailable)
	_, err = e.s.Check(t.Context(), "alice", [32]byte{}, "nope",
		CheckRequest{Source: SourceFile, Revision: rev}, &AuditEvent{})
	wantCode(t, err, CodeNotFound)
	if len(e.configPlans) != 0 {
		t.Errorf("%d runs of the config worker", len(e.configPlans))
	}
	e.engineErr = errors.New("down")
	_, err = e.check("alice", rev)
	wantCode(t, err, CodeDockerUnavailable)
}

func TestCheckConfigAnswers(t *testing.T) {
	for _, c := range []struct {
		name    string
		answer  ConfigAnswer
		code    string
		finding []string
	}{
		{"conflict", ConfigAnswer{Code: ConfigConflict}, CodeConflict, nil},
		{"sandbox", ConfigAnswer{Code: ConfigSandbox}, CodeInternal, nil},
		{"unknown code", ConfigAnswer{Code: "other"}, CodeInternal, nil},
		{"unknown finding", ConfigAnswer{Code: ConfigRejected, Findings: []Finding{{Code: "made_up"}}},
			CodeInternal, nil},
		{"remote", ConfigAnswer{Code: ConfigFailed, Output: []byte("remote resource disabled")}, CodeInvalid,
			[]string{FindRemoteSource}},
		{"missing variable", ConfigAnswer{Code: ConfigFailed,
			Variables: []ConfigVariable{{Name: "NEEDED", Required: true}}}, CodeInvalid,
			[]string{FindConfigFailed, FindVariableMissing}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, rev := checkEnv(t, service(""))
			e.answer = func(ConfigPlan) ConfigAnswer { return c.answer }
			_, err := e.check("alice", rev)
			wantCode(t, err, c.code)
			if c.finding != nil {
				if got := findingCodes(t, err); !slices.Equal(got, c.finding) {
					t.Errorf("findings = %v, want %v", got, c.finding)
				}
			}
		})
	}
}

func TestMaskValues(t *testing.T) {
	got := maskValues([]byte("\x1b[31mbad secretvalue and short abc\x07\n"),
		map[string]string{"A": "secretvalue", "B": "abc"})
	if got != "bad ••• and short abc\n" {
		t.Errorf("maskValues = %q", got)
	}
}

func TestCheckFindings(t *testing.T) {
	seccomp := service(`"security_opt":["seccomp=builtin"]`)
	for _, c := range []struct {
		name, model, version string
		want                 []string
	}{
		{"unknown top key", `{"services":{},"other":1}`, "", []string{FindKeyUnsupported}},
		{"models", `{"services":{},"models":{}}`, "", []string{FindModels}},
		{"jobs", `{"services":{},"jobs":{}}`, "", []string{FindKeyUnsupported}},
		{"build", service(`"build":{"context":"."}`), "", []string{FindBuild}},
		{"provider", service(`"provider":{"type":"x"}`), "", []string{FindProvider}},
		{"pre_start", service(`"pre_start":[]`), "", []string{FindKeyUnsupported}},
		{"unknown service key", service(`"new_thing":1`), "", []string{FindKeyUnsupported}},
		{"no image", `{"services":{"app":{}}}`, "", []string{FindImageMissing}},
		{"reserved label", service(`"labels":{"com.docker.compose.project":"x"}`), "", []string{FindLabelReserved}},
		{"reserved deploy label", service(`"deploy":{"labels":{"io.dockpit.a":"x"}}`), "", []string{FindLabelReserved}},
		{"reserved volume label", `{"services":{},"volumes":{"v":{"name":"v","labels":{"io.dockpit.a":"1"}}}}`, "",
			[]string{FindLabelReserved}},
		{"env name", `{"services":{},"secrets":{"s":{"environment":"A\nB"}}}`, "", []string{FindEnvName}},
		{"credential spec", service(`"credential_spec":{"file":"x"}`), "", []string{FindCredentialSpec}},
		{"seccomp file", service(`"security_opt":["seccomp=/etc/x.json"]`), "", []string{FindSeccomp}},
		{"seccomp colon", service(`"security_opt":["seccomp:/etc/x.json"]`), "", []string{FindSeccomp}},
		{"seccomp builtin too old", seccomp, "2.32.4", []string{FindSeccomp}},
		{"resource name", `{"services":{},"volumes":{"v":{"name":"../x"}}}`, "", []string{FindResourceName}},
		{"protected", bindService("/var/lib/dockpit/tls"), "", []string{FindPathProtected}},
		{"process", bindService("/proc/1/root"), "", []string{FindPathProtected}},
		{"credentials", bindService("/run/credentials"), "", []string{FindPathProtected}},
		{"unit credentials", bindService("/run/credentials/dockpit-compose-up.service"), "", []string{FindPathProtected}},
		{"helper run files", bindService("/run/dockpit-compose"), "", []string{FindPathProtected}},
		{"unverifiable", bindService("/tmp/x"), "", []string{FindPathUnverifiable}},
		{"hidden from the helper", bindService("/usr/lib/modules/6.12/kernel"), "",
			[]string{FindPathUnverifiable}},
		{"missing outside home", bindService("/srv/data"), "", []string{FindBindMissing}},
		{"dollar", bindService("/home/alice/a$$b"), "", []string{FindPathInvalid}},
		{"volume type", service(`"volumes":[{"type":"other","source":"x","target":"/x"}]`), "",
			[]string{FindVolumeUnsupported}},
		{"volume options", `{"services":{},"volumes":{"v":{"name":"v","driver_opts":{"type":"bpf","device":"x"}}}}`,
			"", []string{FindVolumeUnsupported}},
		{"relative device", `{"services":{},"volumes":{"v":{"name":"v","driver_opts":{"o":"bind","device":"x"}}}}`,
			"", []string{FindPathInvalid}},
		{"protected volume device",
			`{"services":{},"volumes":{"v":{"name":"v","driver_opts":{"o":"bind","device":"/run/dockpit"}}}}`,
			"", []string{FindPathProtected}},
		{"protected lowerdir",
			`{"services":{},"volumes":{"v":{"name":"v","driver_opts":{"type":"overlay","o":"lowerdir=/var/lib/dockpit:/srv"}}}}`,
			"", []string{FindPathProtected}},
		{"secret unreadable", `{"services":{},"secrets":{"s":{"file":"/home/alice/nope"}}}`, "",
			[]string{FindSecretUnreadable}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, rev := checkEnv(t, c.model)
			if c.version != "" {
				e.s.probe = func(context.Context) Availability {
					return Availability{OK: true, Version: c.version, MinVersion: MinVersion}
				}
			}
			_, err := e.check("alice", rev)
			if got := findingCodes(t, err); !slices.Equal(got, c.want) {
				t.Errorf("findings = %v, want %v", got, c.want)
			}
		})
	}
}

func TestMissingResources(t *testing.T) {
	model := `{"name":"web","services":{"app":{"image":"nginx","networks":{"lan":null}}},` +
		`"networks":{"lan":{"name":"lan","external":true}},"volumes":{"v":{"name":"data","external":true}}}`
	e, rev := checkEnv(t, model)
	got, err := e.check("alice", rev)
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, f := range got.Findings {
		codes = append(codes, f.Code+" "+f.Name)
	}
	if !slices.Equal(codes, []string{"network_missing lan", "volume_missing data"}) {
		t.Errorf("findings = %v", codes)
	}
	e.networks = map[string]string{"lan": `{"Id":"1","Name":"lan","Driver":"bridge"}`}
	e.volumes = map[string]string{"data": `{"Name":"data","Driver":"local"}`}
	if got, err = e.check("alice", rev); err != nil || len(got.Findings) != 0 {
		t.Errorf("findings = %+v, %v", got.Findings, err)
	}
}

func TestWarningsAndAcknowledgement(t *testing.T) {
	e, rev := checkEnv(t, service(`"privileged":true`))
	first, err := e.check("alice", rev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(warningCodes(first), []string{"privileged"}) || !first.Warnings[0].New ||
		!slices.Equal(first.NeedsAck, []string{AckWarnings}) {
		t.Fatalf("result = %+v", first)
	}
	// A warning the last deployment had needs no acknowledgement, a changed
	// value does.
	p, _, err := e.s.load("web")
	if err != nil {
		t.Fatal(err)
	}
	p.Deployed = &deployed{At: e.s.now(), By: "alice", Revision: rev, VarsRevision: first.VarsRevision,
		ModelHash: first.ModelHash}
	bind := func(target string) ConfigAnswer {
		return ConfigAnswer{Code: ConfigOK, Model: json.RawMessage(
			service(`"volumes":[{"type":"bind","source":"/home/alice","target":"` + target + `"}]`))}
	}
	if !p.Deployed.valid() {
		t.Log("deployed state not complete")
	}
	e.answer = func(ConfigPlan) ConfigAnswer { return bind("/a") }
	a, err := e.check("alice", rev)
	if err != nil {
		t.Fatal(err)
	}
	e.answer = func(ConfigPlan) ConfigAnswer { return bind("/b") }
	b, err := e.check("alice", rev)
	if err != nil {
		t.Fatal(err)
	}
	if a.ModelHash == b.ModelHash || a.Warnings[0].Value == b.Warnings[0].Value {
		t.Error("a changed target changes neither the model nor the warning")
	}
}

func TestSecretsNeverShown(t *testing.T) {
	const marker = "sup3r-secret-value"
	model := service(`"post_start":[{"command":["true"],"environment":{"TOKEN":"` + marker + `"}}],` +
		`"logging":{"driver":"syslog","options":{"token":"` + marker + `"}},"environment":{"P":"` + marker + `"}`)
	model = strings.TrimSuffix(model, "}") + `,"volumes":{"v":{"name":"v","driver_opts":` +
		`{"type":"cifs","device":"//host/share","o":"username=a,password=` + marker + `"}}}}`
	e, rev := checkEnv(t, model)
	ev := &AuditEvent{}
	got, err := e.s.Check(t.Context(), "alice", [32]byte{}, "web",
		CheckRequest{Source: SourceFile, Revision: rev}, ev)
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]any{"answer": got, "audit": ev} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), marker) {
			t.Errorf("%s holds a secret: %s", name, data)
		}
	}
	if strings.Contains(e.log.String(), marker) {
		t.Error("log holds a secret")
	}
}

func TestNewFolders(t *testing.T) {
	e, rev := checkEnv(t, service(`"user":"999","volumes":[{"type":"bind","source":"/home/alice/data/db","target":"/d"}]`))
	got, err := e.check("alice", rev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Plan.Folders, []string{"/home/alice/data/db"}) || got.Binds[0].Exists ||
		!slices.Contains(warningCodes(got), WarnBindOwnerManual) {
		t.Errorf("result = %+v", got)
	}
}

func TestDraft(t *testing.T) {
	const file = "/home/alice/compose/web/compose.yaml"
	for _, c := range []struct {
		name    string
		prepare func(e *env)
		model   string
		reason  string
	}{
		{"writable by others", func(e *env) {
			if err := os.Chmod(e.real(file), 0o666); err != nil {
				t.Fatal(err)
			}
		}, service(""), DraftOthersWritable},
		{"a container can write the folder", func(e *env) {
			e.all = []dockeredit.ContainerSummary{{ID: testContainerID, Names: []string{"/other"},
				Mounts: []dockeredit.SummaryMount{{Type: "bind", Source: path.Dir(file), RW: true}}}}
		}, service(""), DraftContainerWrites},
		{"a volume with a device", func(e *env) {
			e.all = []dockeredit.ContainerSummary{{ID: testContainerID, Names: []string{"/other"},
				Mounts: []dockeredit.SummaryMount{{Type: "volume", Name: "v", Source: "/var/lib/docker/v", RW: true}}}}
			e.volumes = map[string]string{"v": `{"Name":"v","Driver":"local","Options":{"o":"bind","device":"/home/alice"}}`}
		}, service(""), DraftContainerWrites},
		{"the stack binds its folder", func(*env) {}, bindService("/home/alice/compose"), DraftBindProject},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, rev := checkEnv(t, c.model)
			c.prepare(e)
			got, err := e.check("alice", rev)
			if err != nil {
				t.Fatal(err)
			}
			if got.Draft == nil || !slices.Contains(got.Draft.Reasons, c.reason) ||
				!slices.Contains(got.NeedsAck, AckForeignDraft) {
				t.Errorf("draft = %+v", got.Draft)
			}
		})
	}
}

func TestTakeover(t *testing.T) {
	e, rev := checkEnv(t, service(`"environment":{"A":"x"}`))
	labels := map[string]string{labelProject: "web", labelService: "app", labelWorkingDir: "/srv/other"}
	e.containers = []dockeredit.StackContainer{{ID: testContainerID, Labels: labels}}
	e.inspects = map[string]string{testContainerID: `{"Name":"/web_app_1","Config":{"Image":"nginx:1",` +
		`"Env":["SECRET=hidden-env"],"Labels":{"l":"hidden-label"}},"Mounts":[{"Type":"volume","Name":"old",` +
		`"Destination":"/d"}],"HostConfig":{"PortBindings":{"80/tcp":[{"HostPort":"8080"}]}}}`}
	got, err := e.check("alice", rev)
	if err != nil {
		t.Fatal(err)
	}
	if got.Takeover == nil || !slices.Contains(got.NeedsAck, AckTakeover) ||
		!slices.Equal(got.Takeover.OriginDirs, []string{"/srv/other"}) {
		t.Fatalf("takeover = %+v, needsAck %v", got.Takeover, got.NeedsAck)
	}
	s := got.Takeover.Services[0]
	if s.Service != "app" || s.Old.Image != "nginx:1" || s.New.Image != "nginx" || s.NewName != "web-app-1" ||
		!slices.Equal(s.Old.Ports, []string{"8080:80/tcp"}) {
		t.Errorf("service = %+v", s)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "hidden-") {
		t.Errorf("answer holds env or labels: %s", data)
	}
}

func TestContainerNameInUse(t *testing.T) {
	e, rev := checkEnv(t, service(`"container_name":"db"`))
	e.all = []dockeredit.ContainerSummary{{ID: testContainerID, Names: []string{"/db"}}}
	_, err := e.check("alice", rev)
	if got := findingCodes(t, err); !slices.Equal(got, []string{FindContainerName}) {
		t.Errorf("findings = %v", got)
	}
}

func TestVersionBelow(t *testing.T) {
	for _, c := range []struct {
		have, want string
		below      bool
	}{
		{"2.30.2", "2.33.0", true}, {"2.33.0", "2.33.0", false}, {"5.7.0", "5.8.0", true},
		{"5.8.0-rc.1", "5.8.0", true}, {"5.8.0~rc1", "5.8.0", true}, {"5.8.0", "5.8.0", false},
		{"v5.8.0-desktop.1", "5.8.0", true}, {"5.8.1", "5.8.0", false}, {"", "5.8.0", true},
	} {
		if got := VersionBelow(c.have, c.want); got != c.below {
			t.Errorf("VersionBelow(%q, %q) = %t", c.have, c.want, got)
		}
	}
}

func TestDecodeCheck(t *testing.T) {
	rev := strings.Repeat("a", 43)
	for _, c := range []struct {
		body string
		ok   bool
	}{
		{`{"source":"file","revision":"` + rev + `"}`, true},
		{`{"source":"file","revision":"` + rev + `","profiles":["a"],"pull":"always","waitSeconds":600}`, true},
		{`{"source":"deployed"}`, true},
		{`{"source":"deployed","revision":"` + rev + `"}`, false},
		{`{"source":"file"}`, false},
		{`{"source":"other"}`, false},
		{`{"source":"deployed","pull":"never"}`, false},
		{`{"source":"deployed","waitSeconds":9}`, false},
		{`{"source":"deployed","waitSeconds":601}`, false},
		{`{"source":"file","revision":"` + rev + `","profiles":["a","a"]}`, false},
		{`{"source":"file","revision":"` + rev + `","profiles":["-a"]}`, false},
		{`{"source":"deployed","extra":1}`, false},
		{`{"source":"deployed"}{}`, false},
		{`{"source":"deployed","pull":"` + strings.Repeat("a", MaxCheckBody) + `"}`, false},
	} {
		if _, err := DecodeCheck(strings.NewReader(c.body)); (err == nil) != c.ok {
			t.Errorf("DecodeCheck(%.80s) = %v", c.body, err)
		}
	}
}

// TestConfigUnitArgs is the golden test of the config unit (SC-T-5): no
// fchown, no sockets, /home read-only.
func TestConfigUnitArgs(t *testing.T) {
	want := strings.NewReplacer("dockpit-stackfile", "dockpit-stackconfig", "MemoryMax=128M", "MemoryMax=512M",
		"RuntimeMaxSec=10", "RuntimeMaxSec=30", "stackfile-worker", "stackconfig-worker").Replace(goldenRead)
	u := newConfigUnit(unitrun.DefaultHelperSocket, unitrun.DefaultDockerSocket)
	args, err := u.args("alice", "/home/alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(strings.Join(args, "\n"), "-p\n", "-p "); got != want {
		t.Errorf("args =\n%s\nwant\n%s", got, want)
	}
	for _, c := range [][2]string{{"root", "/home/alice"}, {"a%h", "/home/alice"}, {"alice", "/root"}} {
		if _, err := u.args(c[0], c[1]); err == nil {
			t.Errorf("args(%q, %q) accepted", c[0], c[1])
		}
	}
}

func FuzzVolumeOptions(f *testing.F) {
	f.Add("none", "bind", "/srv")
	f.Add("overlay", "lowerdir=/a:/b,upperdir=/c", "overlay")
	f.Add("ext4", "", "/dev/sda1")
	f.Fuzz(func(t *testing.T, typ, o, device string) {
		rule := volumeOptions(map[string]string{"type": typ, "o": o, "device": device})
		for _, p := range append([]string{rule.bind, rule.device}, rule.paths...) {
			if p != "" && !path.IsAbs(p) {
				t.Errorf("relative path %q from %q %q %q", p, typ, o, device)
			}
		}
	})
}

func FuzzDecodeModel(f *testing.F) {
	f.Add([]byte(service(`"volumes":[{"type":"bind","source":"/a"}]`)))
	f.Add([]byte(`{"services":{"a":null},"volumes":{"v":{}}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		m, err := decodeModel(raw)
		if err != nil {
			return
		}
		var found findings
		m.rejections(&found, "5.8.0")
		w := &warningList{}
		m.serviceWarnings(w, nil, nil)
		m.strip("web")
		if _, err := m.encode(); err != nil {
			t.Errorf("model does not encode: %v", err)
		}
		if len(found.list) > MaxFindings {
			t.Error(fmt.Sprint(len(found.list)))
		}
	})
}

// A killed run leaves a temporary file; the next save removes it and nothing
// else.
func TestSaveRemovesTemp(t *testing.T) {
	e := newEnv(t)
	rev := e.project("web", "services: {}\n")
	const dir = "/home/alice/compose/web/"
	e.file(dir+tempName+"0123456789abcdef", "old", 0o600)
	e.file(dir+tempName+"keep", "mine", 0o600)
	if _, err := e.save("alice", "web", "services:\n  a:\n    image: x\n", rev); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.real(dir + tempName + "0123456789abcdef")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary file left: %v", err)
	}
	if e.read(dir+tempName+"keep") != "mine" {
		t.Error("another file is gone")
	}
}

func TestGetRate(t *testing.T) {
	e := newEnv(t)
	e.project("web", "services: {}\n")
	for range getRate {
		if _, err := e.get("alice", "web"); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.get("alice", "web")
	wantCode(t, err, CodeRateLimited)
}

// The home of the owner moved away from the folder (E-10).
func TestHomeMoved(t *testing.T) {
	e := newEnv(t)
	rev := e.project("web", "services: {}\n")
	e.s.lookup = func(string) (uint32, string, error) { return 1000, "/home/elsewhere", nil }
	got, err := e.get("alice", "web")
	if err != nil || got.Writable || got.ReadonlyReason != ReadonlyAccount {
		t.Errorf("get = %+v, %v", got, err)
	}
	_, err = e.save("alice", "web", "services: {}\n# x\n", rev)
	wantCode(t, err, CodeFileReadonly, ReadonlyAccount)
}

// A file that changed its owner is checked and needs the draft dialog; a
// newer check replaces the confirmation, dropping the grant ends it.
func TestOwnerChangedAndNonce(t *testing.T) {
	e, rev := checkEnv(t, service(""))
	e.owners["/home/alice/compose/web/compose.yaml"] = 1001
	got, err := e.check("alice", rev)
	if err != nil {
		t.Fatal(err)
	}
	if got.Draft == nil || !slices.Contains(got.Draft.Reasons, DraftOwnerChanged) {
		t.Errorf("draft = %+v", got.Draft)
	}
	second, err := e.check("alice", rev)
	if err != nil || second.ConfirmNonce == got.ConfirmNonce {
		t.Errorf("second check = %q, %v", second.ConfirmNonce, err)
	}
	// The older confirmation is gone, so the limit per user is never reached.
	for range 4 {
		if _, err := e.check("alice", rev); err != nil {
			t.Fatal(err)
		}
	}
	e.s.DropGrant(sha256.Sum256([]byte("grant")))
}

// A truncated warning list would hide what has to be acknowledged (B2-1).
func TestTooManyWarnings(t *testing.T) {
	var caps []string
	for i := range MaxWarnings + 1 {
		caps = append(caps, fmt.Sprintf(`"C%d"`, i))
	}
	model := `{"name":"web","services":{"a":{"image":"nginx","cap_add":[` + strings.Join(caps, ",") +
		`]},"b":{"image":"nginx","privileged":true}}}`
	e, rev := checkEnv(t, model)
	_, err := e.check("alice", rev)
	if got := findingCodes(t, err); !slices.Equal(got, []string{FindModelLimit}) {
		t.Errorf("findings = %v", got)
	}
}

// A container that can replace a link on the way to an input chooses what is
// read (B2-2).
func TestLinkToInput(t *testing.T) {
	const dir = "/home/alice/compose/web"
	setup := func(t *testing.T, model string) (*env, string) {
		e, rev := checkEnv(t, model)
		e.file("/home/alice/real/app.env", "A=1\n", 0o600)
		e.mkdir("/home/alice/links")
		if err := os.Symlink("../real/app.env", e.real("/home/alice/links/app.env")); err != nil {
			t.Fatal(err)
		}
		e.answer = func(ConfigPlan) ConfigAnswer {
			return ConfigAnswer{Code: ConfigOK, Model: json.RawMessage(model), Inputs: []InputFile{
				{Path: "/home/alice/links/app.env", SHA256: strings.Repeat("a", 64)}}}
		}
		return e, rev
	}
	t.Run("another container", func(t *testing.T) {
		e, rev := setup(t, service(""))
		e.all = []dockeredit.ContainerSummary{{ID: testContainerID, Names: []string{"/other"},
			Mounts: []dockeredit.SummaryMount{{Type: "bind", Source: "/home/alice/links", RW: true}}}}
		got, err := e.check("alice", rev)
		if err != nil {
			t.Fatal(err)
		}
		if got.Draft == nil || !slices.Contains(got.Draft.Reasons, DraftContainerWrites) {
			t.Errorf("%s: draft = %+v", dir, got.Draft)
		}
	})
	t.Run("the stack itself", func(t *testing.T) {
		e, rev := setup(t, bindService("/home/alice/links"))
		got, err := e.check("alice", rev)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(warningCodes(got), WarnBindProject) || got.Draft == nil ||
			!slices.Contains(got.Draft.Reasons, DraftBindProject) {
			t.Errorf("warnings %v, draft %+v", warningCodes(got), got.Draft)
		}
	})
}

func TestVolumeMountLabels(t *testing.T) {
	e, rev := checkEnv(t, service(`"volumes":[{"type":"volume","source":"v","target":"/d",`+
		`"volume":{"labels":{"com.docker.compose.project":"other"}}}]`))
	_, err := e.check("alice", rev)
	if got := findingCodes(t, err); !slices.Equal(got, []string{FindLabelReserved}) {
		t.Errorf("findings = %v", got)
	}
}

// The values are masked before the output is cut, also a value at the end of a
// full capture (B2-4).
func TestMaskCutOutput(t *testing.T) {
	vars := map[string]string{"A": "secretvalue", "L": strings.Repeat("x", maxValue)}
	// Masking the long values moves the end of the capture to the front.
	raw := strings.Repeat(vars["L"], 15)
	raw += strings.Repeat("y", MaxRawOutput-len(raw)-5) + "secre"
	got := maskValues([]byte(raw), vars)
	if len(got) > MaxComposeOutput || strings.Contains(got, "secre") || strings.Contains(got, "xxxxxx") {
		t.Errorf("maskValues leaves %d bytes: %.40q", len(got), got)
	}
	long := strings.Repeat("z", MaxComposeOutput-4) + "secretvalue"
	if got := maskValues([]byte(long), vars); strings.Contains(got, "secr") {
		t.Errorf("value cut before masking: %q", got[len(got)-20:])
	}
}

// A model without a service is refused; the findings name the profiles to
// choose from.
func TestCheckNoService(t *testing.T) {
	for _, c := range []struct {
		name     string
		profiles []string
		want     []Finding
	}{
		{"all behind profiles", []string{"db", "debug"},
			[]Finding{{Code: FindNoService, Name: "db"}, {Code: FindNoService, Name: "debug"}}},
		{"no profile at all", nil, []Finding{{Code: FindNoService}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, rev := checkEnv(t, `{"name":"web","services":{}}`)
			e.answer = func(ConfigPlan) ConfigAnswer {
				return ConfigAnswer{Code: ConfigOK, Model: json.RawMessage(`{"name":"web","services":{}}`),
					Profiles: c.profiles}
			}
			_, err := e.check("alice", rev)
			got, ok := errors.AsType[*Error](err)
			if !ok || got.Code != CodeInvalid || !slices.Equal(got.Findings, c.want) {
				t.Errorf("check = %v (%+v), want compose_invalid %+v", err, got, c.want)
			}
		})
	}
}
