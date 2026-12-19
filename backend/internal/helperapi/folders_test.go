package helperapi

import (
	"bytes"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/secretfolder"
)

const folderRoute = "/v1/docker/stack-folders"

func newFolderServer(t *testing.T, policy *dockeredit.Policy) (*Server, *[]secretfolder.AuditEvent) {
	t.Helper()
	events := &[]secretfolder.AuditEvent{}
	admin := func(name string) bool { return name == "alex" }
	// Without socket paths changes are unavailable on every host.
	folders := secretfolder.New(secretfolder.Config{StateDir: t.TempDir() + "/absent", Policy: policy, IsAdmin: admin,
		Lookup: func(string) (uint32, string, error) { return 0, "", errors.New("unknown") }})
	folders.Start()
	return &Server{ClientUID: 1000, ElevateAuthorize: admin, Folders: folders,
		FolderAudit: func(e secretfolder.AuditEvent) { *events = append(*events, e) }}, events
}

// The folder routes: elevation from the grant only, strict bodies, fixed
// codes and one audit event per request (spec §5, §10, §11).
func TestFolderRoutes(t *testing.T) {
	s, events := newFolderServer(t, &dockeredit.Policy{AllowUISecretRoots: true})
	h := s.Handler()
	token, ok := s.elevations.issue("alex", time.Now())
	if !ok {
		t.Fatal("no grant")
	}
	id := "0123456789abcdef"
	confirm := `{"confirmNonce":"ABCDEFGHIJKLMNOPQRSTUV","confirmName":"a"}`
	for _, c := range []struct {
		name, method, path, token, body string
		status                          int
		code, op                        string
	}{
		{"list without grant", "GET", folderRoute, "", "", 403, "elevation_required", "denied"},
		{"preview without grant", "POST", folderRoute + "/preview", "", `{"path":"a"}`, 403, "elevation_required", "denied"},
		{"revoke without grant", "POST", folderRoute + "/" + id + "/revoke", "", confirm, 403, "elevation_required", "denied"},
		{"user in body", "POST", folderRoute + "/preview", token, `{"path":"a","user":"bob"}`, 400, "invalid_input", "preview"},
		{"absolute path", "POST", folderRoute + "/preview", token, `{"path":"/home/bob"}`, 400, "invalid_input", "preview"},
		{"large body", "POST", folderRoute + "/preview", token, `{"path":"` + strings.Repeat("a", 2000) + `"}`, 400, "invalid_input", "preview"},
		{"default fix", "POST", folderRoute + "/preview", token, `{"path":"a"}`, 503, "secret_folders_unavailable", "preview"},
		{"create", "POST", folderRoute + "/preview", token, `{"path":"a","fix":"none","create":true}`, 503, "secret_folders_unavailable", "preview"},
		{"account", "POST", folderRoute + "/preview", token, `{"path":"a/b","fix":"none"}`, 403, "secret_folder_account", "preview"},
		{"apply nonce", "POST", folderRoute + "/apply", token, confirm, 409, "conflict", "apply"},
		{"apply extra field", "POST", folderRoute + "/apply", token, `{"confirmNonce":"ABCDEFGHIJKLMNOPQRSTUV","confirmName":"a","path":"a"}`, 400, "invalid_input", "apply"},
		{"revoke preview body", "POST", folderRoute + "/" + id + "/revoke/preview", token, `{}`, 400, "invalid_input", "revoke_preview"},
		{"unknown id", "POST", folderRoute + "/" + id + "/revoke/preview", token, "", 404, "secret_folder_not_found", "revoke_preview"},
		{"bad id", "POST", folderRoute + "/x/revoke/preview", token, "", 404, "secret_folder_not_found", "revoke_preview"},
		{"revoke nonce", "POST", folderRoute + "/" + id + "/revoke", token, confirm, 409, "conflict", "revoke"},
	} {
		t.Run(c.name, func(t *testing.T) {
			*events = nil
			w := stackRouteRequest(t, h, 1000, c.method, c.path, c.token, c.body)
			if w.Code != c.status || !strings.Contains(w.Body.String(), `"error":"`+c.code+`"`) ||
				w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s = %d %s, want %d %s", c.method, c.path, w.Code, w.Body, c.status, c.code)
			}
			if len(*events) != 1 || (*events)[0].Operation != c.op {
				t.Fatalf("audit = %+v, want one %s", *events, c.op)
			}
			// SF-T-18: who, which request and with what outcome.
			user := ""
			if c.token != "" {
				user = "alex"
			}
			outcome := "denied"
			if f, ok := folderFailures[c.code]; ok {
				outcome = f.outcome
			}
			if ev := (*events)[0]; ev.User != user || ev.Outcome != outcome || ev.RequestID == "" {
				t.Errorf("audit = %+v, want user %q, outcome %s and a request ID", ev, user, outcome)
			}
		})
	}
	if w := stackRouteRequest(t, h, 999, "GET", folderRoute, token, ""); w.Code != http.StatusForbidden {
		t.Errorf("foreign peer = %d", w.Code)
	}
}

