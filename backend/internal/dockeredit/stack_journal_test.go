package dockeredit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func validStackJournal() *StackJournal {
	return &StackJournal{
		Version: journalVersionStack, Kind: KindStack, JobID: strings.Repeat("A", 22), User: "anna", Stack: testStackName,
		Revision: stackRevision([]byte(testStackYAML)), PlanHash: strings.Repeat("c", 64), Phase: StackPhaseServices,
		StartedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC), DirDev: 1, DirIno: 2,
		NetworksCreated: []StackJournalNetwork{{Name: "media_default", ID: strings.Repeat("d", 64)}},
		VolumesCreated:  []string{"media_data"},
		Services: []StackJournalService{{
			Service: "app", Action: StackActionReplace, Phase: PhaseOldStopped, Intent: intentRename,
			OldID: jfID, OldName: "media-app-1", BackupName: "media-app-1-dockpit-bak-0123abcd",
			OldRestartPolicy: DockerRestartPolicy{Name: "unless-stopped"}, StopTimeout: 10,
			ImageID: jfImg, ConfigHash: strings.Repeat("e", 64), ContainerName: "media-app-1", Image: "alpine:3.20",
		}},
	}
}

func TestParseStackJournal(t *testing.T) {
	data, err := json.Marshal(validStackJournal())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseStackJournal(data); err != nil {
		t.Fatalf("ParseStackJournal(valid) = %v", err)
	}
	for _, tt := range []struct {
		name string
		edit func(r *StackJournal)
	}{
		{"version 1", func(r *StackJournal) { r.Version = 1 }},
		{"no kind", func(r *StackJournal) { r.Kind = "" }},
		{"create kind", func(r *StackJournal) { r.Kind = KindCreate }},
		{"stack name", func(r *StackJournal) { r.Stack = "../x" }},
		{"phase", func(r *StackJournal) { r.Phase = "interrupted" }},
		{"outcome", func(r *StackJournal) { r.Outcome = OutcomeApplied }},
		{"code", func(r *StackJournal) { r.Code = "docker says no" }},
		{"no dir identity", func(r *StackJournal) { r.DirIno = 0 }},
		{"network short id", func(r *StackJournal) { r.NetworksCreated[0].ID = "abc" }},
		{"network name", func(r *StackJournal) { r.NetworksCreated[0].Name = "bad name" }},
		{"no services", func(r *StackJournal) { r.Services = nil }},
		{"backup name", func(r *StackJournal) { r.Services[0].BackupName = "other-dockpit-bak-0123abcd" }},
		{"new equals old", func(r *StackJournal) { r.Services[0].NewID = jfID }},
		{"create with old id", func(r *StackJournal) { r.Services[0].Action = StackActionCreate }},
		{"duplicate service", func(r *StackJournal) { r.Services = append(r.Services, r.Services[0]) }},
		{"image id", func(r *StackJournal) { r.Services[0].ImageID = "latest" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := validStackJournal()
			tt.edit(r)
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ParseStackJournal(data); err == nil {
				t.Error("invalid stack journal accepted")
			}
		})
	}
	if _, err := ParseStackJournal([]byte(`{"version":3,"kind":"stack","env":"SECRET"}`)); err == nil {
		t.Error("unknown field accepted")
	}
}

// ST-T-34: a v3 journal under a foreign name, with another jobId or
// without kind blocks every job (busy).
func TestStackJournalFileNames(t *testing.T) {
	for _, tt := range []struct {
		name string
		file func(r *StackJournal) string
		edit func(r *StackJournal)
	}{
		{"v3 under an edit name", func(*StackJournal) string { return jfID + ".json" }, nil},
		{"v3 under a create name", func(r *StackJournal) string { return "create-" + r.JobID + ".json" }, nil},
		{"jobId differs from file", func(*StackJournal) string { return "stack-" + strings.Repeat("B", 22) + ".json" }, nil},
		{"v3 without kind", func(r *StackJournal) string { return "stack-" + r.JobID + ".json" }, func(r *StackJournal) { r.Kind = "" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newStackService(t)
			r := validStackJournal()
			if tt.edit != nil {
				tt.edit(r)
			}
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			writeStackFixture(t, filepath.Join(s.StateDir, journalDirName, tt.file(r)), string(data))
			if _, _, err := s.store().allJournals(); err == nil {
				t.Fatal("journal read accepted the entry")
			}
			s.recoverAll(t.Context())
			if !s.stateBroken() {
				t.Error("state not broken: new jobs would start")
			}
		})
	}
	// A valid v3 journal is read and locks its containers.
	s, _ := newStackService(t)
	r := validStackJournal()
	if err := s.store().putStackJournal(r); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(s.StateDir, journalDirName, "stack-"+r.JobID+".json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stack journal mode = %v, %v", fi, err)
	}
	_, stacks, err := s.store().allJournals()
	if err != nil || len(stacks) != 1 || stacks[0].JobID != r.JobID {
		t.Fatalf("allJournals = %v, %v", stacks, err)
	}
	s.setAllJournals(nil, stacks, nil)
	if !s.Locked(jfID) || s.stateBroken() {
		t.Error("stack journal does not lock its container")
	}
}

