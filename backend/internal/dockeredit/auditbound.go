package dockeredit

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Audit limits of one edit event (A2, A3). Everything beyond the count
// limits is only counted in the matching *Dropped field.
const (
	// MaxAuditPaths bounds AuditEvent.Paths; the rest is counted in
	// AuditEvent.PathsDropped.
	MaxAuditPaths = 256
	// MaxAuditCodes bounds AuditEvent.Codes; the rest is counted in
	// AuditEvent.CodesDropped. The catalogue has fewer than 64 distinct
	// codes, and codes are never cut for size (A3), so 128 codes of at most
	// maxAuditCodeLen bytes must fit into the line with every scalar at
	// its limit.
	MaxAuditCodes = 128
	// MaxAuditEventBytes bounds one encoded audit line of an edit event,
	// including the record envelope of the sink (time, event name, request
	// ID, field names, counters). journald splits lines above its LineMax
	// (48 KiB by default); 32 KiB leaves headroom (A3).
	MaxAuditEventBytes = 32 << 10

	// auditLineReserve is the part of MaxAuditEventBytes kept for what
	// [AuditEvent.encodedSize] does not count: time, field names,
	// separators, request ID, the event name prefix, counters and the
	// duration. The sinks' fixed part is about 600 bytes.
	auditLineReserve = 1 << 10

	// maxAuditValueLen bounds each old and new value in AuditEvent.Values.
	maxAuditValueLen = 1024
	// maxAuditCodeLen bounds each code. Codes are short constants, but an
	// event received from the helper is not trusted to keep them short.
	maxAuditCodeLen = 64
	// maxAuditDropped saturates the *Dropped counters, so a received
	// counter cannot overflow when the local count is added.
	maxAuditDropped = 1 << 20

	// Scalar limits (A3, Elena L-2), in bytes of valid UTF-8. They lie
	// well above what the helper produces: operation, outcome, step and
	// note are constants, IDs are 64 hex digits (image IDs with "sha256:"),
	// job IDs 22 characters, users at most 32 bytes, image references at
	// most 255 bytes plus digest.
	maxAuditKeywordLen = 32  // Operation, Outcome
	maxAuditUserLen    = 64  // User, TriggerUser
	maxAuditIDLen      = 128 // ContainerID, NewID, JobID, ImageIDOld, ImageIDNew
	maxAuditStepLen    = 64  // Step
	maxAuditNoteLen    = 128 // Note (comma-separated constants)
	maxAuditNameLen    = 256 // Name, BackupName
	maxAuditImageLen   = 512 // ImageOld, ImageNew, Ref

	// Label keys and env names of a new image.
	maxAuditListed     = 64
	maxAuditListedSize = 128
	// Warnings, hints and changed image fields are fixed constants.
	maxAuditConstants = 16
)

