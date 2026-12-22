package compose

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Files and limits of the registrations below <state-dir>/projects (spec §3.2).
const (
	projectsDir    = "projects"
	projectFile    = "project.json"
	varsFile       = "vars.json"
	tempPrefix     = ".tmp-"
	maxProjects    = 64
	maxProjectFile = 256 << 10
)

var (
	reTemp         = regexp.MustCompile(`^\.tmp-[A-Z2-7]{26}$`)
	reVarsRevision = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
)

// project is project.json.
type project struct {
	Version       int       `json:"version"`
	Name          string    `json:"name"`
	Dir           string    `json:"dir"`
	File          string    `json:"file"`
	OwnerUID      uint32    `json:"ownerUid"`
	OwnerName     string    `json:"ownerName"`
	CreatedBy     string    `json:"createdBy"`
	CreatedAt     time.Time `json:"createdAt"`
	SavedRevision string    `json:"savedRevision"`
	SavedBy       string    `json:"savedBy"`
	SavedAt       time.Time `json:"savedAt"`
	Profiles      []string  `json:"profiles"`
	LastOutcome   string    `json:"lastOutcome"`
	LastJobID     string    `json:"lastJobId,omitempty"`
	Takeover      *takeover `json:"takeover,omitempty"`
	Deployed      *deployed `json:"deployed,omitempty"`
}

func (p *project) validate(name string) error {
	ok := p.Version == 1 && p.Name == name && ValidName(name) && dirBelow("/home", p.Dir) == "" &&
		strings.Count(p.Dir, "/") >= 3 && ValidFile(p.File) && p.OwnerUID >= minUID && p.OwnerUID <= maxUID &&
		dockeredit.ValidSecretOwnerName(p.OwnerName) && dockeredit.ValidSecretOwnerName(p.CreatedBy) &&
		dockeredit.ValidSecretOwnerName(p.SavedBy) && !p.CreatedAt.IsZero() && !p.SavedAt.IsZero() &&
		ValidRevision(p.SavedRevision) && validProfiles(p.Profiles) && ValidOutcome(p.LastOutcome) &&
		(p.LastJobID == "" || ValidJobID(p.LastJobID)) &&
		p.Deployed.valid() && p.Takeover.valid()
	if !ok {
		return errors.New("invalid project metadata")
	}
	return nil
}

type variable struct {
	K string `json:"k"`
	V string `json:"v"`
}

// variables is vars.json. A project without the file has none and the revision
// "".
type variables struct {
	Version      int        `json:"version"`
	VarsRevision string     `json:"varsRevision"`
	ChangedBy    string     `json:"changedBy"`
	ChangedAt    time.Time  `json:"changedAt"`
	Vars         []variable `json:"vars"`
}

func (v *variables) asMap() map[string]string {
	m := make(map[string]string, len(v.Vars))
	for _, e := range v.Vars {
		m[e.K] = e.V
	}
	return m
}

func (v *variables) names() []string {
	out := make([]string, 0, len(v.Vars))
	for _, e := range v.Vars {
		out = append(out, e.K)
	}
	return out
}

func (v *variables) validate() error {
	sorted := slices.IsSortedFunc(v.Vars, func(a, b variable) int { return strings.Compare(a.K, b.K) })
	if v.Version != 1 || !reVarsRevision.MatchString(v.VarsRevision) || !dockeredit.ValidSecretOwnerName(v.ChangedBy) ||
		v.ChangedAt.IsZero() || !sorted || len(v.asMap()) != len(v.Vars) {
		return errors.New("invalid variables metadata")
	}
	if checkVars(v.asMap()) != nil {
		return errors.New("invalid stored variable")
	}
	return nil
}

func newVarsRevision() string {
	var b [16]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// encodeJSON is the stored form of a state file.
func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("encode state: %w", err)
	}
	return buf.Bytes(), nil
}

// store reads and writes the registrations. Writers hold the lock of the
// service; readers see each file whole because it is replaced atomically.
type store struct{ stateDir string }

// trustedEntry reports whether fi is a directory (0700) or a regular file
// (0600) of the user the helper runs as, which in production is root:root.
func trustedEntry(fi fs.FileInfo, dir bool) bool {
	uid, gid, ok := dockeredit.StatOwner(fi)
	if !ok || uid != uint32(os.Geteuid()) || uid == 0 && gid != 0 {
		return false
	}
	if dir {
		return fi.Mode()&^fs.ModeSetgid == fs.ModeDir|0o700
	}
	return fi.Mode() == 0o600
}

func openDirIn(parent *os.Root, name string) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !trustedEntry(before, true) {
		return nil, errors.New("untrusted state directory")
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		_ = root.Close()
		return nil, errors.New("state directory changed while opening")
	}
	return root, nil
}

func syncRoot(root *os.Root) error {
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer d.Close() // read-only
	return d.Sync()
}

// mkdirIn creates the directory name with mode 0700 unless it exists.
func mkdirIn(root *os.Root, name string) error {
	err := root.Mkdir(name, 0o700)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(root.Chmod(name, 0o700), syncRoot(root)) // independent of the umask
}

// root opens <state-dir>/projects, creating it at the first use.
func (s store) root() (*os.Root, error) {
	state, err := os.OpenRoot(s.stateDir)
	if err != nil {
		return nil, fmt.Errorf("open state directory: %w", err)
	}
	defer state.Close()
	if err := mkdirIn(state, projectsDir); err != nil {
		return nil, fmt.Errorf("create projects directory: %w", err)
	}
	return openDirIn(state, projectsDir)
}

func entries(root *os.Root) ([]fs.DirEntry, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close() // read-only
	return d.ReadDir(-1)
}

