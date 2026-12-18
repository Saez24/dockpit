package api

import (
	"encoding/json"
	"net/http"
	"os"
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
		List secretfolder.ListResult `json:"list"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	req := secretfolder.PreviewRequest{Path: "compose/secrets", Fix: secretfolder.FixStrict}
	if err := checkFolderPreview(&c.Preview, "alice", &req); err != nil {
		t.Errorf("preview: %v", err)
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
