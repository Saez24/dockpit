package secretfolder

import (
	"strings"
	"testing"
	"time"
)

func TestValidChange(t *testing.T) {
	for _, c := range []struct {
		name string
		c    Change
		want bool
	}{
		{"mkdir folder", Change{Op: "mkdir", Entry: "a/b", To: "0700"}, true},
		{"mkdir in chain", Change{Op: "mkdir", Entry: "a", To: "0700"}, true},
		{"mkdir below folder", Change{Op: "mkdir", Entry: "a/b/c", To: "0700"}, false},
		{"mkdir home", Change{Op: "mkdir", Entry: ".", To: "0700"}, false},
		{"mkdir wrong mode", Change{Op: "mkdir", Entry: "a/b", To: "0755"}, false},
		{"mkdir with from", Change{Op: "mkdir", Entry: "a/b", From: "0700", To: "0700"}, false},
		{"chmod home", Change{Op: "chmod", Entry: ".", From: "0777", To: "0755"}, true},
		{"chmod read above folder", Change{Op: "chmod", Entry: "a", From: "0755", To: "0700"}, false},
		{"chmod in folder", Change{Op: "chmod", Entry: "a/b/f", From: "0644", To: "0600"}, true},
		{"chmod escaped", Change{Op: "chmod", Entry: `a/b/\u00e9`, From: "0664", To: "0644"}, true},
		{"chmod adds bits", Change{Op: "chmod", Entry: "a/b/f", From: "0600", To: "0644"}, false},
		{"chmod owner bit", Change{Op: "chmod", Entry: "a/b/f", From: "0700", To: "0600"}, false},
		{"chmod setgid", Change{Op: "chmod", Entry: "a/b/f", From: "2770", To: "2750"}, false},
		{"chmod unchanged", Change{Op: "chmod", Entry: "a/b/f", From: "0600", To: "0600"}, false},
		{"short mode", Change{Op: "chmod", Entry: "a/b/f", From: "644", To: "0600"}, false},
		{"outside", Change{Op: "chmod", Entry: "c", From: "0777", To: "0755"}, false},
		{"parent reference", Change{Op: "chmod", Entry: "a/b/../../c", From: "0777", To: "0755"}, false},
		{"absolute", Change{Op: "chmod", Entry: "/etc", From: "0777", To: "0755"}, false},
		{"unknown op", Change{Op: "chown", Entry: "a/b", To: "0700"}, false},
	} {
		if got := ValidChange("a/b", c.c); got != c.want {
			t.Errorf("%s: ValidChange(%+v) = %v, want %v", c.name, c.c, got, c.want)
		}
	}
}

func TestParseUndoCommand(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{"rmdir -- '/home/alex/a/b'", true},
		{"rmdir -- '/home/alex/a'", true},
		{"chmod 0777 -- '/home/alex'", true},
		{"chmod 0644 -- '/home/alex/a/b/f'", true},
		{"chmod 0604 -- '/home/alex/a/b'", true},
		{"chmod 0640 -- '/home/alex/a/b/f'", true},
		{"chmod 0600 -- '/home/alex/a/b/f'", false},
		{"chmod 0755 -- '/home/alex/a'", false},
		{"chmod 0700 -- '/home/alex'", false},
		{"chmod 0777 -- '/home/alex/.'", false},
		{"rmdir -- '/home/alex/.'", false},
		{"rmdir -- '/home/alex'", false},
		{"rmdir -- '/home/alex/'", false},
		{"rmdir -- '/home/alex/a/b/c'", false},
		{"rmdir -- '/home/bob/a'", false},
		{"rmdir -- '/home/alex/a/b/../../x'", false},
		{"rmdir -- '/home/alex/a' ; id", false},
		{"rmdir -- '/home/alex/a'; id; '", false},
		{"rm -- '/home/alex/a'", false},
		{"chmod 4755 -- '/home/alex/a/b/f'", false},
		{"chmod -R 0777 -- '/home/alex/a'", false},
		{"chmod u+w -- '/home/alex/a'", false},
	} {
		if _, got := ParseUndoCommand("alex", "a/b", c.cmd); got != c.want {
			t.Errorf("ParseUndoCommand(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}

// What the helper builds for interrupted[] has the forms dockpitd demands.
func TestInterruptedViewsHaveValidForms(t *testing.T) {
	change := func(op, name string, old, mode uint32) journalChange {
		return journalChange{Time: time.Unix(1, 0).UTC(), plannedChange: plannedChange{
			Op: op, Name: []byte(name), Dev: 1, Ino: 2, OldMode: old, NewMode: mode}}
	}
	v := interruptedViews("alex", []interruptedRecord{{User: "alex", UID: 1000, Path: "a/b", Changes: []journalChange{
		change(opMkdir, "a", 0o755, newDirMode), change(opMkdir, "a/b", 0o755, newDirMode),
		change(opChmod, ".", 0o775, 0o755), change(opChmod, "a/b/ö 'x", 0o664, 0o644),
	}}})[0]
	var changes []Change
	for _, c := range v.Changes {
		ch := Change{Op: c.Op, Entry: c.Entry, From: c.From, To: c.To}
		if !ValidChange(v.Path, ch) || c.Command != UndoCommand("alex", ch) {
			t.Errorf("change %+v has no valid form", c)
		}
		if strings.Contains(c.Entry, "x") != (c.Command == "") {
			t.Errorf("command of %q = %q", c.Entry, c.Command)
		}
		changes = append(changes, ch)
	}
	if len(changes) != 4 || !InUndoOrder(changes) {
		t.Errorf("changes = %+v, want 4 in undo order", changes)
	}
}

// Whatever parses is exactly a command the helper builds, so no other text
// reaches the client.
func FuzzParseUndoCommand(f *testing.F) {
	f.Add("a/b", "rmdir -- '/home/alex/a/b'")
	f.Add("a/b", "chmod 0644 -- '/home/alex/a/b/f'")
	f.Add("a", "chmod 0777 -- '/home/alex'")
	f.Fuzz(func(t *testing.T, folder, cmd string) {
		if !ValidPath(folder) {
			return
		}
		c, ok := ParseUndoCommand("alex", folder, cmd)
		if ok && UndoCommand("alex", c) != cmd {
			t.Errorf("ParseUndoCommand(%q) = %+v, which builds %q", cmd, c, UndoCommand("alex", c))
		}
	})
}

func FuzzValidChange(f *testing.F) {
	f.Add("a/b", "chmod", "a/b/f", "0664", "0644")
	f.Add("a/b", "mkdir", "a", "", "0700")
	f.Fuzz(func(t *testing.T, folder, op, entry, from, to string) {
		if !ValidPath(folder) || !ValidChange(folder, Change{Op: op, Entry: entry, From: from, To: to}) {
			return
		}
		old, _ := parseMode(from)
		mode, _ := parseMode(to)
		if strings.HasPrefix(entry, "/") || entry == ".." || strings.HasPrefix(entry, "../") || op == opChmod && mode&^old != 0 {
			t.Errorf("ValidChange accepted %q %q %q -> %q", op, entry, from, to)
		}
	})
}
