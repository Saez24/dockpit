package secretfolder

import (
	"errors"
	"path"
	"slices"
	"syscall"
)

// addCommands attaches the copyable commands of spec §6.1 to the findings.
// Dockpit never runs them. Every command names exactly one object, is never
// recursive and uses sudo only as "chown -h". Objects with a name outside the
// segment pattern get no command. It returns the warnings the commands need.
func (h *hostFS) addCommands(c *chain, name string) (warnings []string) {
	warn := func(w string) {
		if !slices.Contains(warnings, w) {
			warnings = append(warnings, w)
		}
	}
	for i := range c.items {
		it := &c.items[i]
		if it.level == levelSystem || it.Mode == "" || !reSegment.MatchString(name) {
			continue
		}
		p, ok := commandPath(name, it.rel)
		if !ok {
			continue
		}
		switch it.Code {
		case FindForeignOwner:
			switch {
			case it.level == 0:
				it.ManualCommand = chownCommand(name, p)
				warn(WarnSudoChown)
			case it.dir:
				if it.parentOwn && h.free(c.homeFD, it.rel+".alt") {
					it.ManualCommand = renameCommand(p)
					warn(WarnRename)
				}
			case it.parentOwn && it.otherRead:
				if h.free(c.homeFD, it.rel+".neu") {
					it.ManualCommand = reinstallCommand(p)
				}
			default:
				it.ManualCommand = chownCommand(name, p)
				warn(WarnSudoChown)
			}
		case FindACL:
			it.ManualCommand = aclCommand(p, it.dir)
		}
	}
	return warnings
}

// The forms of the commands of findings. p is a path of [commandPath].

// chownCommand is the only command with sudo.
func chownCommand(name, p string) string {
	return "sudo chown -h " + name + ":" + name + " -- " + quote(p)
}

// renameCommand moves a foreign folder aside and creates a new one.
func renameCommand(p string) string {
	return "mv -n -T -- " + quote(p) + " " + quote(p+".alt") + " && mkdir -m 0700 -- " + quote(p)
}

// reinstallCommand replaces a foreign file by an own copy.
func reinstallCommand(p string) string {
	return "install -m 0600 -T -- " + quote(p) + " " + quote(p+".neu") +
		" && mv -T -- " + quote(p+".neu") + " " + quote(p)
}

// aclCommand removes the ACLs of one object, the default ACL of a directory
// included.
func aclCommand(p string, dir bool) string {
	k := ""
	if dir {
		k = " -k"
	}
	return "setfacl -P -b" + k + " -- " + quote(p)
}

// undoCommand is the command that takes ch back: the old mode, or rmdir for a
// new folder. It is empty for a name without a command (spec §6.1).
func undoCommand(name string, ch plannedChange) string {
	p, ok := commandPath(name, string(ch.Name))
	switch {
	case !ok:
		return ""
	case ch.Op == opMkdir:
		return "rmdir -- " + quote(p)
	}
	return "chmod " + modeString(ch.OldMode) + " -- " + quote(p)
}

// commandPath returns the absolute path of rel below the home of name for a
// command. It reports false if the account name or a segment does not match
// the segment pattern (spec §6.1).
func commandPath(name, rel string) (string, bool) {
	shown, safe := display(rel)
	if !safe || !reSegment.MatchString(name) {
		return "", false
	}
	return path.Join(homeOf(name), shown), true
}

// quote puts p in single quotes. Callers pass only paths whose segments match
// the segment pattern, which has no quote.
func quote(p string) string { return "'" + p + "'" }

// free reports whether nothing exists at rel below the home.
func (h *hostFS) free(homeFD int, rel string) bool {
	fd, err := h.beneath(homeFD, rel, oPath|syscall.O_NOFOLLOW)
	if err == nil {
		syscall.Close(fd)
		return false
	}
	return errors.Is(err, syscall.ENOENT)
}
