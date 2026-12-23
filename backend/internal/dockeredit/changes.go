package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// The writable layer of a container that is about to be replaced
// (docs/specs/updates-registry-settings.md §6.2).

// WarnWritableLayer: replacing the container loses files it changed outside
// its mounts.
const WarnWritableLayer = "writable_layer"

// Limits of the change list. Beyond them the answer is incomplete.
const (
	maxChangesBody = 4 << 20
	maxChanges     = 10000
	changesTimeout = 10 * time.Second
	changesWorkers = 4
)

// LayerReserve is what a measurement leaves of the deadline of its context for
// the steps after it: running out of time warns (§6.2 rule 4), it does not
// fail the request.
const LayerReserve = 3 * time.Second

// Limits of the paths that leave the helper.
const (
	MaxChangePaths = 50
	MaxChangePath  = 200 // characters
	// maxChangePathBytes bounds the paths of all containers of one answer:
	// the container picks them, so they must not decide its size.
	maxChangePathBytes = 64 << 10
)

// Kinds of GET /containers/{id}/changes.
const (
	changeModified = 0
	changeAdded    = 1
	changeDeleted  = 2
)

// volatileDirs do not count, with everything below them. The list is fixed.
var volatileDirs = []string{"/run", "/var/run", "/tmp"}

// LayerChanges is what a replacement would lose of one container. Paths are
// chosen by the container: they are cleaned and capped, shown as text only
// and never logged.
type LayerChanges struct {
	Paths []string `json:"paths"`
	Total int      `json:"total"`
	// Complete is false if the list could not be read or judged in full; Total
	// and Paths say nothing then.
	Complete bool `json:"complete"`
}

// Warns reports whether the changes need the warning [WarnWritableLayer].
func (c *LayerChanges) Warns() bool { return !c.Complete || c.Total > 0 }

// LayerEngine is what [MeasureLayer] reads.
type LayerEngine interface {
	ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error)
	// ContainerChanges returns the raw answer of GET /containers/{id}/changes.
	ContainerChanges(ctx context.Context, id string) ([]byte, error)
}

// ContainerChanges implements Engine; id must be a full 64-hex ID.
func (e *HTTPEngine) ContainerChanges(ctx context.Context, id string) ([]byte, error) {
	if !reHex64.MatchString(id) {
		return nil, fmt.Errorf("%w: invalid container id", ErrEngine)
	}
	return e.get(ctx, "/containers/"+id+"/changes", maxChangesBody)
}

func incompleteChanges() *LayerChanges { return &LayerChanges{Paths: []string{}} }

// reserveLayerTime ends ctx [LayerReserve] before its deadline, if it has one.
func reserveLayerTime(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		return context.WithDeadline(ctx, deadline.Add(-LayerReserve))
	}
	return context.WithCancel(ctx)
}

// MeasureLayer judges the writable layer of the container id within 10 s and
// [LayerReserve] before the deadline of ctx. It fails closed: whatever cannot
// be read or understood is incomplete.
func MeasureLayer(ctx context.Context, e LayerEngine, id string) *LayerChanges {
	ctx, cancel := reserveLayerTime(ctx)
	defer cancel()
	return measureLayer(ctx, e, id)
}

func measureLayer(ctx context.Context, e LayerEngine, id string) *LayerChanges {
	ctx, cancel := context.WithTimeout(ctx, changesTimeout)
	defer cancel()
	mounts, err := mountTargets(ctx, e, id)
	if err != nil {
		return incompleteChanges()
	}
	raw, err := e.ContainerChanges(ctx, id)
	if err != nil || ctx.Err() != nil {
		return incompleteChanges()
	}
	return judgeChanges(raw, mounts)
}

// MeasureLayers is [MeasureLayer] for several containers, a few at a time; the
// result is in the order of ids. ctx bounds all of them together, less
// [LayerReserve].
func MeasureLayers(ctx context.Context, e LayerEngine, ids []string) []*LayerChanges {
	ctx, cancel := reserveLayerTime(ctx)
	defer cancel()
	out := make([]*LayerChanges, len(ids))
	slots := make(chan struct{}, changesWorkers)
	var wg sync.WaitGroup
	for i, id := range ids {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			out[i] = measureLayer(ctx, e, id)
		})
	}
	wg.Wait()
	return out
}

