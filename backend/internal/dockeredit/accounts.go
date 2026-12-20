package dockeredit

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Account is the part of a passwd entry the /home rules need.
type Account struct {
	Name string
	UID  uint32
	GID  uint32
	Home string
}

// ErrNoAccount reports an unknown account name.
var ErrNoAccount = errors.New("no such account")

// Accounts looks up local accounts. Production reads /etc/passwd via
// [ParsePasswd]; tests inject a map.
type Accounts interface {
	LookupAccount(name string) (Account, error)
}

// PasswdFile is a parsed /etc/passwd keyed by name. It implements Accounts.
type PasswdFile map[string]Account

// LookupAccount implements Accounts.
func (p PasswdFile) LookupAccount(name string) (Account, error) {
	a, ok := p[name]
	if !ok {
		return Account{}, ErrNoAccount
	}
	return a, nil
}

const maxPasswdSize = 4 << 20

// ParsePasswd parses passwd(5). Malformed lines are skipped; a duplicate name
// keeps the first entry, like getpwnam(3).
func ParsePasswd(r io.Reader) (PasswdFile, error) {
	out := PasswdFile{}
	lr := &io.LimitedReader{R: r, N: maxPasswdSize + 1}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		f := strings.Split(sc.Text(), ":")
		if len(f) != 7 || f[0] == "" || strings.HasPrefix(f[0], "+") || strings.HasPrefix(f[0], "-") {
			continue
		}
		uid, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil {
			continue
		}
		gid, err := strconv.ParseUint(f[3], 10, 32)
		if err != nil {
			continue
		}
		if _, dup := out[f[0]]; !dup {
			out[f[0]] = Account{Name: f[0], UID: uint32(uid), GID: uint32(gid), Home: f[5]}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read passwd: %w", err)
	}
	if lr.N <= 0 {
		return nil, errors.New("read passwd: file too large")
	}
	return out, nil
}

// LoginDefs holds the UID range for regular accounts from login.defs(5).
type LoginDefs struct{ UIDMin, UIDMax uint32 }

// DefaultLoginDefs are the Debian defaults.
var DefaultLoginDefs = LoginDefs{UIDMin: 1000, UIDMax: 60000}

// ParseLoginDefs reads UID_MIN and UID_MAX; missing keys keep the defaults.
// An inverted or invalid range is an error (fail closed).
func ParseLoginDefs(r io.Reader) (LoginDefs, error) {
	d := DefaultLoginDefs
	sc := bufio.NewScanner(io.LimitReader(r, 1<<20))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		var dst *uint32
		switch f[0] {
		case "UID_MIN":
			dst = &d.UIDMin
		case "UID_MAX":
			dst = &d.UIDMax
		default:
			continue
		}
		n, err := strconv.ParseUint(f[1], 10, 32)
		if err != nil {
			return LoginDefs{}, fmt.Errorf("login.defs %s: %w", f[0], err)
		}
		*dst = uint32(n)
	}
	if err := sc.Err(); err != nil {
		return LoginDefs{}, fmt.Errorf("read login.defs: %w", err)
	}
	if d.UIDMin == 0 || d.UIDMin > d.UIDMax {
		return LoginDefs{}, errors.New("login.defs: invalid UID range")
	}
	return d, nil
}