// SF-T-26: polling the list never extends the elevation; dropping the grant
// ends it.
func TestFolderListDoesNotExtend(t *testing.T) {
	s, events := newFolderServer(t, &dockeredit.Policy{})
	h := s.Handler()
	issued := time.Now().Add(-elevationIdle + time.Minute)
	token, _ := s.elevations.issue("alex", issued)
	before := s.elevations.grants
	var expires []time.Time
	for _, g := range before {
		expires = append(expires, g.expires)
	}
	w := stackRouteRequest(t, h, 1000, "GET", folderRoute, token, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) || len(*events) != 0 {
		t.Errorf("list = %d %s, audit %v", w.Code, w.Body, *events)
	}
	var after []time.Time
	for _, g := range s.elevations.grants {
		after = append(after, g.expires)
	}
	if !slices.Equal(expires, after) {
		t.Errorf("grant extended: %v -> %v", expires, after)
	}
}

func TestImportReleaseInactiveAudit(t *testing.T) {
	s, events := newFolderServer(t, &dockeredit.Policy{})
	s.auditReleasesInactive(&dockeredit.AuditEvent{User: "alex", RequestID: "r", ReleasesInactive: []dockeredit.InactiveRelease{
		{ID: "0123456789abcdef", Owner: "alex", OwnerUID: 1000, Reason: "switch_off"}}})
	want := secretfolder.AuditEvent{Operation: "release_inactive", Outcome: "inactive", User: "alex", RequestID: "r",
		ID: "0123456789abcdef", Owner: "alex", OwnerUID: 1000, Reason: "switch_off"}
	if len(*events) != 1 || (*events)[0].Operation != want.Operation || (*events)[0].Reason != want.Reason ||
		(*events)[0].OwnerUID != want.OwnerUID {
		t.Errorf("events = %+v", *events)
	}
}

func TestFolderTimeout(t *testing.T) {
	if got := folderTimeout(folderPath + "/apply"); got != FolderApplyTimeout || got <= 45*time.Second || got >= ServerWriteTimeout {
		t.Errorf("apply timeout = %v", got)
	}
	if got := folderTimeout(folderPath + "/preview"); got != StackClientTimeout {
		t.Errorf("preview timeout = %v", got)
	}
}

// The apply failure fields reach the body of the helper only for that code.
func TestFolderApplyFailedBody(t *testing.T) {
	rolledBack := false
	w := httptest.NewRecorder()
	folderError(w, &secretfolder.AuditEvent{}, &secretfolder.Error{Code: secretfolder.CodeApplyFailed,
		RolledBack: &rolledBack, Fix: secretfolder.FixStrict, UndoCommands: []string{"rmdir -- '/home/alex/a'"}})
	want := `{"error":"secret_folder_apply_failed","rolledBack":false,"create":false,"fix":"strict","undoCommands":["rmdir -- '/home/alex/a'"]}`
	if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusInternalServerError || got != want {
		t.Errorf("body = %d %s, want %s", w.Code, got, want)
	}
}

// §11: a refused request names the user of the grant, if it has one.
func TestFolderDeniedAuditUser(t *testing.T) {
	s, events := newFolderServer(t, &dockeredit.Policy{AllowUISecretRoots: true})
	h := s.Handler()
	// The grant is older than the loss of the admin group.
	token, _ := s.elevations.issue("bob", time.Now())
	for method, path := range map[string]string{"GET": folderRoute, "POST": folderRoute + "/preview"} {
		*events = nil
		w := stackRouteRequest(t, h, 1000, method, path, token, `{"path":"a"}`)
		if w.Code != http.StatusForbidden || len(*events) != 1 || (*events)[0].Operation != secretfolder.OpDenied ||
			(*events)[0].User != "bob" || (*events)[0].Outcome != "denied" {
			t.Errorf("%s %s = %d, audit %+v", method, path, w.Code, *events)
		}
	}
}

var update = flag.Bool("update", false, "rewrite testdata/folder_apply_failed_*.json")

// The bodies of a failed apply as folderError serialises them, omitempty
// included. internal/api runs these files through the client and the
// projection of dockpitd; this test keeps them up to date.
func TestFolderApplyFailedContract(t *testing.T) {
	no, yes := false, true
	for name, e := range map[string]*secretfolder.Error{
		"undo": {RolledBack: &no, Create: true, Fix: secretfolder.FixStrict, UndoCommands: []string{
			"chmod 0664 -- '/home/alex/compose/secrets/a'", "rmdir -- '/home/alex/compose/secrets'"}},
		// Without any command the helper omits the empty list.
		"no_commands": {RolledBack: &no, Fix: secretfolder.FixMinimal, UndoCommands: []string{}},
		"rolled_back": {RolledBack: &yes, Fix: secretfolder.FixNone},
	} {
		t.Run(name, func(t *testing.T) {
			e.Code = secretfolder.CodeApplyFailed
			w := httptest.NewRecorder()
			folderError(w, &secretfolder.AuditEvent{}, e)
			file := "testdata/folder_apply_failed_" + name + ".json"
			if *update {
				if err := errors.Join(os.MkdirAll("testdata", 0o755), os.WriteFile(file, w.Body.Bytes(), 0o644)); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(file)
			if err != nil || w.Code != http.StatusInternalServerError || !bytes.Equal(w.Body.Bytes(), want) {
				t.Errorf("body = %d %s, want %s (%v; go test -run Contract -update)", w.Code, w.Body, want, err)
			}
		})
	}
}