func validStackUpdateJournal() *StackJournal {
	r := validStackJournal()
	r.Version, r.Kind = journalVersionStackUpdate, KindStackUpdate
	r.NetworksCreated, r.VolumesCreated = nil, nil
	r.Services[0].Image, r.Services[0].ImageID = updRef, updImgNew
	r.Tags = []StackJournalTag{{Ref: updRef, OldID: jfImg, NewID: updImgNew, Intent: intentRetag, TagWriteAttempted: true}}
	return r
}

// Container-update spec §9: version 5 is the stack update journal, and only it.
func TestParseStackUpdateJournal(t *testing.T) {
	parse := func(r *StackJournal) error {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ParseStackJournal(data)
		return err
	}
	if err := parse(validStackUpdateJournal()); err != nil {
		t.Fatalf("valid v5 journal: %v", err)
	}
	for name, edit := range map[string]func(r *StackJournal){
		"version 3":               func(r *StackJournal) { r.Version = journalVersionStack },
		"stack kind":              func(r *StackJournal) { r.Kind = KindStack },
		"v3 with tags":            func(r *StackJournal) { r.Version, r.Kind = journalVersionStack, KindStack },
		"no tags":                 func(r *StackJournal) { r.Tags = nil },
		"too many tags":           func(r *StackJournal) { r.Tags = slices.Repeat(r.Tags, maxStackJobTags+1) },
		"duplicate ref":           func(r *StackJournal) { r.Tags = slices.Repeat(r.Tags, 2) },
		"short ref":               func(r *StackJournal) { r.Tags[0].Ref = "jellyfin/jellyfin:10.10" },
		"old id":                  func(r *StackJournal) { r.Tags[0].OldID = "latest" },
		"new id":                  func(r *StackJournal) { r.Tags[0].NewID = "" },
		"tag intent":              func(r *StackJournal) { r.Tags[0].Intent = intentStop },
		"attempted without":       func(r *StackJournal) { r.Tags[0].Intent = "" },
		"attempted when prepared": func(r *StackJournal) { r.Phase = PhasePrepared },
		"network":                 func(r *StackJournal) { r.NetworksCreated = validStackJournal().NetworksCreated },
		"external network":        func(r *StackJournal) { r.NetworksCreated = []StackJournalNetwork{{Name: "proxy", External: true}} },
		"volume":                  func(r *StackJournal) { r.VolumesCreated = []string{"media_data"} },
		"create action": func(r *StackJournal) {
			r.Services[0].Action, r.Services[0].OldID, r.Services[0].OldName, r.Services[0].BackupName = StackActionCreate, "", "", ""
		},
		"image without tag move": func(r *StackJournal) { r.Services[0].ImageID = updImgOther },
	} {
		r := validStackUpdateJournal()
		edit(r)
		if parse(r) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func FuzzParseStackJournal(f *testing.F) {
	data, err := json.Marshal(validStackJournal())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(data)
	update, err := json.Marshal(validStackUpdateJournal())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(update)
	f.Add([]byte(`{"version":3,"kind":"stack"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := ParseStackJournal(data)
		if err != nil {
			return
		}
		if r.fileName() == "" || !reStackJournalFile.MatchString(r.fileName()) || r.validate() != nil {
			t.Errorf("accepted journal without a valid identity: %+v", r)
		}
	})
}
