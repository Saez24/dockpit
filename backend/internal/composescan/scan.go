package composescan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/Saez24/dockpit/internal/compose"
)

// Limits of one run (SC-22).
const (
	maxInputFiles   = compose.MaxInputs
	maxContexts     = 16
	maxExtends      = 256
	maxEnvFileBytes = 1 << 20
	// includeDepthVersion resolves deep includes like the files say (K-2).
	includeDepthVersion = "5.8.0"
	devNull             = "/dev/null"
)

var reSCPSource = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:`)

// rejection ends a run with a finding.
type rejection struct {
	finding compose.Finding
	output  []byte
}

func (r *rejection) Error() string { return "input rejected: " + r.finding.Code }

func reject(code, file string) error {
	return &rejection{finding: compose.Finding{Code: code, Path: file}}
}

// level is one include of the mirror chain.
type level struct {
	dir      string
	envFiles []string
}

// scope is a context in which strings are resolved and relative paths joined.
type scope struct {
	chain []level
	base  string
	// depth of the file: the main file has 0.
	depth int
}

// resolveFunc interpolates raw values in the context of chain.
type resolveFunc func(ctx context.Context, chain []level, raws []string) ([]string, error)

type fileData struct {
	compose.InputFile
	data []byte
}

// scanner lists the files Compose reads for one project.
type scanner struct {
	resolve      resolveFunc
	oldIncludes  bool
	files        map[string]*fileData
	contexts     int
	extended     int
	keys         map[compose.KeyUse]bool
	lines        map[string]int
	declaredName string
}

// scanResult is what one run of the scanner found.
type scanResult struct {
	inputs       []compose.InputFile
	keys         []compose.KeyUse
	lines        map[string]int
	declaredName string
}

func (a scanResult) equal(b scanResult) bool {
	return slices.Equal(a.inputs, b.inputs) && slices.Equal(a.keys, b.keys)
}

// scan reads the main file, whose bytes are given, and everything it names.
func scan(ctx context.Context, resolve resolveFunc, version, dir, file string, content []byte) (scanResult, error) {
	s := &scanner{resolve: resolve, oldIncludes: compose.VersionBelow(version, includeDepthVersion),
		files: map[string]*fileData{}, keys: map[compose.KeyUse]bool{}, lines: map[string]int{}}
	main := path.Join(dir, file)
	docs, err := parse(content)
	if err != nil {
		return scanResult{}, reject(compose.FindInputUnsupported, main)
	}
	s.mainDocuments(docs)
	if err := s.file(ctx, scope{base: dir}, docs, main, []string{main}); err != nil {
		return scanResult{}, err
	}
	out := scanResult{lines: s.lines, declaredName: s.declaredName}
	// The main file is known to the helper.
	for name, f := range s.files {
		if name != main {
			out.inputs = append(out.inputs, f.InputFile)
		}
	}
	slices.SortFunc(out.inputs, func(a, b compose.InputFile) int { return strings.Compare(a.Path, b.Path) })
	for k := range s.keys {
		out.keys = append(out.keys, k)
	}
	slices.SortFunc(out.keys, func(a, b compose.KeyUse) int {
		if c := strings.Compare(a.Service+"\x00"+a.Key, b.Service+"\x00"+b.Key); c != 0 {
			return c
		}
		// The same pair from two files may differ in On only.
		switch {
		case a.On == b.On:
			return 0
		case b.On:
			return -1
		}
		return 1
	})
	return out, nil
}

// mainDocuments records the lines and the declared name of the main file.
func (s *scanner) mainDocuments(docs []*node) {
	for _, doc := range docs {
		if name, ok := doc.field("name").str(); ok && len(name) <= 256 {
			s.declaredName = name
		}
		for _, top := range []string{"services", "networks", "volumes", "secrets", "configs"} {
			section := doc.field(top)
			for _, name := range section.keyList() {
				if len(s.lines) > 2000 {
					return
				}
				s.lines[top+"/"+name] = section.lines[name]
				if top != "services" {
					continue
				}
				service := section.field(name)
				for _, k := range service.keyList() {
					s.lines["services/"+name+"/"+k] = service.lines[k]
				}
			}
		}
	}
}

func (s *scanner) use(service, key string, value *node) error {
	if len(s.keys) >= 2000 || len(service) > 256 || len(key) > 256 {
		return reject(compose.FindInputLimit, "")
	}
	use := compose.KeyUse{Service: service, Key: key}
	// Also a service of an inactive profile, which the model leaves out, must
	// not get the registry logins (UR-8).
	if service != "" && key == "use_api_socket" {
		off := value.null() || value.kind == scalar && value.tag == tagBool && strings.EqualFold(value.text, "false")
		use.On = !off
	}
	s.keys[use] = true
	return nil
}

func (s *scanner) topKeys(docs []*node) error {
	for _, doc := range docs {
		for _, k := range doc.keyList() {
			if err := s.use("", k, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// read adds a file to the list and returns its bytes; data is nil if it is
// missing. Symbolic links are followed like Compose does.
func (s *scanner) read(name string, limit int64, dotenv bool) (*fileData, error) {
	if f := s.files[name]; f != nil {
		f.Dotenv = f.Dotenv || dotenv
		if int64(len(f.data)) > limit {
			return nil, reject(compose.FindInputLimit, name)
		}
		return f, nil
	}
	if len(s.files) >= maxInputFiles {
		return nil, reject(compose.FindInputLimit, name)
	}
	data, state := readRegular(name, limit)
	f := &fileData{InputFile: compose.InputFile{Path: name, Dotenv: dotenv}, data: data}
	switch state {
	case compose.FileReadOK:
		sum := sha256.Sum256(data)
		f.SHA256 = hex.EncodeToString(sum[:])
	case compose.FileReadMissing:
		f.Missing = true
	case compose.FileReadInvalid:
		return nil, reject(compose.FindInputUnsupported, name)
	default:
		return nil, reject(compose.FindInputUnreadable, name)
	}
	s.files[name] = f
	return f, nil
}

// readRegular reads a regular file of at most limit bytes.
func readRegular(name string, limit int64) ([]byte, string) {
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return nil, compose.FileReadMissing
	case errors.Is(err, syscall.ENXIO):
		return nil, compose.FileReadInvalid
	case err != nil:
		return nil, compose.FileReadUnreadable
	}
	defer f.Close() // read-only
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > limit {
		return nil, compose.FileReadInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, compose.FileReadUnreadable
	}
	if int64(len(data)) > limit {
		return nil, compose.FileReadInvalid
	}
	if data == nil {
		data = []byte{}
	}
	return data, compose.FileReadOK
}

// join joins relative paths lexically; absolute ones stay as written, as
// "link/../x" is another file for the kernel than "x".
func join(base, p string) string {
	if path.IsAbs(p) {
		return p
	}
	return path.Join(base, p)
}

// serviceRefs are the strings of one service that name files. The pointers are
// resolved in place.
type serviceRefs struct {
	name                string
	envFiles, labelFile []string
	extends             bool
	file                *string
	service             string
}

type includeRefs struct {
	paths, env []string
	dir        string
}

// stringList reads a string or a list of strings.
func stringList(n *node) ([]string, bool) {
	if n.null() {
		return nil, true
	}
	if v, ok := n.str(); ok {
		return []string{v}, true
	}
	if n.kind != sequence {
		return nil, false
	}
	var out []string
	for _, item := range n.items {
		v, ok := item.str()
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

func onlyKeys(n *node, allowed ...string) bool {
	return !slices.ContainsFunc(n.keyList(), func(k string) bool { return !slices.Contains(allowed, k) && !isCustom(k) })
}

// refs reads the file references of a service; an unknown form is refused.
func refs(name string, n *node) (serviceRefs, bool) {
	out := serviceRefs{name: name}
	if n.null() {
		return out, true
	}
	if n.kind != mapping {
		return out, false
	}
	if env := n.field("env_file"); !env.null() {
		items := []*node{env}
		if env.kind == sequence {
			items = env.items
		}
		for _, item := range items {
			if item.kind == mapping {
				if !onlyKeys(item, "path", "required", "format") {
					return out, false
				}
				item = item.field("path")
			}
			v, ok := item.str()
			if !ok {
				return out, false
			}
			out.envFiles = append(out.envFiles, v)
		}
	}
	var ok bool
	if out.labelFile, ok = stringList(n.field("label_file")); !ok {
		return out, false
	}
	ext := n.field("extends")
	switch {
	case ext.null():
	case ext.kind == scalar:
		if out.service, ok = ext.str(); !ok {
			return out, false
		}
		out.extends = true
	case ext.kind == mapping && onlyKeys(ext, "file", "service"):
		if out.service, ok = ext.field("service").str(); !ok {
			return out, false
		}
		if f := ext.field("file"); !f.null() {
			v, ok := f.str()
			if !ok {
				return out, false
			}
			out.file = &v
		}
		out.extends = true
	default:
		return out, false
	}
	return out, true
}

func includes(n *node) ([]includeRefs, bool) {
	if n.null() {
		return nil, true
	}
	if n.kind != sequence {
		return nil, false
	}
	var out []includeRefs
	for _, item := range n.items {
		var in includeRefs
		if v, ok := item.str(); ok {
			in.paths = []string{v}
		} else {
			if item.kind != mapping || !onlyKeys(item, "path", "env_file", "project_directory") {
				return nil, false
			}
			var ok1, ok2 bool
			in.paths, ok1 = stringList(item.field("path"))
			in.env, ok2 = stringList(item.field("env_file"))
			if !ok1 || !ok2 {
				return nil, false
			}
			if d := item.field("project_directory"); !d.null() {
				if in.dir, ok = d.str(); !ok {
					return nil, false
				}
			}
		}
		if len(in.paths) == 0 {
			return nil, false
		}
		out = append(out, in)
	}
	return out, true
}

// interpolate resolves all values behind the pointers with one probe (step 1
// of SC-22). An empty result is refused unless the pointer is in optional.
func (s *scanner) interpolate(ctx context.Context, sc scope, at string, values []*string, optional map[*string]bool) error {
	if len(values) == 0 {
		return nil
	}
	raws := make([]string, len(values))
	for i, v := range values {
		raws[i] = *v
	}
	out, err := s.resolve(ctx, sc.chain, raws)
	if err != nil {
		if r, ok := errors.AsType[*rejection](err); ok {
			r.finding.Path = at
		}
		return err
	}
	if len(out) != len(raws) {
		return reject(compose.FindInputUnsupported, at)
	}
	for i, v := range out {
		bad := v == "" && !optional[values[i]] || len(v) > 4096 ||
			strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f })
		if bad {
			return reject(compose.FindInputUnsupported, at)
		}
		*values[i] = v
	}
	return nil
}

func remote(p string) bool {
	return strings.Contains(p, "://") || strings.HasPrefix(p, "oci:") || strings.HasPrefix(p, "github.com/") ||
		reSCPSource.MatchString(p)
}

func pointers(into []*string, list []string) []*string {
	for i := range list {
		into = append(into, &list[i])
	}
	return into
}

func (r *serviceRefs) pointers(into []*string) []*string {
	into = pointers(pointers(into, r.envFiles), r.labelFile)
	if r.extends {
		into = append(into, &r.service)
		if r.file != nil {
			into = append(into, r.file)
		}
	}
	return into
}

// file evaluates a main or included compose file.
func (s *scanner) file(ctx context.Context, sc scope, docs []*node, name string, ancestors []string) error {
	if err := s.topKeys(docs); err != nil {
		return err
	}
	var services []*serviceRefs
	var incs []includeRefs
	for _, doc := range docs {
		if _, has := doc.fields["include"]; has && s.oldIncludes && sc.depth >= 2 {
			return reject(compose.FindIncludeTooDeep, name)
		}
		found, ok := includes(doc.field("include"))
		if !ok {
			return reject(compose.FindInputUnsupported, name)
		}
		incs = append(incs, found...)
		section := doc.field("services")
		if !section.null() && section.kind != mapping {
			return reject(compose.FindInputUnsupported, name)
		}
		// All services, also those of inactive profiles.
		for _, service := range section.keyList() {
			n := section.field(service)
			for _, k := range n.keyList() {
				if err := s.use(service, k, n.field(k)); err != nil {
					return err
				}
			}
			r, ok := refs(service, n)
			if !ok {
				return reject(compose.FindInputUnsupported, name)
			}
			services = append(services, &r)
		}
	}
	var values []*string
	optional := map[*string]bool{}
	for _, r := range services {
		values = r.pointers(values)
	}
	for i := range incs {
		values = pointers(pointers(values, incs[i].paths), incs[i].env)
		values = append(values, &incs[i].dir)
		optional[&incs[i].dir] = true
	}
	// An unset project_directory is not probed.
	values = slices.DeleteFunc(values, func(v *string) bool { return optional[v] && *v == "" })
	if err := s.interpolate(ctx, sc, name, values, optional); err != nil {
		return err
	}
	for _, r := range services {
		if err := s.service(ctx, sc, r, docs, name, sc.base, nil); err != nil {
			return err
		}
	}
	for _, in := range incs {
		if err := s.include(ctx, sc, in, name, ancestors); err != nil {
			return err
		}
	}
	return nil
}

// service adds the files of a resolved service and follows its extends. docs,
// file and base are those of the file that declares it.
func (s *scanner) service(ctx context.Context, sc scope, r *serviceRefs, docs []*node, file, base string,
	chain []string) error {
	for _, p := range slices.Concat(r.envFiles, r.labelFile) {
		if _, err := s.read(join(base, p), maxEnvFileBytes, false); err != nil {
			return err
		}
	}
	if !r.extends {
		return nil
	}
	if r.file != nil {
		if remote(*r.file) {
			return reject(compose.FindRemoteSource, *r.file)
		}
		file = join(base, *r.file)
		f, err := s.read(file, compose.MaxYAML, false)
		if err != nil {
			return err
		}
		if f.Missing {
			return reject(compose.FindInputUnreadable, file)
		}
		if docs, err = parse(f.data); err != nil {
			return reject(compose.FindInputUnsupported, file)
		}
		if err := s.topKeys(docs); err != nil {
			return err
		}
		base = path.Dir(file)
	}
	key := file + "\x00" + r.service
	if slices.Contains(chain, key) {
		return reject(compose.FindIncludeCycle, file)
	}
	if s.extended++; s.extended > maxExtends {
		return reject(compose.FindInputLimit, file)
	}
	var next []*serviceRefs
	found := false
	for _, doc := range docs {
		section := doc.field("services")
		if section == nil || section.kind != mapping {
			continue
		}
		n, has := section.fields[r.service]
		if !has {
			continue
		}
		found = true
		for _, k := range n.keyList() {
			if err := s.use(r.service, k, n.field(k)); err != nil {
				return err
			}
		}
		nr, ok := refs(r.service, n)
		if !ok {
			return reject(compose.FindInputUnsupported, file)
		}
		next = append(next, &nr)
	}
	if !found {
		return reject(compose.FindInputUnsupported, file)
	}
	var values []*string
	for _, nr := range next {
		values = nr.pointers(values)
	}
	// The variables are those of the caller; include in this file is ignored.
	if err := s.interpolate(ctx, sc, file, values, nil); err != nil {
		return err
	}
	for _, nr := range next {
		if err := s.service(ctx, sc, nr, docs, file, base, append(chain, key)); err != nil {
			return err
		}
	}
	return nil
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// include opens a new context for one include entry.
func (s *scanner) include(ctx context.Context, sc scope, in includeRefs, parent string, ancestors []string) error {
	if s.contexts++; s.contexts > maxContexts {
		return reject(compose.FindInputLimit, parent)
	}
	for _, p := range in.paths {
		if remote(p) {
			return reject(compose.FindRemoteSource, p)
		}
	}
	// The base of all files of path, and what the mirror gets.
	base := path.Dir(join(sc.base, in.paths[0]))
	mirror := base
	if in.dir != "" {
		mirror = join(sc.base, in.dir)
		base = path.Clean(mirror)
		// K-3: Compose would silently use the parent of a missing folder.
		if !isDir(mirror) || !isDir(base) {
			return reject(compose.FindIncludeProjectDir, mirror)
		}
	}
	next := level{dir: mirror}
	for _, e := range in.env {
		p := join(sc.base, e)
		next.envFiles = append(next.envFiles, p)
		if p == devNull {
			continue
		}
		if _, err := s.read(p, maxEnvFileBytes, false); err != nil {
			return err
		}
	}
	// Without env_file Compose reads the .env of the project folder.
	if len(in.env) == 0 {
		if _, err := s.read(path.Join(base, ".env"), maxEnvFileBytes, true); err != nil {
			return err
		}
	}
	sub := scope{chain: append(slices.Clone(sc.chain), next), base: base, depth: sc.depth + 1}
	for _, p := range in.paths {
		file := join(sc.base, p)
		if slices.Contains(ancestors, path.Clean(file)) {
			return reject(compose.FindIncludeCycle, file)
		}
		f, err := s.read(file, compose.MaxYAML, false)
		if err != nil {
			return err
		}
		if f.Missing {
			return reject(compose.FindInputUnreadable, file)
		}
		docs, err := parse(f.data)
		if err != nil {
			return reject(compose.FindInputUnsupported, file)
		}
		if err := s.file(ctx, sub, docs, file, append(slices.Clone(ancestors), path.Clean(file))); err != nil {
			return err
		}
	}
	return nil
}
