package secretfolder

import (
	"cmp"
	"slices"
	"time"
)

// maxInterruptedBytes bounds the encoded interrupted[] of one list answer,
// shared equally by its entries; the folders need the rest of the response limit.
const maxInterruptedBytes = 128 << 10

// InterruptedChange is one object of an interrupted apply: what was planned,
// and the command that restores the old state. A name outside the segment
// pattern is shown escaped and has no command.
type InterruptedChange struct {
	Op      string `json:"op"`
	Entry   string `json:"entry"`
	From    string `json:"from"`
	To      string `json:"to"`
	Command string `json:"command"`
}

// InterruptedView is one element of interrupted[] of list (spec §10.1),
// without dev, ino and UID. Truncated reports that changes were left out.
type InterruptedView struct {
	Path      string              `json:"path"`
	Since     time.Time           `json:"since"`
	Changes   []InterruptedChange `json:"changes"`
	Truncated bool                `json:"truncated"`
}

// interruptedViews projects the records of the admin name, which the caller
// has selected by name and UID. The changes are in the order to undo them:
// modes first, then the new folders from the bottom up.
func interruptedViews(name string, records []interruptedRecord) []InterruptedView {
	out := []InterruptedView{}
	records = records[:min(len(records), maxRecordsPerUID)]
	// The brackets and commas of the array come off the shares.
	budget := (maxInterruptedBytes-2)/max(len(records), 1) - 1
	for _, r := range records {
		changes := slices.Clone(r.Changes)
		slices.SortStableFunc(changes, func(a, b journalChange) int { return undoOrder(a.plannedChange, b.plannedChange) })
		v := InterruptedView{Path: r.Path, Since: r.since(), Changes: []InterruptedChange{}}
		size := encodedLen(v)
		for _, ch := range changes {
			shown, _ := display(string(ch.Name))
			c := InterruptedChange{Op: ch.Op, Entry: clip(shown), To: modeString(ch.NewMode),
				Command: undoCommand(name, ch.plannedChange)}
			if ch.Op == opChmod {
				c.From = modeString(ch.OldMode)
			}
			if len(c.Command) > MaxCommandLen {
				c.Command = ""
			}
			if size += encodedLen(c) + 1; size > budget {
				v.Truncated = true
				break
			}
			v.Changes = append(v.Changes, c)
		}
		out = append(out, v)
	}
	return out
}

// undoOrder sorts chmods before mkdirs, and deeper folders first, so that
// each rmdir finds its folder empty.
func undoOrder(a, b plannedChange) int {
	switch {
	case a.Op != b.Op:
		return cmp.Compare(a.Op, b.Op) // "chmod" < "mkdir"
	case a.Op == opMkdir:
		return cmp.Compare(depth(b.Name), depth(a.Name))
	}
	return 0
}
