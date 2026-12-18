package dockeredit

// Helpers shared with package secretfolder (stack folders spec).

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"syscall"
	"time"
)

// DecodeStrict decodes exactly one JSON value of at most limit bytes into v:
// valid UTF-8, no duplicate keys, no unknown fields, no trailing data.
func DecodeStrict(r io.Reader, limit int64, v any) error { return decodeStrict(r, limit, v) }

// ACLState reports whether the file behind fd (an O_PATH descriptor is
// enough, a symlink is not) carries an access or default POSIX ACL and
// whether one of them grants write; in a default ACL the owning group and
// others count as well. The attributes are read through the
// /proc/self/fd magic link, which resolves to exactly that open file. Any
// other failure is an error (fail closed).
func ACLState(fd int) (present, write bool, err error) {
	buf := make([]byte, 4096)
	for _, a := range []struct {
		name   string
		grants func([]byte) (bool, error)
	}{{"system.posix_acl_access", aclGrantsWrite}, {"system.posix_acl_default", defaultACLGrantsWrite}} {
		n, err := syscall.Getxattr("/proc/self/fd/"+strconv.Itoa(fd), a.name, buf)
		switch {
		case errors.Is(err, syscall.ENODATA), errors.Is(err, syscall.EOPNOTSUPP):
			continue
		case err != nil:
			return false, false, fmt.Errorf("getxattr: %w", err)
		}
		w, err := a.grants(buf[:n])
		if err != nil {
			return false, false, err
		}
		present, write = true, write || w
	}
	return present, write, nil
}

// HasDefaultACL reports whether the directory behind fd (an O_PATH descriptor
// is enough) carries a default POSIX ACL, which new entries inherit. Any
// failure other than a missing attribute is an error.
func HasDefaultACL(fd int) (bool, error) {
	_, err := syscall.Getxattr("/proc/self/fd/"+strconv.Itoa(fd), "system.posix_acl_default", nil)
	switch {
	case errors.Is(err, syscall.ENODATA), errors.Is(err, syscall.EOPNOTSUPP):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("getxattr: %w", err)
	}
	return true, nil
}

// PreviewLimiter bounds concurrent previews and their rate per user like
// the previews of edit and stack (M6). The zero value is ready.
type PreviewLimiter struct{ gate previewGate }

// Acquire returns a release function, or [ErrPreviewBusy] or
// [ErrPreviewRate].
func (l *PreviewLimiter) Acquire(user string, now time.Time) (func(), error) {
	return l.gate.acquire(user, now)
}
