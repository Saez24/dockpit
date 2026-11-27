package dockeredit

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Limits for reading a mountinfo file (spec §3, M6).
const (
	maxMountinfoSize  = 4 << 20
	maxMountinfoLines = 20000
	maxMountinfoLine  = 256 << 10
)

// ErrMountinfo reports an unparsable or oversized mountinfo (fail closed).
var ErrMountinfo = errors.New("invalid mountinfo")

var netnsRoot = regexp.MustCompile(`^net:\[[0-9]+\]$`)

// MountEntry is one line of /proc/<pid>/mountinfo with decoded escapes.
type MountEntry struct {
	ID, ParentID int
	Major, Minor uint32
	Root         string // absolute file system path or an opaque nsfs network namespace name
	MountPoint   string
	Options      string
	Optional     []string
	FSType       string
	Source       string
	SuperOptions string
}

// Identity identifies a file system location independent of where it is
// mounted: device major:minor plus the path below that file system's root
// (spec §5.2, Elena B1).
type Identity struct {
	Major, Minor uint32
	Root         string
}

func (id Identity) String() string { return fmt.Sprintf("%d:%d %s", id.Major, id.Minor, id.Root) }

// rootKey identifies the topmost "/" mount of a mount namespace for the C2
// comparison (spec §5.2, N1). Mount IDs come from one system-wide IDA
// (mnt_alloc_id), so two namespaces never share an ID; Root and
// Major:Minor additionally catch a chroot inside the same namespace.
// ParentID is deliberately left out.
type rootKey struct {
	ID           int
	Major, Minor uint32
	Root         string
}

// rootMountKey returns the key of the topmost "/" mount in es: of all
// entries mounted on "/", the only one whose ID is no other candidate's
// ParentID. Line order does not matter. No candidate or more than one
// topmost candidate yields ok=false so the caller fails closed.
func rootMountKey(es []MountEntry) (rootKey, bool) {
	var cands []MountEntry
	for _, e := range es {
		if e.MountPoint == "/" {
			cands = append(cands, e)
		}
	}
	var top []MountEntry
	for i, c := range cands {
		covered := false
		for j, o := range cands {
			if i != j && o.ParentID == c.ID {
				covered = true
				break
			}
		}
		if !covered {
			top = append(top, c)
		}
	}
	if len(top) != 1 {
		return rootKey{}, false
	}
	t := top[0]
	return rootKey{ID: t.ID, Major: t.Major, Minor: t.Minor, Root: t.Root}, true
}

// ParseMountinfo reads a whole mountinfo file. More than 4 MiB or 20 000
// lines fail closed.
func ParseMountinfo(r io.Reader) ([]MountEntry, error) {
	lr := &io.LimitedReader{R: r, N: maxMountinfoSize + 1}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 0, 64<<10), maxMountinfoLine)
	sc.Split(splitLF)
	var out []MountEntry
	for sc.Scan() {
		if len(out) >= maxMountinfoLines {
			return nil, fmt.Errorf("%w: more than %d lines", ErrMountinfo, maxMountinfoLines)
		}
		e, err := ParseMountinfoLine(sc.Text())
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMountinfo, err)
	}
	if lr.N <= 0 {
		return nil, fmt.Errorf("%w: larger than %d bytes", ErrMountinfo, maxMountinfoSize)
	}
	return out, nil
}

