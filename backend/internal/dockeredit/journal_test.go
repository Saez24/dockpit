package dockeredit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func validRecord() *JournalRecord {
	return &JournalRecord{
		Version: journalVersion, JobID: "AbCdEfGhIjKlMnOpQrStUv", User: "anna", Phase: PhaseOldStopped, Intent: intentRename,
		OldID: jfID, OldName: "jellyfin", BackupName: "jellyfin-dockpit-bak-0123abcd", OldWasRunning: true,
		OldRestartPolicy: DockerRestartPolicy{Name: "unless-stopped"}, StopTimeout: 10,
		ImageID: jfImg, NetworkIDs: map[string]string{"proxy": strings.Repeat("d", 64)},
		PlanHash: strings.Repeat("e", 64), StartedAt: time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC),
	}
}

func TestParseJournal(t *testing.T) {
	good, err := json.Marshal(validRecord())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseJournal(good); err != nil {
		t.Fatalf("valid record: %v", err)
	}
	tests := []struct {
		name string
		mod  func(r *JournalRecord)
	}{
		{"version", func(r *JournalRecord) { r.Version = 2 }},
		{"job id", func(r *JournalRecord) { r.JobID = "../../etc/passwd" }},
		{"user", func(r *JournalRecord) { r.User = "a b" }},
		{"phase", func(r *JournalRecord) { r.Phase = "done" }},
		{"intent", func(r *JournalRecord) { r.Intent = "exec" }},
		{"outcome", func(r *JournalRecord) { r.Outcome = OutcomeApplied }},
		{"old id short", func(r *JournalRecord) { r.OldID = "abc" }},
		{"old name is a backup", func(r *JournalRecord) { r.OldName = "x-dockpit-bak-0123abcd" }},
		{"backup of another name", func(r *JournalRecord) { r.BackupName = "nginx-dockpit-bak-0123abcd" }},
		{"backup name suffix", func(r *JournalRecord) { r.BackupName = "jellyfin-dockpit-bak-0123abcd0" }},
		{"restart policy", func(r *JournalRecord) { r.OldRestartPolicy.Name = "sometimes" }},
		{"stop timeout", func(r *JournalRecord) { r.StopTimeout = 301 }},
		{"new id equals old", func(r *JournalRecord) { r.NewID = r.OldID }},
		{"image id", func(r *JournalRecord) { r.ImageID = "nginx" }},
		{"network id", func(r *JournalRecord) { r.NetworkIDs = map[string]string{"x": "y"} }},
		{"plan hash", func(r *JournalRecord) { r.PlanHash = "" }},
		{"started at", func(r *JournalRecord) { r.StartedAt = time.Time{} }},
	}
	for _, tc := range tests {
		r := validRecord()
		tc.mod(r)
		b, _ := json.Marshal(r)
		if _, err := ParseJournal(b); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
	for name, raw := range map[string]string{
		"unknown field":  strings.Replace(string(good), `"version"`, `"env":{"PW":"x"},"version"`, 1),
		"duplicate key":  strings.Replace(string(good), `"version":1`, `"version":1,"Version":1`, 1),
		"trailing data":  string(good) + "{}",
		"invalid utf-8":  strings.Replace(string(good), "anna", "\xff", 1),
		"oversized body": `{"jobId":"` + strings.Repeat("a", maxJournalSize) + `"}`,
	} {
		if _, err := ParseJournal([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestStateStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	st, err := openState(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	for _, p := range []string{dir, filepath.Join(dir, journalDirName)} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s mode = %v, %v", p, fi.Mode(), err)
		}
	}
	rec := validRecord()
	if err := st.putJournal(rec); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, journalDirName, jfID+".json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("journal mode = %v, %v", fi.Mode(), err)
	}
	recs, err := st.journals()
	if err != nil || len(recs) != 1 || recs[0].BackupName != rec.BackupName {
		t.Fatalf("journals = %+v, %v", recs, err)
	}

	// Left-over temp files are removed; foreign files fail closed.
	tmp := filepath.Join(dir, journalDirName, ".tmp-0123456789abcdef")
	os.WriteFile(tmp, []byte("x"), 0o600)
	if _, err := st.journals(); err != nil {
		t.Errorf("temp file: %v", err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Error("temp file kept")
	}
	evil := filepath.Join(dir, journalDirName, strings.Repeat("b", 64)+".json")
	os.Symlink("/etc/passwd", evil)
	if _, err := st.journals(); err == nil {
		t.Error("symlinked journal accepted")
	}
	os.Remove(evil)
	other := validRecord()
	other.OldID = strings.Repeat("c", 64)
	b, _ := json.Marshal(other)
	os.WriteFile(filepath.Join(dir, journalDirName, strings.Repeat("d", 64)+".json"), b, 0o600)
	if _, err := st.journals(); err == nil {
		t.Error("journal under a foreign file name accepted")
	}
	os.Remove(filepath.Join(dir, journalDirName, strings.Repeat("d", 64)+".json"))
	if err := st.dropJournal(rec); err != nil {
		t.Fatal(err)
	}
	if err := st.dropJournal(rec); err != nil {
		t.Errorf("drop of a missing journal: %v", err)
	}

	// Open refuses loose permissions and symlinked state dirs.
	loose := filepath.Join(t.TempDir(), "loose")
	os.Mkdir(loose, 0o755)
	os.Chmod(loose, 0o755)
	if _, err := openState(loose, nil); err == nil {
		t.Error("state dir 0755 accepted")
	}
	link := filepath.Join(t.TempDir(), "link")
	os.Symlink(dir, link)
	if _, err := openState(link, nil); err == nil {
		t.Error("symlinked state dir accepted")
	}
	if _, err := openState("relative", nil); err == nil {
		t.Error("relative state dir accepted")
	}
}

func TestParseBackups(t *testing.T) {
	now := time.Now().UTC()
	good := entry(strings.Repeat("1", 64), strings.Repeat("2", 64), "web", now)
	b, _ := json.Marshal(backupFile{Version: 1, Backups: []BackupEntry{good}})
	if list, err := ParseBackups(b); err != nil || len(list) != 1 {
		t.Fatalf("valid list: %v", err)
	}
	dup, _ := json.Marshal(backupFile{Version: 1, Backups: []BackupEntry{good, good}})
	bad := good
	bad.BackupName = "other-dockpit-bak-0123abcd"
	wrong, _ := json.Marshal(backupFile{Version: 1, Backups: []BackupEntry{bad}})
	for name, raw := range map[string][]byte{"duplicate": dup, "foreign backup name": wrong, "version": []byte(`{"version":2,"backups":[]}`)} {
		if _, err := ParseBackups(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func FuzzParseJournal(f *testing.F) {
	good, _ := json.Marshal(validRecord())
	f.Add(good)
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"version":1,"jobId":"AAAAAAAAAAAAAAAAAAAAAA","phase":"prepared"}`))
	create, _ := json.Marshal(validCreateRecord())
	f.Add(create)
	f.Add([]byte(`{"version":2,"kind":"create","jobId":"AAAAAAAAAAAAAAAAAAAAAA","oldId":"` + jfID + `"}`))
	f.Add([]byte(`{"version":1,"kind":"edit"}`))
	update := validRecord()
	update.Version, update.Kind, update.Phase = journalVersionUpdate, KindUpdate, PhaseOldRenamed
	update.TagRef, update.TagOldID, update.TagNewID = "docker.io/library/nginx:latest", update.ImageID, update.ImageID
	v4, _ := json.Marshal(update)
	f.Add(v4)
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := ParseJournal(data)
		if err != nil {
			return
		}
		// An accepted record re-validates and round-trips.
		if err := r.validate(); err != nil {
			t.Fatalf("accepted record invalid: %v", err)
		}
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseJournal(b); err != nil {
			t.Fatalf("round trip rejected: %v", err)
		}
		// The file name derived from an accepted record never escapes the
		// journal dir and matches exactly one pattern by kind (M-1, M-2).
		name := r.fileName()
		switch {
		case r.Kind == KindCreate:
			if r.Version != journalVersionCreate || !reCreateJournalFile.MatchString(name) || r.OldID != "" || ReservedName(r.Name) {
				t.Fatalf("create record %+v under %q", r, name)
			}
		case r.Kind == KindUpdate:
			if r.Version != journalVersionUpdate || !reUpdateJournalFile.MatchString(name) || strings.ContainsAny(r.OldID, "./") {
				t.Fatalf("update record %+v under %q", r, name)
			}
		case r.Kind == "":
			if r.Version != journalVersion || !reJournalFile.MatchString(name) || strings.ContainsAny(r.OldID, "./") {
				t.Fatalf("edit record %+v under %q", r, name)
			}
		default:
			t.Fatalf("accepted kind %q", r.Kind)
		}
	})
}
