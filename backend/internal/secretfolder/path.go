package secretfolder

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Limits of the path of a folder, relative to the home (spec §3, SF-10).
const (
	maxSegments = 8
	maxPathLen  = 255
)

// MaxConfirmName bounds confirmName: the longest valid path.
const MaxConfirmName = maxPathLen

// reSegment excludes a leading dot, so "..", ".ssh" and ".env" never match.
var reSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)

// ValidPath reports whether p has the form of a folder path relative to a
// home: 1 to 8 segments matching the segment pattern, at most 255 bytes, no
// leading or trailing slash. It says nothing about the file system.
func ValidPath(p string) bool {
	if len(p) > maxPathLen {
		return false
	}
	parts := strings.Split(p, "/")
	if len(parts) > maxSegments {
		return false
	}
	for _, s := range parts {
		if !reSegment.MatchString(s) {
			return false
		}
	}
	return true
}

// homeOf is the only home a releasing account may have.
func homeOf(name string) string { return "/home/" + name }

// validFolder reports whether rel below the home of name may be released at
// all (SF-10).
func validFolder(name, rel string) bool {
	return ValidPath(rel) && dockeredit.ValidSecretRoot(path.Join(homeOf(name), rel))
}

// overlaps reports whether one of the clean paths lies in the other or both
// are equal, compared by whole segments.
func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// display returns rel as shown to clients: unchanged if every segment matches
// the segment pattern, otherwise escaped to printable ASCII (spec §6.1).
func display(rel string) (shown string, safe bool) {
	if rel == "" || rel == "." {
		return rel, true
	}
	for s := range strings.SplitSeq(rel, "/") {
		if !reSegment.MatchString(s) {
			q := strconv.QuoteToASCII(rel)
			return q[1 : len(q)-1], false
		}
	}
	return rel, true
}

// clip shortens a shown (ASCII) path to MaxEntryLen, marked by "...". Only
// escaped or policy paths get that long, and no command is built from them.
func clip(shown string) string {
	if len(shown) <= MaxEntryLen {
		return shown
	}
	return shown[:MaxEntryLen-3] + "..."
}
