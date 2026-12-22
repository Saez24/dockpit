package compose

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// The protocol between helper and file worker: the worker writes the ready
// line, the helper sends one [filePlan] on stdin and closes it, and the worker
// answers with one [fileAnswer] as a line of JSON.

// Operations of the worker.
const (
	opRead   = "read"
	opWrite  = "write"
	opCreate = "create"
	opDotenv = "dotenv"
)

// Codes of an answer.
const (
	answerOK           = "ok"
	answerMissing      = "missing"
	answerExists       = "exists"
	answerUnreadable   = "unreadable"
	answerReadonly     = "readonly"
	answerInvalid      = "invalid"
	answerDirInvalid   = "dir_invalid"
	answerConflict     = "conflict"
	answerOwnerChanged = "owner_changed"
	answerFailed       = "failed"
)

var answerCodes = []string{answerOK, answerMissing, answerExists, answerUnreadable, answerReadonly,
	answerInvalid, answerDirInvalid, answerConflict, answerOwnerChanged, answerFailed}

const (
	maxPlan   = 400 << 10
	maxAnswer = 400 << 10
	// dotenvName is the only file the dotenv operation reads.
	dotenvName = ".env"
)

// filePlan is what the worker gets on stdin.
type filePlan struct {
	Op           string `json:"op"`
	Home         string `json:"home"`
	Dir          string `json:"dir"`
	File         string `json:"file"`
	BaseRevision string `json:"baseRevision"`
	UID          uint32 `json:"uid"`
	Content      []byte `json:"content"`
}

// writes reports whether the operation changes the file system.
func (p filePlan) writes() bool { return p.Op == opWrite || p.Op == opCreate }

// validate checks the plan. Home is the home of the account that runs the
// worker; only the writing operations are bound to it, because an admin may
// read the project of another one.
func (p filePlan) validate() error {
	below := "/home"
	if p.writes() {
		below = p.Home
	}
	switch {
	case !slices.Contains([]string{opRead, opWrite, opCreate, opDotenv}, p.Op):
		return errors.New("plan: invalid operation")
	case p.UID < minUID || p.UID > maxUID:
		return errors.New("plan: invalid uid")
	case !validHome(p.Home):
		return errors.New("plan: invalid home")
	case dirBelow(below, p.Dir) != "":
		return errors.New("plan: invalid folder")
	case p.Op == opDotenv && p.File != dotenvName || p.Op != opDotenv && !ValidFile(p.File):
		return errors.New("plan: invalid file")
	case (p.Op == opWrite) != ValidRevision(p.BaseRevision):
		return errors.New("plan: invalid base revision")
	case len(p.Content) > MaxYAML || !utf8.Valid(p.Content) || !p.writes() && len(p.Content) > 0:
		return errors.New("plan: invalid content")
	}
	return nil
}

// fileAnswer is the answer of the worker. It is untrusted.
type fileAnswer struct {
	Code     string   `json:"code"`
	Revision string   `json:"revision,omitempty"`
	Content  []byte   `json:"content,omitempty"`
	ACL      bool     `json:"acl,omitempty"`
	Created  []string `json:"created,omitempty"`
}

// revision is base64url(SHA-256) of the bytes of a file.
func revision(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// check validates the answer to p and computes the revision anew.
func (a *fileAnswer) check(p filePlan) error {
	if !slices.Contains(answerCodes, a.Code) {
		return errors.New("answer: unknown code")
	}
	limit := MaxYAML
	if p.Op == opDotenv {
		limit = maxDotenvFile
	}
	read := !p.writes() && a.Code == answerOK
	if len(a.Content) > limit || !utf8.Valid(a.Content) || !read && len(a.Content) > 0 {
		return errors.New("answer: invalid content")
	}
	if len(a.Created) > maxDirDepth || p.Op != opCreate && len(a.Created) > 0 {
		return errors.New("answer: invalid folders")
	}
	for _, c := range a.Created {
		if path.Clean(c) != c || !strings.HasPrefix(c, p.Home+"/") || c != p.Dir && !strings.HasPrefix(p.Dir, c+"/") {
			return errors.New("answer: folder outside the project")
		}
	}
	a.Revision = ""
	if a.Code == answerOK {
		if p.writes() {
			a.Revision = revision(p.Content)
		} else {
			a.Revision = revision(a.Content)
		}
	}
	return nil
}