// used reports whether the project directory holds anything but temporary
// files of an interrupted write. An unused one counts as free.
func used(root *os.Root) (bool, error) {
	list, err := entries(root)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(list, func(e fs.DirEntry) bool { return !reTemp.MatchString(e.Name()) }), nil
}

// names returns the names of all projects, sorted, including defective ones.
func (s store) names() ([]string, error) {
	root, err := s.root()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	list, err := entries(root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range list {
		if !ValidName(e.Name()) {
			continue
		}
		dir, err := openDirIn(root, e.Name())
		if err != nil {
			out = append(out, e.Name()) // defective
			continue
		}
		inUse, err := used(dir)
		_ = dir.Close()
		if inUse || err != nil {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out, nil
}

// clean removes the temporary files of interrupted writes.
func (s store) clean() error {
	if _, err := os.Lstat(filepath.Join(s.stateDir, projectsDir)); errors.Is(err, fs.ErrNotExist) {
		return nil // created at the first use
	}
	root, err := s.root()
	if err != nil {
		return err
	}
	defer root.Close()
	list, err := entries(root)
	if err != nil {
		return err
	}
	for _, e := range list {
		dir, err := openDirIn(root, e.Name())
		if err != nil {
			continue
		}
		files, err := entries(dir)
		for _, f := range files {
			if reTemp.MatchString(f.Name()) {
				err = errors.Join(err, dir.Remove(f.Name()))
			}
		}
		_ = dir.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func readFile(root *os.Root, name string, limit int64, v any) error {
	data, err := readBytes(root, name, limit)
	if err != nil {
		return err
	}
	// Decoder errors can repeat the content of a manipulated file.
	if dockeredit.DecodeStrict(bytes.NewReader(data), limit, v) != nil {
		return fmt.Errorf("invalid JSON in %s", name)
	}
	return nil
}

// readBytes reads a state file as the helper writes it.
func readBytes(root *os.Root, name string, limit int64) ([]byte, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !trustedEntry(before, false) {
		return nil, fmt.Errorf("untrusted state file %s", name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close() // read-only
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || !trustedEntry(after, false) || after.Size() > limit {
		return nil, fmt.Errorf("invalid state file %s", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read state file %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("invalid state file %s", name)
	}
	return data, nil
}

// errStored reports a registration that cannot be trusted.
var errStored = errors.New("project storage invalid")

// load returns a project and its variables. A missing or unused directory is
// [fs.ErrNotExist], everything else that is wrong is [errStored].
func (s store) load(name string) (*project, *variables, error) {
	broken := func(err error) (*project, *variables, error) {
		return nil, nil, fmt.Errorf("%w: %s: %w", errStored, path.Join(projectsDir, name), err)
	}
	if !ValidName(name) {
		return nil, nil, fs.ErrNotExist
	}
	root, err := s.root()
	if err != nil {
		return broken(err)
	}
	defer root.Close()
	dir, err := openDirIn(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fs.ErrNotExist
	}
	if err != nil {
		return broken(err)
	}
	defer dir.Close()
	if inUse, err := used(dir); err != nil {
		return broken(err)
	} else if !inUse {
		return nil, nil, fs.ErrNotExist
	}
	var p project
	if err := readFile(dir, projectFile, maxProjectFile, &p); err != nil {
		return broken(errors.New("project.json: " + err.Error()))
	}
	if err := p.validate(name); err != nil {
		return broken(err)
	}
	v := variables{}
	switch err := readFile(dir, varsFile, maxVarsFile, &v); {
	case errors.Is(err, fs.ErrNotExist):
		return &p, &variables{}, nil
	case err != nil:
		return broken(err)
	}
	if err := v.validate(); err != nil {
		return broken(err)
	}
	return &p, &v, nil
}

// files returns the file names of the project name.
func (s store) files(name string) ([]string, error) {
	root, err := s.root()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := openDirIn(root, name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	list, err := entries(dir)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, e := range list {
		out = append(out, e.Name())
	}
	return out, nil
}

// read reads file of the project name strictly.
func (s store) read(name, file string, limit int64, v any) error {
	root, err := s.root()
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := openDirIn(root, name)
	if err != nil {
		return err
	}
	defer dir.Close()
	return readFile(dir, file, limit, v)
}

// bytes returns the content of file of the project name.
func (s store) bytes(name, file string, limit int64) ([]byte, error) {
	root, err := s.root()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := openDirIn(root, name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return readBytes(dir, file, limit)
}

// remove deletes file of the project name; a missing one is no error.
func (s store) remove(name, file string) error {
	root, err := s.root()
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := openDirIn(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncRoot(dir)
}

// write replaces file of the project name atomically with mode 0600.
func (s store) write(name, file string, data []byte) (err error) {
	root, err := s.root()
	if err != nil {
		return err
	}
	defer root.Close()
	if err := mkdirIn(root, name); err != nil {
		return err
	}
	dir, err := openDirIn(root, name)
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp := tempPrefix + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = dir.Remove(tmp) // best effort; the file is unchanged
		}
	}()
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Chmod(0o600), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := dir.Rename(tmp, file); err != nil {
		return err
	}
	return syncRoot(dir)
}

// drop removes the registration name. project.json goes last, so an
// interrupted removal leaves a defective entry and not a half empty one.
func (s store) drop(name string) error {
	root, err := s.root()
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := openDirIn(root, name)
	if err != nil {
		return err
	}
	defer dir.Close()
	list, err := entries(dir)
	if err != nil {
		return err
	}
	for _, e := range list {
		if e.Name() != projectFile {
			if err := dir.Remove(e.Name()); err != nil {
				return err
			}
		}
	}
	if err := dir.Remove(projectFile); err != nil {
		return err
	}
	if err := root.Remove(name); err != nil {
		return err
	}
	return syncRoot(root)
}
