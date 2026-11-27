package dockeredit

import (
	"regexp"
	"strings"
)

// reImageRef is the simplified reference grammar of distribution/reference
// from spec §4 (domain[:port]/path[:tag][@sha256:digest]).
var reImageRef = regexp.MustCompile(`^(?:(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)*(?::[0-9]{1,5})?)/)?` +
	`[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*` +
	`(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[a-f0-9]{64})?$`)

var reImageID = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// ValidImageRef reports whether ref is an image reference per spec §4 or a
// plain image ID "sha256:<64 hex>". The total length is at most 255.
func ValidImageRef(ref string) bool {
	if len(ref) == 0 || len(ref) > maxImageRef {
		return false
	}
	return reImageID.MatchString(ref) || reImageRef.MatchString(ref)
}

// refByHand is an independent, hand-written implementation of the same
// grammar. It exists only as the reference for FuzzImageRef so a regexp
// mistake shows up as a disagreement.
func refByHand(ref string) bool {
	if len(ref) == 0 || len(ref) > maxImageRef {
		return false
	}
	if id, ok := strings.CutPrefix(ref, "sha256:"); ok && len(id) == 64 && allOf(id, isLowerHex) {
		return true
	}
	rest := ref
	if i := strings.Index(rest, "@"); i >= 0 {
		d, ok := strings.CutPrefix(rest[i+1:], "sha256:")
		if !ok || len(d) != 64 || !allOf(d, isLowerHex) {
			return false
		}
		rest = rest[:i]
	}
	// A tag is the part after the last ':' if no '/' follows it.
	if i := strings.LastIndex(rest, ":"); i >= 0 && !strings.Contains(rest[i:], "/") {
		tag := rest[i+1:]
		if !validTag(tag) {
			return false
		}
		rest = rest[:i]
	}
	comps := strings.Split(rest, "/")
	// The first component is a domain only when more components follow and it
	// does not parse as a path component; try both readings like the regexp.
	if allPathComps(comps) {
		return true
	}
	return len(comps) > 1 && validDomainPort(comps[0]) && allPathComps(comps[1:])
}

func validTag(t string) bool {
	if len(t) == 0 || len(t) > 128 {
		return false
	}
	first := t[0]
	if !(isAlnum(first) || first == '_') {
		return false
	}
	return allOf(t, func(c byte) bool { return isAlnum(c) || c == '_' || c == '.' || c == '-' })
}

func allPathComps(cs []string) bool {
	for _, c := range cs {
		if !validPathComp(c) {
			return false
		}
	}
	return len(cs) > 0
}

// validPathComp: [a-z0-9]+ ( ( "." | "_" | "__" | "-"+ ) [a-z0-9]+ )*
func validPathComp(c string) bool {
	i, n := 0, len(c)
	alnumRun := func() bool {
		s := i
		for i < n && (isLowerAlnum(c[i])) {
			i++
		}
		return i > s
	}
	if !alnumRun() {
		return false
	}
	for i < n {
		switch {
		case c[i] == '.':
			i++
		case c[i] == '_':
			i++
			if i < n && c[i] == '_' {
				i++
			}
		case c[i] == '-':
			for i < n && c[i] == '-' {
				i++
			}
		default:
			return false
		}
		if !alnumRun() {
			return false
		}
	}
	return true
}

func validDomainPort(d string) bool {
	host := d
	if i := strings.LastIndex(d, ":"); i >= 0 {
		port := d[i+1:]
		if len(port) < 1 || len(port) > 5 || !allOf(port, isDigit) {
			return false
		}
		host = d[:i]
	}
	if host == "" {
		return false
	}
	for l := range strings.SplitSeq(host, ".") {
		if l == "" || !isAlnum(l[0]) || !isAlnum(l[len(l)-1]) {
			return false
		}
		if !allOf(l, func(c byte) bool { return isAlnum(c) || c == '-' }) {
			return false
		}
	}
	return true
}

func allOf(s string, f func(byte) bool) bool {
	for i := 0; i < len(s); i++ {
		if !f(s[i]) {
			return false
		}
	}
	return true
}

func isDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isLowerHex(c byte) bool   { return isDigit(c) || (c >= 'a' && c <= 'f') }
func isLowerAlnum(c byte) bool { return isDigit(c) || (c >= 'a' && c <= 'z') }
func isAlnum(c byte) bool      { return isLowerAlnum(c) || (c >= 'A' && c <= 'Z') }