// mountTargets are the mount points of the container; what lies on them
// survives a replacement or is not part of the layer.
func mountTargets(ctx context.Context, e LayerEngine, id string) ([]string, error) {
	raw, err := e.ContainerInspect(ctx, id, false)
	if err != nil {
		return nil, err
	}
	var in struct {
		Mounts []struct {
			Destination string `json:"Destination"`
		} `json:"Mounts"`
		HostConfig *struct {
			Tmpfs map[string]string `json:"Tmpfs"`
		} `json:"HostConfig"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.HostConfig == nil {
		return nil, errors.New("container inspect not readable")
	}
	var out []string
	add := func(target string) {
		if path.IsAbs(target) {
			out = append(out, path.Clean(target))
		}
	}
	for _, m := range in.Mounts {
		add(m.Destination)
	}
	for target := range in.HostConfig.Tmpfs {
		add(target)
	}
	return out, nil
}

// judgeChanges applies the rules of §6.2 to the raw change list.
func judgeChanges(raw []byte, mounts []string) *LayerChanges {
	var list []struct {
		Path string `json:"Path"`
		Kind *int   `json:"Kind"`
	}
	// Docker answers null for a container without changes.
	if len(raw) > maxChangesBody || json.Unmarshal(raw, &list) != nil || len(list) > maxChanges {
		return incompleteChanges()
	}
	all := make([]string, 0, len(list))
	for _, c := range list {
		if c.Kind == nil || *c.Kind < changeModified || *c.Kind > changeDeleted || !validLayerPath(c.Path) {
			return incompleteChanges()
		}
		all = append(all, c.Path)
	}
	slices.Sort(all)
	var counted []string
	for _, c := range list {
		// Only leaves count: a parent is listed because of what is below it.
		below := c.Path + "/"
		if i, _ := slices.BinarySearch(all, below); i < len(all) && strings.HasPrefix(all[i], below) {
			continue
		}
		if slices.ContainsFunc(volatileDirs, func(d string) bool { return c.Path == d || strings.HasPrefix(c.Path, d+"/") }) {
			continue
		}
		// A mount point and the folders made for it. A deletion is never
		// explained by a mount.
		if *c.Kind != changeDeleted &&
			slices.ContainsFunc(mounts, func(m string) bool { return m == c.Path || strings.HasPrefix(m, below) }) {
			continue
		}
		counted = append(counted, c.Path)
	}
	slices.Sort(counted)
	counted = slices.Compact(counted)
	out := &LayerChanges{Paths: []string{}, Total: len(counted), Complete: true}
	for _, p := range counted[:min(len(counted), MaxChangePaths)] {
		out.Paths = append(out.Paths, cleanChangePath(p))
	}
	return out
}

// validLayerPath reports whether p is an absolute, clean path other than "/".
func validLayerPath(p string) bool {
	return len(p) > 1 && p[0] == '/' && path.Clean(p) == p && !strings.ContainsRune(p, 0)
}

// hiddenRune are control characters, line separators and the characters that
// change the writing direction.
func hiddenRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control, unicode.Zl, unicode.Zp)
}

func cleanChangePath(p string) string {
	out := make([]rune, 0, MaxChangePath)
	for _, r := range p {
		if hiddenRune(r) {
			continue
		}
		if len(out) == MaxChangePath {
			break
		}
		out = append(out, r)
	}
	return string(out)
}

// ValidLayerChanges reports whether c has the form this package produces; for
// a reader of the helper's answer.
func ValidLayerChanges(c *LayerChanges) bool {
	if c == nil || c.Paths == nil || len(c.Paths) > MaxChangePaths || c.Total < len(c.Paths) || c.Total > maxChanges ||
		!c.Complete && c.Total != 0 {
		return false
	}
	return !slices.ContainsFunc(c.Paths, func(p string) bool {
		return !strings.HasPrefix(p, "/") || !utf8.ValidString(p) || utf8.RuneCountInString(p) > MaxChangePath ||
			strings.ContainsFunc(p, hiddenRune)
	})
}

// CapLayerPaths shortens the path lists so that together they stay within
// their byte limit, each with the same share. Total is not changed.
func CapLayerPaths(list []*LayerChanges) {
	if len(list) == 0 {
		return
	}
	share := maxChangePathBytes / len(list)
	for _, c := range list {
		size := 0
		for i, p := range c.Paths {
			if size += len(p); size > share {
				c.Paths = c.Paths[:i]
				break
			}
		}
	}
}

// MergeLayerChanges sums up the containers of one service.
func MergeLayerChanges(list []*LayerChanges) *LayerChanges {
	out := &LayerChanges{Paths: []string{}, Complete: true}
	for _, c := range list {
		out.Complete = out.Complete && c.Complete
		out.Total += c.Total
		out.Paths = append(out.Paths, c.Paths...)
	}
	if !out.Complete {
		return incompleteChanges()
	}
	slices.Sort(out.Paths)
	out.Paths = slices.Compact(out.Paths)
	out.Paths = out.Paths[:min(len(out.Paths), MaxChangePaths)]
	out.Total = min(out.Total, maxChanges)
	return out
}
