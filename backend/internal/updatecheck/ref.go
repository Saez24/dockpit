package updatecheck

import (
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// reference is the classification of Config.Image (spec §5.2).
type reference struct {
	// display is shown to clients; "" if the raw value is not a reference.
	display string
	// canonical is the key for dedupe, cache and origin; only set if status
	// is "".
	canonical string
	domain    string
	// repo is <domain>/<path>, set whenever the reference parses.
	repo   string
	status string // "", local, pinned, not_allowed or unsupported_ref
	hints  []string
}

// classifyRef applies the rules of spec §5.2 in order.
func classifyRef(raw string, registries []string) reference {
	var r reference
	if dockeredit.ValidImageRef(raw) {
		r.display = raw
	}
	if isImageID(raw) {
		r.status = StatusLocal
		return r
	}
	if name, _, pinned := strings.Cut(raw, "@sha256:"); pinned {
		r.status = StatusPinned
		if p, code := dockeredit.ParsePullRef(raw); code == "" {
			r.display = p.Canonical
		}
		if hasTag(name) {
			r.hints = []string{HintTagIgnored}
		}
		return r
	}
	full := raw
	if !hasTag(full) {
		full += ":latest"
	}
	p, vs := dockeredit.NormalizePullRef(full, registries)
	if len(vs) > 0 {
		r.status = StatusUnsupportedRef
		if vs[0].Code == dockeredit.CodeRegistryNotAllowed {
			r.status = StatusNotAllowed
		}
		return r
	}
	r.display, r.canonical, r.domain, r.repo = p.Canonical, p.Canonical, p.Domain, p.FromImage
	return r
}

// hasTag reports whether the last path component of ref carries a tag.
func hasTag(ref string) bool {
	return strings.Contains(ref[strings.LastIndexByte(ref, '/')+1:], ":")
}

// repoDigests returns the digests of the RepoDigests entries that belong to
// repo (spec §5.1: RD). Short and long Docker Hub spellings are equal.
func repoDigests(entries []string, repo string) []string {
	var out []string
	for _, e := range entries {
		p, code := dockeredit.ParsePullRef(e)
		if code == "" && p.FromImage == repo && p.Digest != "" && !slices.Contains(out, p.Digest) {
			out = append(out, p.Digest)
		}
	}
	return out
}

// isLocal is rule 4 of spec §5.3: no registry digest of the running image and
// none that the tag points to instead. Such a name is never sent out (CU-3).
func (o observed) isLocal() bool {
	return len(o.digestsC) == 0 && (o.tagID == o.imageID || len(o.digestsT) == 0)
}
