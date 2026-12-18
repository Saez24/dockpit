package dockeredit

import (
	"encoding/binary"
	"errors"
)

// POSIX ACL xattr layout (system.posix_acl_access): a little-endian u32
// version (2) followed by entries of {u16 tag, u16 perm, u32 id}.
const (
	aclVersion   = 2
	aclUser      = 0x02
	aclGroupObj  = 0x04
	aclGroup     = 0x08
	aclMask      = 0x10
	aclOther     = 0x20
	aclPermWrite = 0x02
)

var errACL = errors.New("malformed posix acl")

// aclGrantsWrite reports whether a system.posix_acl_access value contains an
// ACL_USER, ACL_GROUP or ACL_MASK entry with write permission (spec §5.2
// rule 3). A malformed value is an error (fail closed).
func aclGrantsWrite(b []byte) (bool, error) {
	if len(b) < 4 || (len(b)-4)%8 != 0 || binary.LittleEndian.Uint32(b) != aclVersion {
		return false, errACL
	}
	for off := 4; off < len(b); off += 8 {
		tag := binary.LittleEndian.Uint16(b[off:])
		perm := binary.LittleEndian.Uint16(b[off+2:])
		if (tag == aclUser || tag == aclGroup || tag == aclMask) && perm&aclPermWrite != 0 {
			return true, nil
		}
	}
	return false, nil
}

// defaultACLGrantsWrite is [aclGrantsWrite] for a system.posix_acl_default
// value, where the owning group and others count too: a default ACL is not
// reflected in the mode of its directory, so a minimal one without a mask
// (setfacl -d -m o::rwx) would otherwise go unnoticed while new files get
// that write permission.
func defaultACLGrantsWrite(b []byte) (bool, error) {
	write, err := aclGrantsWrite(b)
	if err != nil || write {
		return write, err
	}
	for off := 4; off < len(b); off += 8 {
		tag := binary.LittleEndian.Uint16(b[off:])
		if (tag == aclGroupObj || tag == aclOther) && binary.LittleEndian.Uint16(b[off+2:])&aclPermWrite != 0 {
			return true, nil
		}
	}
	return false, nil
}
