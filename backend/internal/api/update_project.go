package api

import (
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Limits of the update preview projection (container-update spec §7.2). The
// helper bounds the same lists and strings; anything beyond is rejected.
const (
	maxUpdateImageList   = 64  // entries of an image change, image volumes, shared tag
	maxUpdateImageString = 256 // one string of an image change
	maxUpdateWarnings    = 64
)

var errUpdateProjection = errors.New("helper update answer rejected")

func updateBad(field string) error { return fmt.Errorf("%w: field %s", errUpdateProjection, field) }

// updateWarnings are the warnings of the container update preview: those of
// edit plus the update warnings (§7.3).
var updateWarnings = setOf(
	dockeredit.WarnHostNetwork, dockeredit.WarnWritableHome, dockeredit.WarnWritableBind, dockeredit.WarnEntrypointCmd,
	dockeredit.WarnRollbackDataCompat, dockeredit.WarnSharedTag, dockeredit.WarnTagPointsElsewhere, dockeredit.WarnWritableLayer,
	dockeredit.WarnImageUserRoot, dockeredit.WarnImageNewPorts, dockeredit.WarnOriginUnverified,
)

// boundedStrings reports whether l has at most maxUpdateImageList entries of
// valid UTF-8 of at most n bytes. Image values may hold line breaks (a shell
// healthcheck), so control characters are left to the JSON encoding.
func boundedStrings(n int, lists ...[]string) bool {
	for _, l := range lists {
		if len(l) > maxUpdateImageList || slices.ContainsFunc(l, func(s string) bool { return len(s) > n || !utf8.ValidString(s) }) {
			return false
		}
	}
	return true
}

func checkImageChanges(c *dockeredit.ImageChanges) error {
	if u := c.User; u != nil && !boundedStrings(maxUpdateImageString, []string{u.Old, u.New}) {
		return updateBad("update.imageChanges.user")
	}
	for _, l := range []*dockeredit.ListChange{c.Entrypoint, c.Cmd, c.Healthcheck} {
		if l == nil {
			continue
		}
		if !boundedStrings(maxUpdateImageString, l.Old, l.New) {
			return updateBad("update.imageChanges.list")
		}
		nonNilSlice(&l.Old)
		nonNilSlice(&l.New)
	}
	for _, s := range []*dockeredit.SetChange{c.ExposedPorts, c.Volumes} {
		if s == nil {
			continue
		}
		if !boundedStrings(maxUpdateImageString, s.Added, s.Removed) {
			return updateBad("update.imageChanges.set")
		}
		nonNilSlice(&s.Added)
		nonNilSlice(&s.Removed)
	}
	for _, k := range []*dockeredit.KeyChange{c.LabelKeys, c.EnvNames} {
		if k == nil {
			continue
		}
		if !boundedStrings(maxUpdateImageString, k.Added, k.Changed, k.Removed) {
			return updateBad("update.imageChanges.keys")
		}
		nonNilSlice(&k.Added)
		nonNilSlice(&k.Changed)
		nonNilSlice(&k.Removed)
	}
	return nil
}

// checkLayerChanges holds changes to the warning writable_layer: present with
// it, absent without, in the form the helper produces.
func checkLayerChanges(warnings []string, c *dockeredit.LayerChanges) error {
	warned := slices.Contains(warnings, dockeredit.WarnWritableLayer)
	if warned != (c != nil) || warned && !dockeredit.ValidLayerChanges(c) {
		return updateBad("changes")
	}
	return nil
}

// checkUpdatePreview checks every list and string of the helper's update
// preview and replaces missing lists by empty ones.
func checkUpdatePreview(p *dockeredit.UpdatePreviewResult) error {
	u, imp := &p.Update, &p.Impact
	switch {
	case !editJobID.MatchString(p.ConfirmNonce), p.ExpiresAt.IsZero():
		return updateBad("confirmNonce")
	case !dockerNameRe.MatchString(p.ConfirmName):
		return updateBad("confirmName")
	case len(p.Changes) != 0, len(p.Adjustments) > maxStackChanges:
		return updateBad("changes")
	case len(p.Warnings) > maxUpdateWarnings, len(p.Calls) > maxStackCalls:
		return updateBad("lists")
	case !dockeredit.ValidImageRef(u.Ref), !imageIDRe.MatchString(u.RemoteDigest):
		return updateBad("update.ref")
	case !imageIDRe.MatchString(u.OldImageID), !imageIDRe.MatchString(u.TagImageID), !imageIDRe.MatchString(u.NewImageID):
		return updateBad("update.imageId")
	case len(u.SharedTag.Containers) > maxUpdateImageList, len(u.SharedTag.Stacks) > maxUpdateImageList:
		return updateBad("update.sharedTag")
	case imp.WritableLayerBytes != nil && *imp.WritableLayerBytes < 0:
		return updateBad("impact.writableLayerBytes")
	case imp.BackupName != "" && !dockerNameRe.MatchString(imp.BackupName):
		return updateBad("impact.backupName")
	case len(imp.AnonymousVolumesKept) > maxRemoveList, len(imp.AnonymousVolumesDetached) > maxRemoveList,
		len(imp.NamedVolumesCreated) > maxUpdateImageList:
		return updateBad("impact.volumes")
	case !boundedStrings(maxRemovePath, imp.ImageVolumesCreated):
		return updateBad("impact.imageVolumesCreated")
	}
	for _, a := range p.Adjustments {
		if a.Path == "" || !safeText(a.Path, maxStackChangePath) {
			return updateBad("adjustments.path")
		}
	}
	for _, w := range p.Warnings {
		if !updateWarnings[w] {
			return updateBad("warnings")
		}
	}
	if err := checkLayerChanges(p.Warnings, imp.Changes); err != nil {
		return updateBad("impact.changes")
	}
	for _, c := range p.Calls {
		if c == "" || !safeText(c, maxStackCallLine) {
			return updateBad("calls")
		}
	}
	for _, n := range u.SharedTag.Containers {
		if n == "" || !safeText(n, maxStackNameText) {
			return updateBad("update.sharedTag.containers")
		}
	}
	for _, n := range u.SharedTag.Stacks {
		if !dockeredit.ValidComposeProject(n) {
			return updateBad("update.sharedTag.stacks")
		}
	}
	for _, v := range imp.NamedVolumesCreated {
		if !volumeNameRe.MatchString(v) {
			return updateBad("impact.namedVolumesCreated")
		}
	}
	for _, l := range [][]dockeredit.AnonymousVolume{imp.AnonymousVolumesKept, imp.AnonymousVolumesDetached} {
		for _, v := range l {
			if !fullIDRe.MatchString(v.Name) || v.Target == "" || !safeText(v.Target, maxRemovePath) {
				return updateBad("impact.anonymousVolumes")
			}
		}
	}
	if err := checkImageChanges(&u.ImageChanges); err != nil {
		return err
	}
	nonNilSlice(&p.Changes)
	nonNilSlice(&p.Adjustments)
	nonNilSlice(&p.Warnings)
	nonNilSlice(&p.Calls)
	nonNilSlice(&u.SharedTag.Containers)
	nonNilSlice(&u.SharedTag.Stacks)
	nonNilSlice(&imp.AnonymousVolumesKept)
	nonNilSlice(&imp.AnonymousVolumesDetached)
	nonNilSlice(&imp.NamedVolumesCreated)
	nonNilSlice(&imp.ImageVolumesCreated)
	return nil
}
