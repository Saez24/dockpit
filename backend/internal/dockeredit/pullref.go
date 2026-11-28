package dockeredit

import (
	"regexp"
	"slices"
	"strings"
)

// Violation codes of the image pull reference (image-pull spec §4.1). They
// are reported at path "ref".
const (
	CodeRefInvalid         = "ref_invalid"
	CodeRefTagRequired     = "ref_tag_required"
	CodeRegistryNotAllowed = "registry_not_allowed"
)

// PullRefPath is the violation path of every pull reference finding.
const PullRefPath = "ref"

// DockerHub is the canonical domain of Docker Hub.
const DockerHub = "docker.io"

// reDockerParam is the character set every value placed into a Docker pull
// URL must match right before the URL is built (image-pull spec §3, IP-4).
var reDockerParam = regexp.MustCompile(`^[a-z0-9._/:@-]+$`)

// SafeDockerParam reports whether v may be placed into a Docker pull URL:
// only [a-z0-9._/:@-] and no "..". [NormalizePullRef] only returns values
// that pass; the URL builders check again (IP-4).
func SafeDockerParam(v string) bool {
	return len(v) <= maxImageRef && reDockerParam.MatchString(v) && !strings.Contains(v, "..")
}

// PullRef is a normalised image reference for a pull (image-pull spec §4.1).
type PullRef struct {
	// Canonical is <domain>/<path>[:<tag>][@<digest>].
	Canonical string
	// Domain is the lowercase registry domain, docker.io for Docker Hub.
	Domain string
	// Path is the repository path, with library/ for official Hub images.
	Path string
	// Tag and Digest are as given; at least one is set.
	Tag    string
	Digest string
	// FromImage is the fromImage parameter: <domain>/<path>, never with a
	// tag or digest.
	FromImage string
	// DockerTag is the tag parameter: the digest if set, otherwise the tag.
	// It is never empty (an empty tag pulls all tags).
	DockerTag string
	// PinnedByDigest reports that a digest is set; a tag next to it is not
	// pulled and not set (F-3).
	PinnedByDigest bool
}

// NormalizePullRef parses ref, normalises it and checks it against the
// allowed registries (image-pull spec §4.1). On any violation the returned
// PullRef is the zero value and exactly one violation at path "ref" is
// returned: ref_invalid, ref_tag_required or registry_not_allowed.
//
// Deviations from distribution/reference (IP-3, IP-13): a first component
// with uppercase letters but without "." or ":" is ref_invalid instead of a
// domain; bracketed IPv6 literals are ref_invalid. Uppercase tags and ".."
// in a tag are ref_invalid too, because every Docker URL value must match
// [SafeDockerParam] (IP-4).
func NormalizePullRef(ref string, registries []string) (PullRef, []Violation) {
	fail := func(code string) (PullRef, []Violation) {
		return PullRef{}, []Violation{violation(code, PullRefPath)}
	}
	p, code := parsePullRef(ref)
	if code != "" {
		return fail(code)
	}
	if !slices.Contains(registries, p.Domain) {
		return fail(CodeRegistryNotAllowed)
	}
	// Invariant (IP-3): parsing the canonical form again yields the same
	// domain, fromImage and tag. A mismatch means the normalisation could
	// be steered to another registry; never pull then.
	again, code := parsePullRef(p.Canonical)
	if code != "" || again != p {
		return fail(CodeRegistryNotAllowed)
	}
	return p, nil
}

// ParsePullRef normalises ref like [NormalizePullRef] without the registry
// check. It returns the violation code or "" (used to compare RepoDigests).
func ParsePullRef(ref string) (PullRef, string) {
	return parsePullRef(ref)
}

// parsePullRef implements §4.1 steps 1-7 and the character set check. The
// code is "" on success.
func parsePullRef(ref string) (PullRef, string) {
	if len(ref) == 0 || len(ref) > maxImageRef || reImageID.MatchString(ref) || !reImageRef.MatchString(ref) {
		return PullRef{}, CodeRefInvalid
	}
	rest, digest, _ := strings.Cut(ref, "@")
	tag := ""
	if i := strings.LastIndexByte(rest, ':'); i >= 0 && !strings.Contains(rest[i:], "/") {
		rest, tag = rest[:i], rest[i+1:]
	}
	domain, path := DockerHub, rest
	if first, remainder, ok := strings.Cut(rest, "/"); ok {
		switch {
		case strings.ContainsAny(first, ".:") || first == "localhost":
			domain, path = strings.ToLower(first), remainder
		case strings.ToLower(first) != first:
			// distribution/reference would take "Foo" as a host (IP-3).
			return PullRef{}, CodeRefInvalid
		}
	}
	if strings.Contains(domain, ":") {
		return PullRef{}, CodeRegistryNotAllowed // policy entries never carry a port
	}
	if domain == "index.docker.io" {
		domain = DockerHub
	}
	if domain == DockerHub && !strings.Contains(path, "/") {
		path = "library/" + path
	}
	if tag == "" && digest == "" {
		return PullRef{}, CodeRefTagRequired
	}
	p := PullRef{Domain: domain, Path: path, Tag: tag, Digest: digest, FromImage: domain + "/" + path}
	p.Canonical = p.FromImage
	if tag != "" {
		p.Canonical += ":" + tag
	}
	p.DockerTag = tag
	if digest != "" {
		p.Canonical += "@" + digest
		p.DockerTag, p.PinnedByDigest = digest, true
	}
	if !SafeDockerParam(p.Canonical) || !SafeDockerParam(p.FromImage) || !SafeDockerParam(p.DockerTag) {
		return PullRef{}, CodeRefInvalid
	}
	return p, ""
}

// SanitizeRef returns ref for the audit log of a rejected pull (IP-11):
// every byte outside [a-z0-9._/:@-] becomes "?", cut to 255 bytes.
func SanitizeRef(ref string) string {
	if len(ref) > maxImageRef {
		ref = ref[:maxImageRef]
	}
	b := []byte(ref)
	for i, c := range b {
		if !(isLowerAlnum(c) || strings.IndexByte("._/:@-", c) >= 0) {
			b[i] = '?'
		}
	}
	return string(b)
}
