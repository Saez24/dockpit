package secretfolder

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The protocol between helper and folder worker (SF-16): the worker writes
// [workerReady], only then the helper sends the [workerPlan] on stdin and
// closes it, and the worker answers with one result line on stdout.
const workerReady = "ready\n"

// Results of a worker run. They are a hint for the cause only: the helper
// checks the state of the file system itself.
const (
	resultOK = "ok"
	// resultChanged: an object differs from the plan. In a forward run that
	// found it before the first change nothing was changed.
	resultChanged = "changed"
	resultFailed  = "failed"
)

var errProtocol = errors.New("worker protocol violated")

// resultLine is the only form of a result; the helper accepts nothing else.
func resultLine(result string) string { return `{"result":"` + result + `"}` + "\n" }

// readReady reads exactly the ready line from the output of the worker, which
// is untrusted. It never reads past it.
func readReady(r io.Reader) error {
	buf := make([]byte, len(workerReady))
	if _, err := io.ReadFull(r, buf); err != nil {
		return fmt.Errorf("read ready: %w", err)
	}
	if string(buf) != workerReady {
		return errProtocol
	}
	return nil
}

// readResult reads the rest of the output of the worker, which is untrusted,
// and returns its result. Without an error it has seen EOF; after an error
// the caller must not assume that, and none of the output goes into the error.
func readResult(r io.Reader) (string, error) {
	limit := len(resultLine(resultChanged)) // the longest one
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return "", fmt.Errorf("read result: %w", err)
	}
	for _, result := range []string{resultOK, resultChanged, resultFailed} {
		if bytes.Equal(data, []byte(resultLine(result))) {
			return result, nil
		}
	}
	return "", errProtocol
}

// decodeWorkerPlan reads the plan up to EOF, strictly, and validates it. A cut
// off plan is no JSON value, so it never leads to a change.
func decodeWorkerPlan(r io.Reader) (workerPlan, error) {
	var p workerPlan
	if err := dockeredit.DecodeStrict(r, maxPlanBytes, &p); err != nil {
		return workerPlan{}, fmt.Errorf("decode plan: %w", err)
	}
	if err := p.validate(); err != nil {
		return workerPlan{}, err
	}
	return p, nil
}

// validate reports whether p has the form [planChanges] produces: at most
// [maxChanges] changes, first the mkdirs of one chain down to the folder, then
// the chmods from the bottom up, no object twice.
func (p workerPlan) validate() error {
	switch {
	case !dockeredit.ValidSecretOwnerName(p.User):
		return errors.New("plan: invalid user")
	case p.UID < minUID || p.UID > maxUID:
		return errors.New("plan: invalid uid")
	case !ValidPath(p.Path):
		return errors.New("plan: invalid path")
	case len(p.Changes) == 0 || len(p.Changes) > maxChanges:
		return errors.New("plan: invalid number of changes")
	}
	seen := make(map[string]bool, len(p.Changes))
	var last *plannedChange
	for i := range p.Changes {
		ch := &p.Changes[i]
		if err := validChange(p.Path, *ch); err != nil {
			return fmt.Errorf("plan: change %d: %w", i, err)
		}
		name := string(ch.Name)
		if seen[name] {
			return fmt.Errorf("plan: change %d: object twice", i)
		}
		seen[name] = true
		ordered := true
		switch {
		case last == nil:
		case ch.Op == opMkdir:
			// Every mkdir is one level below the one before and carries the
			// same nearest existing parent.
			ordered = last.Op == opMkdir && path.Dir(name) == string(last.Name) &&
				ch.Dev == last.Dev && ch.Ino == last.Ino && ch.OldMode == last.OldMode
		case last.Op == opChmod:
			ordered = depth(last.Name) >= depth(ch.Name)
		case string(last.Name) != p.Path:
			ordered = false // the chain of mkdirs ends at the folder
		}
		if !ordered {
			return fmt.Errorf("plan: change %d: out of order", i)
		}
		last = ch
	}
	if last.Op == opMkdir && string(last.Name) != p.Path {
		return errors.New("plan: mkdir chain does not reach the folder")
	}
	return nil
}

// validChange checks one change of the folder at folder, on its own: the name
// is relative, clean and in the chain or the folder, and only mode bits are
// removed (SF-6), none of the owner and no special bit (SF-22). Above the
// folder only write bits of group and others go (spec §7.3).
func validChange(folder string, ch plannedChange) error {
	name := string(ch.Name)
	if len(name) == 0 || len(name) > maxNameLen || strings.IndexByte(name, 0) >= 0 ||
		path.Clean(name) != name || !filepath.IsLocal(name) {
		return errors.New("invalid name")
	}
	inFolder := name == folder || strings.HasPrefix(name, folder+"/")
	above := name == "." || strings.HasPrefix(folder, name+"/")
	if !inFolder && !above || inFolder && depth(ch.Name)-depth([]byte(folder)) > maxDepth {
		return errors.New("name outside chain and folder")
	}
	if ch.OldMode&^0o7777 != 0 {
		return errors.New("invalid old mode")
	}
	switch ch.Op {
	case opMkdir:
		// OldMode is the mode of the existing parent: writable for its owner
		// and not passing setgid on.
		if name == "." || inFolder && name != folder || ch.NewMode != newDirMode || ch.OldMode&0o200 == 0 || ch.OldMode&syscall.S_ISGID != 0 {
			return errors.New("invalid mkdir")
		}
	case opChmod:
		removable := uint32(0o077)
		if !inFolder {
			removable = 0o022
		}
		if ch.OldMode&specialBits != 0 || ch.NewMode&^ch.OldMode != 0 || ch.NewMode == ch.OldMode ||
			(ch.OldMode&^ch.NewMode)&^removable != 0 {
			return errors.New("invalid chmod")
		}
	default:
		return errors.New("invalid operation")
	}
	return nil
}
