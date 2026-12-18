package secretfolder

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"syscall"
)

// Operations of a change.
const (
	opMkdir = "mkdir"
	opChmod = "chmod"
)

// newDirMode is the mode of every folder dockpit creates.
const newDirMode = 0o700

// Limits of a change list (SF-23). A list that exceeds one of them is not
// executable at all; nothing is ever cut off.
const (
	maxChanges   = 200
	maxNameLen   = 2048
	maxPlanBytes = 64 << 10
	// maxAnswerBytes bounds changes and commands, later applied and
	// undoCommands, together with the findings; answerReserve is left for the
	// other fields.
	maxAnswerBytes = 256 << 10
	answerReserve  = 8 << 10
)

// plannedChange is one change as the worker gets it.
type plannedChange struct {
	Op string `json:"op"`
	// Name is relative to the home ("." is the home), raw bytes: file names
	// need not be UTF-8, so it travels as Base64 (SF-16).
	Name []byte `json:"name"`
	// Dev, Ino and OldMode identify the object to change, for mkdir the
	// nearest existing parent.
	Dev     uint64 `json:"dev"`
	Ino     uint64 `json:"ino"`
	OldMode uint32 `json:"oldMode"`
	NewMode uint32 `json:"newMode"`
}

// workerPlan is what the worker gets on stdin.
type workerPlan struct {
	// User and UID name the admin whose home the paths are relative to.
	User string `json:"user"`
	UID  uint32 `json:"uid"`
	Path string `json:"path"`
	// Rollback asks to take the changes back (spec §7.5). It is always
	// encoded, "false" being the longer form the size limit counts.
	Rollback bool            `json:"rollback"`
	Changes  []plannedChange `json:"changes"`
}

// changePlan is the outcome of [planChanges].
type changePlan struct {
	// changes are in the order of execution: mkdir from the top down, then
	// chmod from the bottom up.
	changes []plannedChange
	// views and commands show changes to the client, in the same order.
	// A name outside the segment pattern has no command.
	views    []Change
	commands []string
	// findings are those of the check plus what the plan adds.
	findings []Finding
	// warnings are those of the check; with create or fix, loose_mode tells
	// about the state after the changes.
	warnings []string
	// releasable reports that no blocking finding would be left after all
	// changes.
	releasable bool
}

type planner struct {
	create   bool
	fix      string
	items    []item
	objects  []object
	warnings []string
}

// planChanges builds the change list for the check c of a folder of name. It
// does not touch the file system and only ever removes mode bits (SF-6). The
// same check gives the same plan, so a nonce can bind it.
func planChanges(name string, c checked, create bool, fix string) changePlan {
	p := &planner{create: create, fix: fix, items: slices.Clone(c.items),
		objects: c.objects, warnings: slices.Clone(c.warnings)}
	// A tree above the limits of the check stays as it is; releasing it
	// without changes remains possible (spec §6).
	if slices.ContainsFunc(p.items, func(it item) bool { return it.Code == FindTreeTooLarge }) {
		return p.finish(nil, nil, nil, maxFindingsBytes)
	}
	changes := append(p.mkdirs(c), p.chmods(c.objects)...)

	views := make([]Change, 0, len(changes))
	commands := []string{}
	fits := len(changes) <= maxChanges
	for _, ch := range changes {
		rel := string(ch.Name)
		shown, _ := display(rel)
		fits = fits && len(ch.Name) <= maxNameLen && len(shown) <= MaxEntryLen
		v := Change{Op: ch.Op, Entry: shown, To: modeString(ch.NewMode)}
		if ch.Op == opChmod {
			v.From = modeString(ch.OldMode)
		}
		views = append(views, v)
		abs, ok := commandPath(name, rel)
		switch {
		case !ok:
		case ch.Op == opMkdir:
			commands = append(commands, fmt.Sprintf("mkdir -m %s -- %s", v.To, quote(abs)))
		default:
			commands = append(commands, fmt.Sprintf("chmod %s -- %s", v.To, quote(abs)))
		}
	}
	size := encodedLen(views) + encodedLen(commands)
	if !fits || encodedLen(workerPlan{User: name, UID: c.uid, Path: c.rel, Changes: changes}) > maxPlanBytes ||
		size > maxAnswerBytes-answerReserve {
		p.add(FindTreeTooLarge, c.rel, nil, true)
		return p.finish(nil, nil, nil, maxFindingsBytes)
	}
	return p.finish(changes, views, commands, min(maxFindingsBytes, maxAnswerBytes-answerReserve-size))
}

// encodedLen is the JSON size of v; an unencodable value exceeds every limit.
func encodedLen(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return maxAnswerBytes + 1
	}
	return len(b)
}

