package dockeredit

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// fakeFolders "creates" folders by letting the fake walker find them.
type fakeFolders struct {
	h             *stackTestHost
	made, removed []string
	makeErr       error
	open          bool // the worker is not proven inactive
	reserved      string
}

func (m *fakeFolders) Available(context.Context, string) error { return nil }
func (m *fakeFolders) Reserved(p string) bool                  { return p == m.reserved }
func (m *fakeFolders) Settle() bool                            { return !m.open }

func (m *fakeFolders) Make(_ context.Context, _ string, _ uint32, folders []StackFolderEntry) ([]StackFolderID, error) {
	if m.makeErr != nil {
		return nil, m.makeErr
	}
	var ids []StackFolderID
	for i, f := range folders {
		m.made = append(m.made, f.Path)
		m.set(f.Path, "")
		ids = append(ids, StackFolderID{Dev: 1, Ino: uint64(100 + i)})
	}
	return ids, nil
}

func (m *fakeFolders) Remove(_ context.Context, _ string, _ uint32, folders []StackFolderEntry) ([]string, error) {
	for _, f := range folders {
		m.removed = append(m.removed, f.Path)
		m.set(f.Path, CodeBindSourceMissing)
	}
	return nil, nil
}

func (m *fakeFolders) set(p, code string) {
	m.h.mu.Lock()
	defer m.h.mu.Unlock()
	if code == "" {
		delete(m.h.walkFail, p)
		return
	}
	if m.h.walkFail == nil {
		m.h.walkFail = map[string]string{}
	}
	m.h.walkFail[p] = code
}

const (
	folderParent = "/home/anna/volumes"
	folderTarget = "/home/anna/volumes/web"
)

// withFolders gives the service app a writable bind of a missing folder.
func withFolders(f *applyFixture, source string, readOnly bool) *fakeFolders {
	m := &fakeFolders{h: f.h}
	f.s.StackFolders = m
	f.s.Roots = append(slices.Clone(f.s.Roots), "/home")
	m.set(folderParent, CodeBindSourceMissing)
	m.set(source, CodeBindSourceMissing)
	app := f.def.Services["app"]
	app.Spec.Mounts = append(app.Spec.Mounts, Mount{Type: "bind", Source: source, Target: "/web", ReadOnly: readOnly})
	f.def.Services["app"] = app
	// What the started container mounts at /web.
	srcMount, ok := f.h.table.MountFor(source)
	if ok {
		id := identityIn(srcMount, source)
		f.h.container = NewMountTable([]MountEntry{
			{ID: 1, Major: 0, Minor: 50, Root: "/", MountPoint: "/", FSType: "overlay"},
			{ID: 2, ParentID: 1, Major: id.Major, Minor: id.Minor, Root: id.Root, MountPoint: "/web", FSType: "ext4"},
		})
	}
	return m
}

func TestStackFoldersPreviewAndApply(t *testing.T) {
	f := newApplyFixture(t)
	m := withFolders(f, folderTarget, false)
	app := f.def.Services["app"]
	user := "99:100"
	app.Spec.User = &user
	f.def.Services["app"] = app

	res, err := f.preview(t)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	var paths []string
	for _, folder := range res.FoldersCreated {
		paths = append(paths, folder.Path)
	}
	if !slices.Equal(paths, []string{folderParent, folderTarget}) || len(m.made) != 0 {
		t.Fatalf("foldersCreated = %v, made = %v", paths, m.made)
	}
	_, st := f.run(t)
	if st.Outcome == nil || *st.Outcome != OutcomeApplied {
		t.Fatalf("status = %+v", st)
	}
	if !slices.Equal(m.made, paths) || len(m.removed) != 0 {
		t.Errorf("made = %v, removed = %v", m.made, m.removed)
	}
}

func TestStackFoldersRollback(t *testing.T) {
	f := newApplyFixture(t)
	m := withFolders(f, folderTarget, false)
	f.s.jobs.backoff = 1
	f.ae.setFail("create", 1)
	_, st := f.run(t)
	if st.Outcome == nil || *st.Outcome != OutcomeRolledBack {
		t.Fatalf("status = %+v", st)
	}
	if !slices.Equal(m.removed, []string{folderParent, folderTarget}) {
		t.Errorf("removed = %v", m.removed)
	}
}

func TestStackFoldersNotPlanned(t *testing.T) {
	for _, c := range []struct {
		name, source string
		readOnly     bool
		edit         func(*fakeFolders)
	}{
		{"read only", folderTarget, true, nil},
		{"file name", folderParent + "/nginx.conf", false, nil},
		{"own bin", "/home/anna/bin", false, nil},
		{"other home", "/home/ben/web", false, nil},
		{"outside home", "/srv/web", false, nil},
		{"secrets folder", folderTarget, false, func(m *fakeFolders) { m.reserved = folderTarget }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newApplyFixture(t)
			m := withFolders(f, c.source, c.readOnly)
			if c.edit != nil {
				c.edit(m)
			}
			res, err := f.preview(t)
			if err == nil {
				t.Fatalf("preview planned %+v", res.FoldersCreated)
			}
		})
	}
}

func TestChownCommand(t *testing.T) {
	accounts := PasswdFile{
		"anna": {Name: "anna", UID: 1000, GID: 1000, Home: "/home/anna"},
		"ben":  {Name: "ben", UID: 1001, GID: 1001, Home: "/home/ben"},
	}
	env := &BindEnv{Admin: "anna", Accounts: accounts, LoginDefs: DefaultLoginDefs}
	groups := map[string]uint32{"docker": 998, "users": 100}
	for user, want := range map[string]string{
		"99:100":     "sudo chown -h 99:100 -- '/home/anna/x'",
		"99":         "sudo chown -h 99 -- '/home/anna/x'",
		"":           "",
		"0":          "",
		"www-data":   "",
		"099":        "",
		"99:0":       "",
		"99:998":     "",
		"99:1001":    "",
		"1000":       "",
		"1001":       "",
		"65534":      "",
		"4294967295": "",
		"4294967296": "",
	} {
		if got := chownCommand(env, groups, user, "/home/anna/x"); got != want {
			t.Errorf("chownCommand(%q) = %q, want %q", user, got, want)
		}
	}
	if got := chownCommand(env, groups, "99", "/home/anna/it's"); got != "" {
		t.Errorf("unsafe path gave %q", got)
	}
}

func TestStackFoldersRecovery(t *testing.T) {
	f := newApplyFixture(t)
	m := withFolders(f, folderTarget, false)
	f.s.jobs.crash = func(point string) bool { return point == "phase:"+StackPhaseNetworks }
	if _, _, err := f.apply(t, f.previewNonce(t)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	f.s.Wait()
	journals := openStackJournals(t, f.s)
	if len(journals) != 1 || journals[0].Version != journalVersionStackFolders || journals[0].Folders[0].Ino == 0 {
		t.Fatalf("journals = %+v", journals)
	}
	// Not proven inactive: nothing is removed and the journal stays.
	m.open = true
	s := f.restart(t)
	s.StackFolders = m
	if _, err := s.stackRollback(t.Context(), journals[0]); !errors.Is(err, ErrFolderRunOpen) || len(m.removed) != 0 {
		t.Fatalf("rollback with open worker: %v, removed %v", err, m.removed)
	}
	m.open = false
	if _, err := s.stackRollback(t.Context(), journals[0]); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if !slices.Equal(m.removed, []string{folderParent, folderTarget}) {
		t.Errorf("removed = %v", m.removed)
	}
}
