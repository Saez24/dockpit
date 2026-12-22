package compose

import (
	"path"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// plannedFolders lists the folders the missing bind sources of paths need,
// parents first (E-5). The parent of a folder that is not in the list is the
// anchor the worker proves before it creates anything. It reports false for
// more folders than one job creates.
func plannedFolders(a account, paths *pathCheck) ([]dockeredit.StackFolderEntry, bool) {
	planned := map[string]dockeredit.StackFolderEntry{}
	for _, b := range paths.binds {
		if b.volume || b.info.exists || !slices.Contains(paths.newFolders, b.info.path) {
			continue
		}
		// The deepest existing folder below the home, see creatable.
		var anchor *pathStat
		for i := range b.info.chain {
			if s := &b.info.chain[i]; within(s.path, a.home) && s.isDir() {
				anchor = s
			}
		}
		if anchor == nil {
			continue
		}
		parent := anchor.path
		for name := range strings.SplitSeq(strings.TrimPrefix(b.info.path, anchor.path+"/"), "/") {
			p := path.Join(parent, name)
			f := dockeredit.StackFolderEntry{Path: p}
			if parent == anchor.path {
				f.AnchorDev, f.AnchorIno, f.AnchorMode = anchor.dev, anchor.ino, anchor.mode&0o7777
			}
			planned[p] = f
			parent = p
		}
	}
	if len(planned) > maxNewFolders {
		return nil, false
	}
	out := make([]dockeredit.StackFolderEntry, 0, len(planned))
	for _, f := range planned {
		out = append(out, f)
	}
	// A parent is a prefix of its children and therefore sorts before them.
	slices.SortFunc(out, func(x, y dockeredit.StackFolderEntry) int { return strings.Compare(x.Path, y.Path) })
	return out, true
}

// envNames are the variables that secrets and configs with environment: need.
func envNames(m *model) []string {
	out := []string{}
	for _, entries := range []map[string]object{m.secrets, m.confs} {
		for _, e := range entries {
			if v, ok := e["environment"]; ok {
				out = append(out, unescape(text(v)))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