// splitLF splits on '\n' only. bufio.ScanLines would also drop a trailing
// '\r', which the kernel never escapes, so fields would silently change.
func splitLF(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// ParseMountinfoLine parses one mountinfo line:
//
//	36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3 /dev/root rw,errors=continue
//
// The optional fields run up to the single "-" separator.
func ParseMountinfoLine(line string) (MountEntry, error) {
	f := strings.Split(line, " ")
	sep := -1
	for i := 6; i < len(f); i++ {
		if f[i] == "-" {
			sep = i
			break
		}
	}
	if sep < 0 || len(f) != sep+4 {
		return MountEntry{}, fmt.Errorf("%w: field layout", ErrMountinfo)
	}
	var e MountEntry
	var err error
	if e.ID, err = parseNonNeg(f[0]); err != nil {
		return MountEntry{}, err
	}
	if e.ParentID, err = parseNonNeg(f[1]); err != nil {
		return MountEntry{}, err
	}
	maj, min, ok := strings.Cut(f[2], ":")
	if !ok {
		return MountEntry{}, fmt.Errorf("%w: major:minor", ErrMountinfo)
	}
	mj, err1 := strconv.ParseUint(maj, 10, 32)
	mn, err2 := strconv.ParseUint(min, 10, 32)
	if err1 != nil || err2 != nil || maj != strconv.FormatUint(mj, 10) || min != strconv.FormatUint(mn, 10) {
		return MountEntry{}, fmt.Errorf("%w: major:minor", ErrMountinfo)
	}
	e.Major, e.Minor = uint32(mj), uint32(mn)
	dec := []*string{&e.Root, &e.MountPoint, &e.Options}
	for i, dst := range dec {
		if *dst, err = unescapeMountinfo(f[3+i]); err != nil {
			return MountEntry{}, err
		}
	}
	for _, o := range f[6:sep] {
		s, err := unescapeMountinfo(o)
		if err != nil {
			return MountEntry{}, err
		}
		e.Optional = append(e.Optional, s)
	}
	for i, dst := range []*string{&e.FSType, &e.Source, &e.SuperOptions} {
		if *dst, err = unescapeMountinfo(f[sep+1+i]); err != nil {
			return MountEntry{}, err
		}
	}
	// Network namespace mounts report a kernel namespace name in the root
	// field. Keep it intact for mount table comparisons and nsfs policy checks.
	if !path.IsAbs(e.MountPoint) ||
		(!path.IsAbs(e.Root) && (e.FSType != "nsfs" || !netnsRoot.MatchString(e.Root))) {
		return MountEntry{}, fmt.Errorf("%w: relative path", ErrMountinfo)
	}
	return e, nil
}

func parseNonNeg(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || strconv.Itoa(n) != s {
		return 0, fmt.Errorf("%w: mount id", ErrMountinfo)
	}
	return n, nil
}

// unescapeMountinfo decodes the kernel's octal escapes (\040 space, \011
// tab, \012 newline, \134 backslash and any other \ooo).
func unescapeMountinfo(s string) (string, error) {
	if !strings.Contains(s, `\`) {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+4 > len(s) {
			return "", fmt.Errorf("%w: truncated escape", ErrMountinfo)
		}
		v, err := strconv.ParseUint(s[i+1:i+4], 8, 8)
		if err != nil || !allOf(s[i+1:i+4], func(c byte) bool { return c >= '0' && c <= '7' }) {
			return "", fmt.Errorf("%w: bad escape", ErrMountinfo)
		}
		b.WriteByte(byte(v))
		i += 3
	}
	return b.String(), nil
}

// escapeMountinfo is the inverse of unescapeMountinfo for the characters the
// kernel escapes.
func escapeMountinfo(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case ' ', '\t', '\n', '\\':
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// FormatMountinfoLine renders e in mountinfo syntax. It exists for the
// round-trip fuzz test and for fixtures.
func FormatMountinfoLine(e MountEntry) string {
	parts := []string{
		strconv.Itoa(e.ID), strconv.Itoa(e.ParentID),
		fmt.Sprintf("%d:%d", e.Major, e.Minor),
		escapeMountinfo(e.Root), escapeMountinfo(e.MountPoint), escapeMountinfo(e.Options),
	}
	for _, o := range e.Optional {
		if o == "-" { // a bare "-" would read as the separator
			o = `\055`
			parts = append(parts, o)
			continue
		}
		parts = append(parts, escapeMountinfo(o))
	}
	parts = append(parts, "-", escapeMountinfo(e.FSType), escapeMountinfo(e.Source), escapeMountinfo(e.SuperOptions))
	return strings.Join(parts, " ")
}

// MountTable is a parsed mountinfo with lookup helpers. Indexes are built
// once in NewMountTable so lookups stay cheap on 20 000-line tables.
type MountTable struct {
	entries  []MountEntry
	byID     map[int]int
	children map[int][]int // parent mount ID -> entry indexes, file order
	root     int           // index of the namespace root mount, -1 if none
}

// NewMountTable indexes entries.
func NewMountTable(entries []MountEntry) *MountTable {
	t := &MountTable{entries: entries, byID: make(map[int]int, len(entries)), children: map[int][]int{}, root: -1}
	for i, e := range entries {
		t.byID[e.ID] = i
	}
	for i, e := range entries {
		if e.ParentID != e.ID {
			t.children[e.ParentID] = append(t.children[e.ParentID], i)
		}
		if t.root < 0 && e.MountPoint == "/" {
			if _, inTable := t.byID[e.ParentID]; !inTable || e.ParentID == e.ID {
				t.root = i
			}
		}
	}
	return t
}

// ByID returns the entry with mount ID id.
func (t *MountTable) ByID(id int) (MountEntry, bool) {
	i, ok := t.byID[id]
	if !ok {
		return MountEntry{}, false
	}
	return t.entries[i], true
}

// Entries returns all entries in file order.
func (t *MountTable) Entries() []MountEntry { return t.entries }

// stackTop follows mounts stacked on the same mount point: a mount placed on
// top of cur at the same point has cur as its parent. Cycles (only possible
// in forged input) end the walk.
func (t *MountTable) stackTop(cur MountEntry) MountEntry {
	seen := map[int]bool{cur.ID: true}
	for {
		next, ok := t.child(cur.ID, cur.MountPoint)
		if !ok || seen[next.ID] {
			return cur
		}
		seen[next.ID] = true
		cur = next
	}
}

// child returns the last mount whose parent is parent and whose mount point
// is mp (the later one is on top).
func (t *MountTable) child(parent int, mp string) (MountEntry, bool) {
	kids := t.children[parent]
	for i := len(kids) - 1; i >= 0; i-- {
		if e := t.entries[kids[i]]; e.MountPoint == mp {
			return e, true
		}
	}
	return MountEntry{}, false
}

// MountFor resolves the mount that is visible at the clean absolute path p,
// walking the mount tree from the namespace root component by component.
func (t *MountTable) MountFor(p string) (MountEntry, bool) {
	if t.root < 0 {
		return MountEntry{}, false
	}
	cur := t.stackTop(t.entries[t.root])
	if p == "/" {
		return cur, true
	}
	end := 0
	for end < len(p) {
		next := strings.IndexByte(p[end+1:], '/')
		if next < 0 {
			end = len(p)
		} else {
			end += 1 + next
		}
		if m, ok := t.child(cur.ID, p[:end]); ok {
			cur = t.stackTop(m)
		}
	}
	return cur, true
}

// IdentityOf derives the identity of the clean absolute path p lexically:
// major:minor of the visible mount and its root joined with the rest of p.
// This is only valid for paths proven free of symlinks (rule 3).
func (t *MountTable) IdentityOf(p string) (Identity, bool) {
	m, ok := t.MountFor(p)
	if !ok {
		return Identity{}, false
	}
	return identityIn(m, p), true
}

func identityIn(m MountEntry, p string) Identity {
	rel := strings.TrimPrefix(p, m.MountPoint)
	if m.MountPoint == "/" {
		rel = p
	}
	return Identity{Major: m.Major, Minor: m.Minor, Root: path.Join(m.Root, "/"+rel)}
}

// Submounts returns every entry whose mount point lies strictly below p,
// including hidden ones (conservative for rbind).
func (t *MountTable) Submounts(p string) []MountEntry {
	var out []MountEntry
	for _, e := range t.entries {
		if e.MountPoint != p && underPath(e.MountPoint, p) {
			out = append(out, e)
		}
	}
	return out
}

// Identity returns the identity of the mount's own root.
func (e MountEntry) Identity() Identity {
	return Identity{Major: e.Major, Minor: e.Minor, Root: e.Root}
}

// sameDev reports whether a and b are on the same device.
func sameDev(a, b Identity) bool { return a.Major == b.Major && a.Minor == b.Minor }

// Overlaps reports whether a and b are on the same device and one root path
// equals or contains the other, compared component-wise.
func Overlaps(a, b Identity) bool {
	return sameDev(a, b) && (underPath(a.Root, b.Root) || underPath(b.Root, a.Root))
}

// contains reports whether a equals b or lies above it.
func contains(a, b Identity) bool { return sameDev(a, b) && underPath(b.Root, a.Root) }
