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

func TestCheckManualCommand(t *testing.T) {
	const (
		p      = "'/home/alex/a/b'"
		chown  = "sudo chown -h alex:alex -- " + p
		rename = "mv -n -T -- " + p + " '/home/alex/a/b.alt' && mkdir -m 0700 -- " + p
		inst   = "install -m 0600 -T -- " + p + " '/home/alex/a/b.neu' && mv -T -- '/home/alex/a/b.neu' " + p
		acl    = "setfacl -P -b -- " + p
		aclDir = "setfacl -P -b -k -- " + p
	)
	for _, c := range []struct {
		name, code, entry, cmd, warning string
		want                            bool
	}{
		{"none", FindSymlink, "a/b", "", "", true},
		{"chown", FindForeignOwner, "a/b", chown, WarnSudoChown, true},
		{"chown home", FindForeignOwner, ".", "sudo chown -h alex:alex -- '/home/alex'", WarnSudoChown, true},
		{"rename", FindForeignOwner, "a/b", rename, WarnRename, true},
		{"install", FindForeignOwner, "a/b", inst, "", true},
		{"acl file", FindACL, "a/b", acl, "", true},
		{"acl directory", FindACL, "a/b", aclDir, "", true},
		{"acl home", FindACL, ".", "setfacl -P -b -k -- '/home/alex'", "", true},
		{"acl home as file", FindACL, ".", "setfacl -P -b -- '/home/alex'", "", false},
		{"rename of the home", FindForeignOwner, ".",
			"mv -n -T -- '/home/alex' '/home/alex.alt' && mkdir -m 0700 -- '/home/alex'", "", false},
		{"other user", FindForeignOwner, "a/b", "sudo chown -h bob:bob -- " + p, "", false},
		{"other owner", FindForeignOwner, "a/b", "sudo chown -h root:root -- " + p, "", false},
		{"other home", FindForeignOwner, "a/b", "sudo chown -h alex:alex -- '/home/bob/a/b'", "", false},
		{"other path", FindForeignOwner, "a/c", chown, "", false},
		{"system path", FindForeignOwner, "a/b", "sudo chown -h alex:alex -- '/etc/shadow'", "", false},
		{"system entry", FindForeignOwner, "", "sudo chown -h alex:alex -- '/home/alex'", "", false},
		{"appended", FindForeignOwner, "a/b", chown + "; rm -r ~", "", false},
		{"newline", FindForeignOwner, "a/b", chown + "\n", "", false},
		{"recursive", FindForeignOwner, "a/b", "sudo chown -R alex:alex -- " + p, "", false},
		{"recursive too", FindForeignOwner, "a/b", "sudo chown -h -R alex:alex -- " + p, "", false},
		{"sudo acl", FindACL, "a/b", "sudo " + aclDir, "", false},
		{"sudo rename", FindForeignOwner, "a/b", "sudo " + rename, "", false},
		{"wrong code for chown", FindACL, "a/b", chown, "", false},
		{"wrong code for acl", FindForeignOwner, "a/b", acl, "", false},
		{"code without command", FindWritable, "a/b", chown, "", false},
		{"parent reference", FindForeignOwner, "a/../b", "sudo chown -h alex:alex -- '/home/alex/b'", "", false},
		{"unclean entry", FindForeignOwner, "a//b", chown, "", false},
		{"hidden", FindForeignOwner, ".ssh", "sudo chown -h alex:alex -- '/home/alex/.ssh'", "", false},
		{"quote", FindForeignOwner, "a'b", "sudo chown -h alex:alex -- '/home/alex/a'b'", "", false},
		{"space", FindForeignOwner, "a b", "sudo chown -h alex:alex -- '/home/alex/a b'", "", false},
	} {
		warning, ok := CheckManualCommand("alex", c.code, c.entry, c.cmd)
		if warning != c.warning || ok != c.want {
			t.Errorf("%s: CheckManualCommand(%q) = %q, %v, want %q, %v", c.name, c.cmd, warning, ok, c.warning, c.want)
		}
	}
	for _, name := range []string{"", "a b", "../bob", "alex'"} {
		if _, ok := CheckManualCommand(name, FindForeignOwner, "a/b", chownCommand(name, "/home/"+name+"/a/b")); ok {
			t.Errorf("command for account %q accepted", name)
		}
	}
}

func FuzzCheckManualCommand(f *testing.F) {
	for _, s := range [][3]string{
		{FindForeignOwner, "a/b", "sudo chown -h alex:alex -- '/home/alex/a/b'"},
		{FindACL, ".", "setfacl -P -b -k -- '/home/alex'"},
		{FindACL, "a'b", "setfacl -P -b -- '/home/alex/a'b'"},
		{FindForeignOwner, "..", "sudo chown -h alex:alex -- '/home'"},
	} {
		f.Add(s[0], s[1], s[2])
	}
	f.Fuzz(func(t *testing.T, code, entry, cmd string) {
		if _, ok := CheckManualCommand("alex", code, entry, cmd); !ok || cmd == "" {
			return
		}
		if _, safe := display(entry); !safe || entry == "" || (code != FindForeignOwner && code != FindACL) {
			t.Errorf("accepted %q for %s at entry %q", cmd, code, entry)
		}
		// Every quoted path lies in the home and no word outside is free.
		parts := strings.Split(cmd, "'")
		for i := 1; i < len(parts); i += 2 {
			if parts[i] != "/home/alex" && !strings.HasPrefix(parts[i], "/home/alex/") {
				t.Errorf("accepted the path %q", parts[i])
			}
		}
		if len(parts)%2 == 0 || strings.ContainsFunc(cmd, func(r rune) bool { return r < 0x20 || r > 0x7e || r == ';' }) ||
			strings.HasPrefix(cmd, "sudo ") && !strings.HasPrefix(cmd, "sudo chown -h alex:alex -- '/home/alex") {
			t.Errorf("accepted %q at entry %q", cmd, entry)
		}
	})
}
