package secretfolder

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

// The forms of changes and copyable commands (spec §6.1, §10.1). The helper
// builds its answers with them and dockpitd checks every answer against them.

// Limits of an answer, shared with the projection of dockpitd.
const (
	// MaxChanges bounds changes, applied, undoCommands and the changes of one
	// interrupted entry.
	MaxChanges = maxChanges
	// MaxInterrupted is the most entries of interrupted[].
	MaxInterrupted = maxRecordsPerUID
	// MaxInterruptedBytes bounds the encoded interrupted[].
	MaxInterruptedBytes = maxInterruptedBytes
)

// ValidChange reports whether c has the form of a planned change of the folder
// at the valid path folder: the object is in the chain or the folder, mkdir
// only down to the folder with mode 0700, and chmod only removes mode bits.
// The entry may be escaped or shortened.
func ValidChange(folder string, c Change) bool {
	to, ok := parseMode(c.To)
	if !ok {
		return false
	}
	ch := plannedChange{Op: c.Op, Name: []byte(c.Entry), NewMode: to}
	switch c.Op {
	case opMkdir:
		if c.From != "" {
			return false
		}
		ch.OldMode = newDirMode // the parent's mode is not shown
	case opChmod:
		if ch.OldMode, ok = parseMode(c.From); !ok {
			return false
		}
	}
	return validChange(folder, ch) == nil
}

// parseMode reads a mode in the form of [modeString].
func parseMode(s string) (uint32, bool) {
	n, err := strconv.ParseUint(s, 8, 32)
	return uint32(n), err == nil && len(s) == 4 && n <= 0o7777
}

// ChangeCommand is the command equivalent to c in the home of name. It is
// empty for a name without a command (spec §6.1).
func ChangeCommand(name string, c Change) string {
	p, ok := commandPath(name, c.Entry)
	switch {
	case !ok:
		return ""
	case c.Op == opMkdir:
		return "mkdir -m " + c.To + " -- " + quote(p)
	}
	return "chmod " + c.To + " -- " + quote(p)
}

// CheckManualCommand reports whether cmd may be the manual command of a
// finding with code at entry for the account name: empty, or byte for byte one
// of the forms of spec §6.1 for that object. It returns the warning the
// command needs, "" for none. Whether the object is a file or a directory is
// not part of a finding, so both forms pass, except for the home itself.
func CheckManualCommand(name, code, entry, cmd string) (warning string, ok bool) {
	if cmd == "" {
		return "", true
	}
	p, safe := commandPath(name, entry)
	if !safe || entry == "" { // "" stands for "/" and "/home"
		return "", false
	}
	home := entry == "."
	switch code {
	case FindForeignOwner:
		switch {
		case cmd == chownCommand(name, p):
			return WarnSudoChown, true
		case !home && cmd == renameCommand(p):
			return WarnRename, true
		case !home && cmd == reinstallCommand(p):
			return "", true
		}
	case FindACL:
		if cmd == aclCommand(p, true) || !home && cmd == aclCommand(p, false) {
			return "", true
		}
	}
	return "", false
}

// UndoCommand is the command that takes the valid change c back. It is empty
// for a name without a command.
func UndoCommand(name string, c Change) string {
	from, _ := parseMode(c.From)
	return undoCommand(name, plannedChange{Op: c.Op, Name: []byte(c.Entry), OldMode: from})
}

// ParseUndoCommand reads a command of the form of [UndoCommand] for the folder
// at folder below the home of name. It returns the change the command takes
// back, with the restored mode as From and the planned mode unknown. The
// restored mode must have bits a change can take there: write bits of group or
// others above the folder, any of their bits in it.
func ParseUndoCommand(name, folder, cmd string) (Change, bool) {
	head, quoted, ok := strings.Cut(cmd, " -- '")
	abs, closed := strings.CutSuffix(quoted, "'")
	if !ok || !closed {
		return Change{}, false
	}
	rel, below := strings.CutPrefix(abs, homeOf(name)+"/")
	switch {
	case abs == homeOf(name):
		rel, below = ".", true
	case rel == ".": // the home has one form only
		return Change{}, false
	}
	if _, safe := commandPath(name, rel); !below || !safe || path.Clean(rel) != rel {
		return Change{}, false
	}
	c := Change{Op: opMkdir, Entry: rel}
	ch := plannedChange{Op: opMkdir, Name: []byte(rel), OldMode: newDirMode, NewMode: newDirMode}
	if mode, isChmod := strings.CutPrefix(head, "chmod "); isChmod {
		old, ok := parseMode(mode)
		if !ok || old&specialBits != 0 {
			return Change{}, false
		}
		c.Op, c.From = opChmod, mode
		// The planned mode is unknown: check with the largest removal of the
		// place, which fails if the old mode has none of those bits.
		removable := uint32(0o022)
		if rel == folder || strings.HasPrefix(rel, folder+"/") {
			removable = 0o077
		}
		ch = plannedChange{Op: opChmod, Name: []byte(rel), OldMode: old, NewMode: old &^ removable}
	} else if head != "rmdir" {
		return Change{}, false
	}
	return c, validChange(folder, ch) == nil
}

// InUndoOrder reports whether changes are in the order to take them back:
// modes first, then the new folders from the bottom up, no object twice.
func InUndoOrder(changes []Change) bool {
	seen := make(map[string]bool, len(changes))
	for _, c := range changes {
		if seen[c.Entry] {
			return false
		}
		seen[c.Entry] = true
	}
	return slices.IsSortedFunc(changes, func(a, b Change) int {
		return undoOrder(plannedChange{Op: a.Op, Name: []byte(a.Entry)}, plannedChange{Op: b.Op, Name: []byte(b.Entry)})
	})
}