// Bound applies the audit limits to ev in place. It is the single place
// where an edit event is bounded; the helper calls it on every event it
// returns or audits (its audit sink and the envelope to dockpitd included),
// dockpitd again in its audit sink because it keeps its own limits.
//
//   - Scalars: invalid UTF-8 replaced, each field cut at a rune boundary
//     to its limit (32 bytes for Operation and Outcome, 64 for User,
//     TriggerUser and Step, 128 for the IDs and Note, 256 for Name and
//     BackupName, 512 for the image references).
//   - Paths: invalid UTF-8 replaced, each path cut to 1024 bytes at a rune
//     boundary, empty and duplicate paths skipped, at most [MaxAuditPaths]
//     kept; the distinct paths left out are added to PathsDropped.
//   - Values: an entry is kept only if its key is literally one of the
//     original Paths and was kept unchanged. A path that was cut or left
//     out loses its values, so a value is never attributed to a different
//     (shortened) path. Keys whose values must not be audited
//     ([AuditValue], including every [Sensitive] path) are removed as well.
//     Old and new value are cut to 1024 bytes of valid UTF-8. A nil map
//     stays nil. Auditable values lost because their (valid UTF-8) path
//     was cut or left out are added to ValuesDropped; values removed on
//     purpose or with a key that is no path of the event are not.
//   - Codes: every character outside [A-Za-z0-9_.:-] becomes '_' (codes
//     are identifiers, and this keeps them free of JSON escapes), then
//     like Paths at most [MaxAuditCodes] distinct codes of at most 64
//     bytes; the rest is added to CodesDropped. Codes keep their own
//     counter because they are a different dimension than paths.
//   - AdjustmentPaths: bounded by [AuditPaths]; the rest is added to
//     AdjustmentsDropped.
//   - Total size (A3): if the event could still encode to more than
//     [MaxAuditEventBytes], Bound drops Values entries from the end in
//     sorted key order, then Paths from the end (with their values), then
//     AdjustmentPaths from the end, until it fits, and sets Truncated.
//     Dropped values and paths are added to ValuesDropped, PathsDropped
//     and AdjustmentsDropped.
//     Scalars and Codes are never dropped; their limits guarantee that
//     they fit on their own.
//
// The size is an upper bound of the encoded line of every sink: each
// string is counted as if every control character, '<', '>', '&', U+2028
// and U+2029 were escaped as \uXXXX, which covers both log/slog (no HTML
// escaping) and encoding/json.Marshal (HTML escaping, the helper's
// envelope). The trimming is linear in the size of the event.
//
// Counters are clamped to [0, 1<<20] and only grow by what this call drops;
// a bounded event drops nothing more. Bound is idempotent and never
// modifies the backing arrays or maps it got, so a value copy of an event
// can be bounded without affecting the original.
func (ev *AuditEvent) Bound() {
	ev.boundScalars()

	var dropped int
	raw := ev.Paths
	ev.Paths, dropped = boundStrings(raw, MaxAuditPaths, maxPathLen)
	ev.PathsDropped = addDropped(ev.PathsDropped, dropped)
	ev.Values, dropped = boundValues(ev.Values, raw, ev.Paths)
	ev.ValuesDropped = addDropped(ev.ValuesDropped, dropped)

	ev.Codes, dropped = boundStrings(codeChars(ev.Codes), MaxAuditCodes, maxAuditCodeLen)
	ev.CodesDropped = addDropped(ev.CodesDropped, dropped)

	ev.AdjustmentPaths, dropped = AuditPaths(ev.AdjustmentPaths)
	ev.AdjustmentsDropped = addDropped(ev.AdjustmentsDropped, dropped)

	ev.EnvFiles, dropped = boundStrings(ev.EnvFiles, MaxAuditPaths, maxPathLen)
	ev.EnvFilesDropped = addDropped(ev.EnvFilesDropped, dropped)
	ev.Folders, dropped = boundStrings(ev.Folders, MaxStackFolders, maxPathLen)
	ev.PathsDropped = addDropped(ev.PathsDropped, dropped)
	ev.EnvFilesRejected = addDropped(ev.EnvFilesRejected, 0)
	ev.EnvFilesSecret = addDropped(ev.EnvFilesSecret, 0)
	ev.ChangedFiles = addDropped(ev.ChangedFiles, 0)

	// Both lists hold fixed-size values and at most one entry per stored
	// release (16).
	ev.EnvFilesUI = addDropped(ev.EnvFilesUI, 0)
	if len(ev.EnvFolderIDs) > 16 {
		ev.EnvFolderIDs = ev.EnvFolderIDs[:16]
	}
	if len(ev.ReleasesInactive) > 16 {
		ev.ReleasesInactive = ev.ReleasesInactive[:16]
	}

	ev.Mounts, dropped = boundMounts(ev.Mounts)
	ev.MountsDropped = addDropped(ev.MountsDropped, dropped)

	ev.Warnings = boundList(codeChars(ev.Warnings), maxAuditConstants, maxAuditCodeLen)
	ev.Hints = boundList(codeChars(ev.Hints), maxAuditConstants, maxAuditCodeLen)
	ev.ImageFields = boundList(codeChars(ev.ImageFields), maxAuditConstants, maxAuditCodeLen)
	ev.LabelKeys = boundList(ev.LabelKeys, maxAuditListed, maxAuditListedSize)
	ev.EnvNames = boundList(ev.EnvNames, maxAuditListed, maxAuditListedSize)

	ev.fit(MaxAuditEventBytes - auditLineReserve)
}

// boundList is [boundStrings] without the dropped counter.
func boundList(in []string, maxN, maxLen int) []string {
	out, _ := boundStrings(in, maxN, maxLen)
	return out
}

// AuditMount is one mount of a removed container in the audit
// (container-remove spec §11, RM-17). Kind is bind, volume or anon; Source
// is the host path of a bind or the volume name.
type AuditMount struct {
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Target string `json:"target"`
}

