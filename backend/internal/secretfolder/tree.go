package secretfolder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"syscall"
)

// Limits of the tree check (spec §6).
const (
	maxDepth   = 4
	maxEntries = 200
)

var composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

type treeWalk struct {
	h       *hostFS
	c       *chain
	name    string
	uid     uint32
	entries int
	// tooLarge stops the walk; compose keeps one finding per walk.
	tooLarge, compose bool
}

// walkTree checks the content of the folder the chain reached: metadata only,
// no file is opened for reading (SF-8), and no foreign directory is entered
// (SF-15). rel is the folder relative to the home.
func (h *hostFS) walkTree(ctx context.Context, c *chain, name string, uid uint32, rel string) error {
	w := &treeWalk{h: h, c: c, name: name, uid: uid}
	if err := w.dir(ctx, c.fd, rel, 1); err != nil {
		return err
	}
	if w.tooLarge {
		c.add(FindTreeTooLarge, 0, rel, nil, false)
	}
	return nil
}

// names lists at most max names of the directory behind the O_PATH
// descriptor fd.
func (w *treeWalk) names(fd, max int) ([]string, error) {
	list, err := w.h.beneath(fd, ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(list), ".")
	defer f.Close() // read-only directory
	names, err := f.Readdirnames(max)
	if err != nil && len(names) == 0 {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

func (w *treeWalk) dir(ctx context.Context, fd int, rel string, depth int) error {
	names, err := w.names(fd, maxEntries-w.entries+1)
	if err != nil {
		if noOpenat2(err) {
			return fmt.Errorf("openat2: %w", err)
		}
		w.c.add(FindUnreadable, depth, rel, nil, false)
		w.c.drop(rel) // never change what cannot be listed
		return nil
	}
	if depth > maxDepth {
		w.tooLarge = w.tooLarge || len(names) > 0
		return nil
	}
	for _, n := range names {
		if w.tooLarge {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.entries++; w.entries > maxEntries {
			w.tooLarge = true
			return nil
		}
		if err := w.entry(ctx, fd, n, path.Join(rel, n), depth); err != nil {
			return err
		}
	}
	return nil
}

func (w *treeWalk) entry(ctx context.Context, parent int, base, rel string, depth int) error {
	fd, st, err := w.h.open2(parent, base, oPath|syscall.O_NOFOLLOW)
	if err != nil {
		code, ferr := openFinding(err)
		if ferr != nil {
			return ferr
		}
		if code != FindMissing { // vanished since the listing
			w.c.add(code, depth, rel, nil, false)
		}
		return nil
	}
	defer syscall.Close(fd) // O_PATH descriptor
	add := func(code string, blocking bool) {
		w.c.add(code, depth, rel, &st, blocking).parentOwn = true
	}
	if _, safe := display(base); !safe {
		add(FindNameUnsupported, false)
	}
	typ := st.Mode & syscall.S_IFMT
	switch {
	case typ == syscall.S_IFLNK:
		add(FindSymlinkEntry, false)
		return nil
	case typ != syscall.S_IFDIR && typ != syscall.S_IFREG:
		add(FindSpecialFile, false)
		return nil
	case typ == syscall.S_IFREG && st.Nlink > 1:
		add(FindHardlinked, false) // never read
		return nil
	case w.h.owner(path.Join(homeOf(w.name), rel), &st) != w.uid:
		add(FindForeignOwner, true)
		return nil
	}
	if st.Mode&0o022 != 0 {
		add(FindWritable, true)
		if st.Mode&specialBits != 0 {
			add(FindSpecialBits, true)
		}
	} else if st.Mode&0o044 != 0 {
		add(FindLooseMode, false)
	}
	present, write, err := w.h.acl(fd)
	switch {
	case err != nil:
		add(FindUnreadable, true)
		return nil
	case present:
		add(FindACL, write)
	}
	record := func() {
		o := newObject(rel, &st)
		o.inFolder, o.acl = true, present
		w.c.objects = append(w.c.objects, o)
	}
	if typ == syscall.S_IFREG {
		if st.Mode&0o400 != 0 {
			record()
		} else {
			add(FindUnreadable, false)
		}
		if !w.compose && slices.Contains(composeNames, base) {
			w.compose = true
			add(FindContainsCompose, false)
		}
		return nil
	}
	if st.Mode&0o500 != 0o500 {
		add(FindUnreadable, false)
		return nil
	}
	record()
	return w.dir(ctx, fd, rel, depth+1)
}
