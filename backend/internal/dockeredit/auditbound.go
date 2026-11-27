package dockeredit

import "strings"

// Audit limits of one edit event (A2). Everything beyond the count limits
// is only counted in the matching *Dropped field.
const (
	// MaxAuditPaths bounds AuditEvent.Paths; the rest is counted in
	// AuditEvent.PathsDropped.
	MaxAuditPaths = 256
	// MaxAuditCodes bounds AuditEvent.Codes; the rest is counted in
	// AuditEvent.CodesDropped.
	MaxAuditCodes = 256

	// maxAuditValueLen bounds each old and new value in AuditEvent.Values.
	maxAuditValueLen = 1024
	// maxAuditCodeLen bounds each code. Codes are short constants, but an
	// event received from the helper is not trusted to keep them short.
	maxAuditCodeLen = 64
	// maxAuditDropped saturates a received *Dropped counter before the
	// local count is added, so the sum cannot overflow.
	maxAuditDropped = 1 << 20
)

// Bound applies the audit limits to ev in place. It is the single place
// where an edit event is bounded; the helper calls it on every event it
// returns or audits, dockpitd again in its audit sink because it keeps its
// own limits.
//
//   - Paths: invalid UTF-8 replaced, each path cut to 1024 bytes at a rune
//     boundary, empty and duplicate paths skipped, at most [MaxAuditPaths]
//     kept; the distinct paths left out are added to PathsDropped.
//   - Values: an entry is kept only if its key is literally one of the
//     original Paths and was kept unchanged. A path that was cut or left
//     out loses its values, so a value is never attributed to a different
//     (shortened) path. Keys whose values must not be audited
//     ([AuditValue], including every [Sensitive] path) are removed as well.
//     Old and new value are cut to 1024 bytes of valid UTF-8. A nil map
//     stays nil.
//   - Codes: like Paths, at most [MaxAuditCodes] distinct codes of at most
//     64 bytes; the rest is added to CodesDropped. Codes keep their own
//     counter because they are a different dimension than paths.
//   - AdjustmentPaths: bounded by [AuditPaths]; the rest is added to
//     AdjustmentsDropped.
//
// Received counters are clamped to [0, 1<<20] before the local count is
// added. Bound never modifies the backing arrays or maps it got, so a
// value copy of an event can be bounded without affecting the original.
func (ev *AuditEvent) Bound() {
	var dropped int
	raw := ev.Paths
	ev.Paths, dropped = boundStrings(raw, MaxAuditPaths, maxPathLen)
	ev.PathsDropped = saturate(ev.PathsDropped) + dropped
	ev.Values = boundValues(ev.Values, raw, ev.Paths)

	ev.Codes, dropped = boundStrings(ev.Codes, MaxAuditCodes, maxAuditCodeLen)
	ev.CodesDropped = saturate(ev.CodesDropped) + dropped

	ev.AdjustmentPaths, dropped = AuditPaths(ev.AdjustmentPaths)
	ev.AdjustmentsDropped = saturate(ev.AdjustmentsDropped) + dropped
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
func boundValues(values map[string][2]string, raw, kept []string) map[string][2]string {
	if values == nil {
		return nil
	}
	keptSet := make(map[string]struct{}, len(kept))
	for _, p := range kept {
		keptSet[p] = struct{}{}
	}
	exact := make(map[string]struct{}, len(kept))
	for _, p := range raw {
		if _, ok := keptSet[p]; ok {
			exact[p] = struct{}{}
		}
	}
	out := make(map[string][2]string, min(len(values), len(exact)))
	for k, v := range values {
		if _, ok := exact[k]; !ok {
			continue
		}
		if !AuditValue(Change{Path: k, Sensitive: Sensitive(k)}) {
			continue
		}
		out[k] = [2]string{clean(v[0], maxAuditValueLen), clean(v[1], maxAuditValueLen)}
	}
	return out
}

// clean replaces invalid UTF-8 in s and cuts it to n bytes at a rune
// boundary.
func clean(s string, n int) string {
	return truncateUTF8(strings.ToValidUTF8(s, "�"), n)
}

// saturate clamps a received counter to [0, maxAuditDropped].
func saturate(n int) int {
	return min(max(n, 0), maxAuditDropped)
}
