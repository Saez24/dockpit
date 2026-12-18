package api

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/secretfolder"
)

// Real answers of the helper, the interrupted entries included, pass the
// projection of dockpitd. internal/secretfolder keeps the file up to date.
func TestFolderContract(t *testing.T) {
	data, err := os.ReadFile("../secretfolder/testdata/dockpitd_contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Preview secretfolder.PreviewResult `json:"preview"`
		Apply   secretfolder.ApplyResult   `json:"apply"`
		Failed  struct {
			RolledBack   *bool    `json:"rolledBack"`
			Create       bool     `json:"create"`
			Fix          string   `json:"fix"`
			UndoCommands []string `json:"undoCommands"`
		} `json:"failed"`
		List   secretfolder.ListResult    `json:"list"`
		Manual secretfolder.PreviewResult `json:"manual"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	req := secretfolder.PreviewRequest{Path: "compose/secrets", Fix: secretfolder.FixStrict}
	if err := checkFolderPreview(&c.Preview, "alice", &req); err != nil {
		t.Errorf("preview: %v", err)
	}
	manual := secretfolder.PreviewRequest{Path: "compose/secrets", Fix: secretfolder.FixNone}
	if err := checkFolderPreview(&c.Manual, "alice", &manual); err != nil {
		t.Errorf("manual commands: %v", err)
	}
	blocked, out, _ := publicFolderError(&helperapi.FolderFailure{
		Status: http.StatusUnprocessableEntity, Code: secretfolder.CodeBlocked, Findings: c.Manual.Findings,
	}, "alice", "compose/secrets")
	if blocked != http.StatusUnprocessableEntity || len(out.Findings) != len(c.Manual.Findings) {
		t.Errorf("blocked = %d %+v", blocked, out)
	}
	if err := checkFolderApply(&c.Apply, "alice", "compose/secrets"); err != nil {
		t.Errorf("apply: %v", err)
	}
	if len(c.List.Interrupted) != 1 || len(c.List.Interrupted[0].Changes) != 3 {
		t.Fatalf("interrupted = %+v", c.List.Interrupted)
	}
	if err := checkFolderList(&c.List, "alice"); err != nil {
		t.Errorf("list: %v", err)
	}
	status, body, dropped := publicFolderError(&helperapi.FolderFailure{
		Status: http.StatusInternalServerError, Code: secretfolder.CodeApplyFailed, RolledBack: c.Failed.RolledBack,
		Create: &c.Failed.Create, Fix: c.Failed.Fix, UndoCommands: c.Failed.UndoCommands,
	}, "alice", "compose/secrets")
	if status != http.StatusInternalServerError || dropped || len(body.UndoCommands) != 2 {
		t.Errorf("failed = %d %+v, dropped %v", status, body, dropped)
	}
}

// A failed apply exactly as the helper writes it, through the real client and
// the public route. internal/helperapi keeps the files up to date.
func TestFolderApplyFailedContract(t *testing.T) {
	e := newStackEnv(t)
	for name, want := range map[string]string{
		"undo": `{"error":"secret_folder_apply_failed","rolledBack":false,"create":true,"fix":"strict",` +
			`"undoCommands":["chmod 0664 -- '/home/alex/compose/secrets/a'","rmdir -- '/home/alex/compose/secrets'"]}`,
		"no_commands": `{"error":"secret_folder_apply_failed","rolledBack":false,"create":false,"fix":"minimal","undoCommands":[]}`,
		"rolled_back": `{"error":"secret_folder_apply_failed","rolledBack":true,"create":false,"fix":"none"}`,
	} {
		body, err := os.ReadFile("../helperapi/testdata/folder_apply_failed_" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		e.fake.set("POST "+folderHlp+"/apply", stackRaw(http.StatusInternalServerError, "application/json", string(body)))
		w := e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusInternalServerError || got != want {
			t.Errorf("%s = %d %s, want %s", name, w.Code, got, want)
		}
	}
}