// boundMounts bounds a mount list like Paths: Kind cut to 32 bytes, Source
// and Target to 1024 bytes of valid UTF-8, entries with an empty target and
// duplicates skipped, at most [MaxAuditPaths] kept. dropped counts the
// distinct entries left out. The result is a new slice; an empty result is
// nil.
func boundMounts(in []AuditMount) (kept []AuditMount, dropped int) {
	seen := make(map[AuditMount]struct{}, min(len(in), MaxAuditPaths))
	for _, m := range in {
		m = AuditMount{Kind: clean(m.Kind, maxAuditKeywordLen), Source: clean(m.Source, maxPathLen), Target: clean(m.Target, maxPathLen)}
		if m.Target == "" {
			continue
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		if len(kept) == MaxAuditPaths {
			dropped++
			continue
		}
		kept = append(kept, m)
	}
	return kept, dropped
}

// mountLen bounds the encoding of one mount, `{"kind":"","source":"","target":""},`.
func mountLen(m AuditMount) int {
	return len(`{"kind":,"source":,"target":},`) + jsonStringLen(m.Kind) + jsonStringLen(m.Source) + jsonStringLen(m.Target)
}

// boundScalars cuts every string field except the lists to its limit.
func (ev *AuditEvent) boundScalars() {
	for _, f := range [...]struct {
		s *string
		n int
	}{
		{&ev.Operation, maxAuditKeywordLen}, {&ev.Outcome, maxAuditKeywordLen}, {&ev.Kind, maxAuditKeywordLen},
		{&ev.Action, maxAuditKeywordLen}, {&ev.Severity, maxAuditKeywordLen},
		{&ev.DuplicateOfClaimed, maxAuditIDLen},
		{&ev.User, maxAuditUserLen}, {&ev.TriggerUser, maxAuditUserLen},
		{&ev.ContainerID, maxAuditIDLen}, {&ev.NewID, maxAuditIDLen}, {&ev.JobID, maxAuditIDLen},
		{&ev.ImageIDOld, maxAuditIDLen}, {&ev.ImageIDNew, maxAuditIDLen},
		{&ev.Step, maxAuditStepLen}, {&ev.Note, maxAuditNoteLen},
		{&ev.RequestID, maxAuditIDLen}, {&ev.Revision, 43}, {&ev.DeployedRevision, 43},
		{&ev.Name, maxAuditNameLen}, {&ev.BackupName, maxAuditNameLen},
		{&ev.ImageOld, maxAuditImageLen}, {&ev.ImageNew, maxAuditImageLen}, {&ev.Ref, maxAuditImageLen},
		{&ev.RemoteDigest, maxAuditIDLen}, {&ev.ImageIDTag, maxAuditIDLen},
		{&ev.ProjectDirectory, maxProjectDirectory}, {&ev.ProjectDirectoryOld, maxProjectDirectory},
		{&ev.DraftSavedBy, maxAuditUserLen},
	} {
		*f.s = clean(*f.s, f.n)
	}
}

// fit trims ev until its encoded size (see [AuditEvent.encodedSize]) is at
// most budget: Values from the end in sorted key order, then Paths from the
// end, then Mounts from the end, then AdjustmentPaths from the end. Every string is measured once. It
// relies on Bound having replaced Paths, Values and AdjustmentPaths by
// fresh copies, so it never touches the caller's backing arrays or map.
func (ev *AuditEvent) fit(budget int) {
	type entry struct {
		key  string
		size int
	}
	values := make([]entry, 0, len(ev.Values))
	size := ev.encodedSize()
	for k, v := range ev.Values {
		n := valueEntryLen(k, v)
		values = append(values, entry{k, n})
		size += n
	}
	if size <= budget {
		return
	}
	ev.Truncated = true
	slices.SortFunc(values, func(a, b entry) int { return strings.Compare(a.key, b.key) })
	for i := len(values) - 1; i >= 0 && size > budget; i-- {
		size -= values[i].size
		delete(ev.Values, values[i].key)
		ev.ValuesDropped = addDropped(ev.ValuesDropped, 1)
	}
	for n := len(ev.Paths); n > 0 && size > budget; n-- {
		p := ev.Paths[n-1]
		size -= jsonStringLen(p) + 1
		// Values are all gone before the first path is dropped; delete
		// anyway, so no value can outlive its path.
		if _, ok := ev.Values[p]; ok {
			delete(ev.Values, p)
			ev.ValuesDropped = addDropped(ev.ValuesDropped, 1)
		}
		ev.Paths = ev.Paths[:n-1]
		ev.PathsDropped = addDropped(ev.PathsDropped, 1)
	}
	for n := len(ev.Mounts); n > 0 && size > budget; n-- {
		size -= mountLen(ev.Mounts[n-1])
		ev.Mounts = ev.Mounts[:n-1]
		ev.MountsDropped = addDropped(ev.MountsDropped, 1)
	}
	for n := len(ev.EnvFiles); n > 0 && size > budget; n-- {
		size -= jsonStringLen(ev.EnvFiles[n-1]) + 1
		ev.EnvFiles = ev.EnvFiles[:n-1]
		ev.EnvFilesDropped = addDropped(ev.EnvFilesDropped, 1)
	}
	for n := len(ev.Folders); n > 0 && size > budget; n-- {
		size -= jsonStringLen(ev.Folders[n-1]) + 1
		ev.Folders = ev.Folders[:n-1]
		ev.PathsDropped = addDropped(ev.PathsDropped, 1)
	}
	for n := len(ev.AdjustmentPaths); n > 0 && size > budget; n-- {
		size -= jsonStringLen(ev.AdjustmentPaths[n-1]) + 1
		ev.AdjustmentPaths = ev.AdjustmentPaths[:n-1]
		ev.AdjustmentsDropped = addDropped(ev.AdjustmentsDropped, 1)
	}
	// Env names and label keys of a new image go last; Truncated says so.
	for _, list := range []*[]string{&ev.EnvNames, &ev.LabelKeys} {
		for n := len(*list); n > 0 && size > budget; n-- {
			size -= jsonStringLen((*list)[n-1]) + 1
			*list = (*list)[:n-1]
		}
		if len(*list) == 0 {
			*list = nil
		}
	}
	// boundStrings returns nil for an empty list; match it, so a second
	// Bound yields the same event.
	if len(ev.Paths) == 0 {
		ev.Paths = nil
	}
	if len(ev.AdjustmentPaths) == 0 {
		ev.AdjustmentPaths = nil
	}
	if len(ev.Mounts) == 0 {
		ev.Mounts = nil
	}
	if len(ev.Folders) == 0 {
		ev.Folders = nil
	}
	if len(ev.EnvFiles) == 0 {
		ev.EnvFiles = nil
	}
}

// encodedSize returns an upper bound of the encoded string values and lists
// of ev without the Values entries (see [valueEntryLen]); quotes, brackets
// and separators are included. Field names, numbers and the sink's record
// envelope are covered by auditLineReserve. Operation is counted twice
// because the sinks also put it into the event name.
func (ev *AuditEvent) encodedSize() int {
	n := 0
	for _, s := range [...]string{
		ev.Operation, ev.Operation, ev.Outcome, ev.User, ev.TriggerUser,
		ev.ContainerID, ev.NewID, ev.JobID, ev.ImageIDOld, ev.ImageIDNew,
		ev.Step, ev.Note, ev.Name, ev.BackupName, ev.ImageOld, ev.ImageNew,
		ev.Kind, ev.DuplicateOfClaimed, ev.Action, ev.Severity,
		ev.Ref, ev.RemoteDigest, ev.ImageIDTag,
		ev.ProjectDirectory, ev.ProjectDirectoryOld, ev.DraftSavedBy,
	} {
		n += jsonStringLen(s)
	}
	n += jsonListLen(ev.Paths) + jsonListLen(ev.Codes) + jsonListLen(ev.AdjustmentPaths) + jsonListLen(ev.EnvFiles) + jsonListLen(ev.Folders)
	n += jsonListLen(ev.Warnings) + jsonListLen(ev.Hints) + jsonListLen(ev.ImageFields) + jsonListLen(ev.LabelKeys) + jsonListLen(ev.EnvNames)
	n += len("null")
	for _, m := range ev.Mounts {
		n += mountLen(m)
	}
	return n + len("null") // Values: "null", "{}" or the braces around the entries
}

// jsonListLen bounds the encoding of a string list ("null" or "[...]").
func jsonListLen(l []string) int {
	n := len("null")
	for _, s := range l {
		n += jsonStringLen(s) + 1
	}
	return n
}

// valueEntryLen bounds the encoding of one Values entry, `"k":["o","n"],`.
func valueEntryLen(k string, v [2]string) int {
	return jsonStringLen(k) + len(`:[,],`) + jsonStringLen(v[0]) + jsonStringLen(v[1])
}

// jsonEscapedLen is the encoded length of each ASCII byte in the worst
// of encoding/json (with HTML escaping) and log/slog.
var jsonEscapedLen = func() (t [utf8.RuneSelf]uint8) {
	for b := range t {
		switch {
		case b == '"' || b == '\\' || b == '\n' || b == '\r' || b == '\t':
			t[b] = 2
		case b < 0x20 || b == '<' || b == '>' || b == '&':
			t[b] = 6 // \u00XX
		default:
			t[b] = 1
		}
	}
	return t
}()

// jsonStringLen returns an upper bound of the length of s as a quoted JSON
// string for encoding/json (with or without HTML escaping) and log/slog.
func jsonStringLen(s string) int {
	n := 2
	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			n += int(jsonEscapedLen[b])
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			n += 6 // \ufffd
		case r == '\u2028' || r == '\u2029':
			n += 6
		default:
			n += size
		}
		i += size
	}
	return n
}

