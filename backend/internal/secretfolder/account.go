package secretfolder

import (
	"os"
	"strings"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// minUID and maxUID bound the accounts that may release folders (SF-9).
const (
	minUID = 1000
	maxUID = 65533
)

// account checks SF-9 for name, anew at every call, and returns its UID or
// the fixed reason why it may not release folders. It touches the file
// system, so callers run it under a time limit.
func (s *Service) account(name string) (uid uint32, reason string) {
	if !dockeredit.ValidSecretOwnerName(name) {
		return 0, AccountName
	}
	if s.lookup == nil {
		return 0, AccountLookup
	}
	uid, home, err := s.lookup(name)
	switch {
	case err != nil:
		return 0, AccountLookup
	case uid < minUID || uid > maxUID:
		return 0, AccountUID
	case home != homeOf(name):
		return 0, AccountHome
	case s.isAdmin == nil || !s.isAdmin(name):
		return 0, AccountNotAdmin
	}
	if v, err := os.ReadFile(s.hardlinksPath); err != nil || strings.TrimSpace(string(v)) != "1" {
		return 0, AccountHardlinks
	}
	if !s.fs.ownsHome(name, uid) {
		return 0, AccountHomeOwner
	}
	return uid, ""
}

// ownsHome reports whether /home/name is a directory, not a symlink, owned by
// uid.
func (h *hostFS) ownsHome(name string, uid uint32) bool {
	fd, st, err := h.openHome(name)
	if err != nil {
		return false
	}
	syscall.Close(fd)
	return st.Mode&syscall.S_IFMT == syscall.S_IFDIR && h.owner(homeOf(name), &st) == uid
}