// mkdirs plans the absent segments of the chain. Only ENOENT sets absent, so a
// file in the way never leads to a mkdir. The nearest existing parent must be
// writable for its owner, and it must not pass setgid or a default ACL on to
// the new folder (SF-22).
func (p *planner) mkdirs(c checked) []plannedChange {
	if !p.create || c.absent == 0 {
		return nil
	}
	segs := strings.Split(c.rel, "/")
	parent := path.Join(".", path.Join(segs[:c.absent-1]...))
	i := slices.IndexFunc(c.objects, func(o object) bool { return o.rel == parent })
	if i < 0 {
		return nil
	}
	o := c.objects[i]
	ok := o.mode&0o200 != 0 // owner rights are never added
	if o.mode&syscall.S_ISGID != 0 {
		p.add(FindSpecialBits, o.rel, &o, true)
		ok = false
	}
	if o.defaultACL {
		p.add(FindACL, o.rel, &o, true)
		ok = false
	}
	if !ok {
		return nil
	}
	var out []plannedChange
	for level := c.absent; level <= len(segs); level++ {
		out = append(out, plannedChange{Op: opMkdir, Name: []byte(strings.Join(segs[:level], "/")),
			Dev: o.dev, Ino: o.ino, OldMode: o.mode, NewMode: newDirMode})
	}
	return out
}

// chmods plans the mode changes, deepest first. Above the folder only write
// bits of group and others go, also with strict (spec §7.3).
func (p *planner) chmods(objects []object) []plannedChange {
	if p.fix != FixMinimal && p.fix != FixStrict {
		return nil
	}
	var out []plannedChange
	for _, o := range objects {
		mode := o.mode &^ 0o022
		if p.fix == FixStrict && o.inFolder {
			mode = o.mode &^ 0o077
		}
		switch {
		case mode == o.mode, o.acl: // objects with an ACL are never changed
		case o.mode&specialBits != 0:
			p.add(FindSpecialBits, o.rel, &o, o.mode&0o022 != 0)
		default:
			out = append(out, plannedChange{Op: opChmod, Name: []byte(o.rel),
				Dev: o.dev, Ino: o.ino, OldMode: o.mode, NewMode: mode})
		}
	}
	slices.SortFunc(out, func(a, b plannedChange) int {
		return cmp.Or(cmp.Compare(depth(b.Name), depth(a.Name)), slices.Compare(a.Name, b.Name))
	})
	return out
}

// depth is the number of segments of rel below the home.
func depth(rel []byte) int {
	if string(rel) == "." {
		return 0
	}
	return strings.Count(string(rel), "/") + 1
}

// add records a finding of the plan, or makes the same one of the check
// blocking.
func (p *planner) add(code, rel string, o *object, blocking bool) {
	for i := range p.items {
		if p.items[i].Code == code && p.items[i].rel == rel {
			p.items[i].blocking = p.items[i].blocking || blocking
			return
		}
	}
	shown, _ := display(rel)
	it := item{Finding: Finding{Code: code, Entry: shown}, blocking: blocking, rel: rel}
	if o != nil {
		it.Mode = modeString(o.mode)
	}
	p.items = append(p.items, it)
}

// looseAfter reports whether something in the folder stays readable for group
// or others after changes, and records loose_mode for each such object, also
// for one that only its write bits kept from getting the finding (spec §7.3).
// A finding of the check on an object that is never changed counts as well.
func (p *planner) looseAfter(changes []plannedChange) bool {
	mode := make(map[string]uint32, len(changes))
	for _, ch := range changes {
		mode[string(ch.Name)] = ch.NewMode
	}
	changeable := make(map[string]bool, len(p.objects))
	loose := false
	for _, o := range p.objects {
		changeable[o.rel] = true
		after, ok := mode[o.rel]
		if !ok {
			after = o.mode
		}
		if o.inFolder && after&0o044 != 0 {
			loose = true
			p.add(FindLooseMode, o.rel, &o, false) // shows the current mode
		}
	}
	return loose || slices.ContainsFunc(p.items, func(it item) bool {
		return it.Code == FindLooseMode && !changeable[it.rel]
	})
}

// finish decides releasable from all findings, never from what fits into the
// answer: a change resolves only a writable mode or a missing segment.
func (p *planner) finish(changes []plannedChange, views []Change, commands []string, findingsBytes int) changePlan {
	done := make(map[string]string, len(changes))
	for _, ch := range changes {
		done[string(ch.Name)] = ch.Op
	}
	releasable := !slices.ContainsFunc(p.items, func(it item) bool {
		switch {
		case !it.blocking:
			return false
		case it.Code == FindWritable:
			return done[it.rel] != opChmod
		case it.Code == FindMissing:
			return done[it.rel] != opMkdir
		}
		return true
	})
	if p.create || p.fix == FixMinimal || p.fix == FixStrict {
		loose := p.looseAfter(changes)
		if !loose {
			p.warnings = slices.DeleteFunc(p.warnings, func(w string) bool { return w == WarnLooseMode })
		} else if !slices.Contains(p.warnings, WarnLooseMode) {
			p.warnings = append(p.warnings, WarnLooseMode)
		}
	}
	sortItems(p.items)
	if views == nil {
		views, commands = []Change{}, []string{}
	}
	return changePlan{changes: changes, views: views, commands: commands,
		findings: boundFindings(p.items, findingsBytes), warnings: p.warnings, releasable: releasable}
}
