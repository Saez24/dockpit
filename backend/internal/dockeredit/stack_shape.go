package dockeredit

import (
	"maps"
	"slices"
)

// ValidateStackShape checks syntax and the hard deny lists without host
// policy or state. Before use, the helper must still run the policy and host
// checks in the preview and apply paths.
func ValidateStackShape(s *EditSpec) []Violation {
	pol := &Policy{
		AllowHostNetwork:   true,
		AllowCapAdd:        slices.Collect(maps.Keys(AllowableCaps)),
		AllowDevices:       AllowableDevices,
		AllowLabelPrefixes: PrivilegedLabelPrefixes,
	}
	return Validate(s, ValidateContext{Policy: pol})
}

// ValidateStackLabels checks labels independently of a service. The helper
// must still check its host policy before writing project resources.
func ValidateStackLabels(labels map[string]string) []Violation {
	v := &validator{}
	v.labels(labels, &Policy{AllowLabelPrefixes: PrivilegedLabelPrefixes})
	return exempt(&baseline{}, v.out)
}

// StackBindDenied reports whether a lexical bind overlaps a compiled deny path.
// Bind identity, symlinks and host policy still need the full host check.
func StackBindDenied(source string) bool {
	if source == "/" || source == "/home" {
		return true
	}
	return slices.ContainsFunc(hardDenyFull, func(denied string) bool {
		return underPath(source, denied) || underPath(denied, source)
	})
}