// codeChars returns codes with every character outside [A-Za-z0-9_.:-]
// replaced by '_'. Invalid UTF-8 counts as one character per byte. The
// result is a new slice.
func codeChars(codes []string) []string {
	if codes == nil {
		return nil
	}
	out := make([]string, len(codes))
	for i, c := range codes {
		out[i] = strings.Map(func(r rune) rune {
			switch {
			case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9',
				r == '_', r == '.', r == ':', r == '-':
				return r
			}
			return '_'
		}, c)
	}
	return out
}

// boundStrings replaces invalid UTF-8, cuts each entry to maxLen bytes at a
// rune boundary, skips empty and duplicate entries (first occurrence wins)
// and keeps at most maxN. dropped counts the distinct entries left out by
// the count limit. The result is a new slice.
func boundStrings(in []string, maxN, maxLen int) (kept []string, dropped int) {
	seen := make(map[string]struct{}, min(len(in), maxN))
	for _, s := range in {
		s = clean(s, maxLen)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		if len(kept) == maxN {
			dropped++
			continue
		}
		kept = append(kept, s)
	}
	return kept, dropped
}

// boundValues returns the entries of values whose key is literally in raw
// and also in kept (that is, kept unchanged by [boundStrings]) and whose
// values may be audited, with each value cut to maxAuditValueLen bytes.
// dropped counts the auditable entries lost for size: the key is a
// non-empty valid UTF-8 path of raw that [boundStrings] cut or left out by
// the count limit. Entries removed on purpose ([AuditValue]), with a key
// that is no path of raw or with invalid UTF-8 are not counted.
func boundValues(values map[string][2]string, raw, kept []string) (out map[string][2]string, dropped int) {
	if values == nil {
		return nil, 0
	}
	keptSet := make(map[string]struct{}, len(kept))
	for _, p := range kept {
		keptSet[p] = struct{}{}
	}
	rawSet := make(map[string]struct{}, len(raw))
	exact := make(map[string]struct{}, len(kept))
	for _, p := range raw {
		rawSet[p] = struct{}{}
		if _, ok := keptSet[p]; ok {
			exact[p] = struct{}{}
		}
	}
	out = make(map[string][2]string, min(len(values), len(exact)))
	for k, v := range values {
		if !AuditValue(Change{Path: k, Sensitive: Sensitive(k)}) {
			continue
		}
		if _, ok := exact[k]; !ok {
			if _, inRaw := rawSet[k]; inRaw && k != "" && utf8.ValidString(k) {
				dropped++
			}
			continue
		}
		out[k] = [2]string{clean(v[0], maxAuditValueLen), clean(v[1], maxAuditValueLen)}
	}
	return out, dropped
}

// clean replaces invalid UTF-8 in s and cuts it to n bytes at a rune
// boundary.
func clean(s string, n int) string {
	return truncateUTF8(strings.ToValidUTF8(s, "�"), n)
}

// addDropped clamps the received counter n to [0, maxAuditDropped], adds
// the local count d and clamps the sum again, so bounding twice yields the
// same counter.
func addDropped(n, d int) int {
	return min(min(max(n, 0), maxAuditDropped)+max(d, 0), maxAuditDropped)
}
