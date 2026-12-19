package updatecheck

import (
	"regexp"
	"slices"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

var (
	reContainerID   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	reContainerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
)

// Valid reports whether l lies within the schema of docker.update.list: every
// string from a fixed catalogue or a validated form, every list bounded.
// dockpitd rejects a helper answer that does not (fail closed).
func (l *List) Valid() bool {
	switch l.Reason {
	case "", ReasonNotConfigured, ReasonNoRegistries, ReasonUnavailable:
	default:
		return false
	}
	if l.Enabled != (l.Reason == "") || len(l.Containers) > maxContainers {
		return false
	}
	return !slices.ContainsFunc(l.Containers, func(c Container) bool { return !c.valid() })
}

func (c Container) valid() bool {
	switch c.Status {
	case StatusCurrent, StatusUpdateAvailable, StatusPinned, StatusLocal, StatusNotAllowed,
		StatusUnsupportedRef, StatusUnmanagedCompose, StatusUnknown, StatusError:
	default:
		return false
	}
	switch c.Origin {
	case "", OriginPulled, OriginConsent:
	default:
		return false
	}
	if len(c.Hints) > 2 || slices.ContainsFunc(c.Hints, func(h string) bool { return h != HintTagMoved && h != HintTagIgnored }) {
		return false
	}
	return reContainerID.MatchString(c.ID) && reContainerName.MatchString(c.Name) &&
		(c.Stack == "" || dockeredit.ValidStackName(c.Stack)) &&
		(c.Service == "" || dockeredit.ValidComposeProject(c.Service)) &&
		(c.Ref == "" || dockeredit.ValidImageRef(c.Ref)) &&
		(c.Code == "" || c.Code == CodeOriginUnconfirmed || validCode(c.Code)) &&
		(c.RemoteDigest == "" || reDigest.MatchString(c.RemoteDigest))
}

// Valid reports whether r is a well-formed origins request: 1 to 32 distinct
// references that may appear in a Docker URL, and allowed set.
func (r OriginsRequest) Valid() bool {
	if r.Allowed == nil || len(r.Refs) == 0 || len(r.Refs) > maxOriginRefs {
		return false
	}
	for i, ref := range r.Refs {
		if !dockeredit.SafeDockerParam(ref) || slices.Contains(r.Refs[:i], ref) {
			return false
		}
	}
	return true
}
