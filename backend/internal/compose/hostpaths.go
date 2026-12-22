package compose

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// maxNewFolders bounds the folders one deployment creates.
const maxNewFolders = dockeredit.MaxStackFolders

// reShellSafe are paths a copy command may name.
var reShellSafe = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

// bindUse is one bind mount or volume device with its resolved source.
type bindUse struct {
	service, target  string
	written          string
	info             resolved
	readOnly, volume bool
}

// pathCheck evaluates the host paths of one model (spec §7).
type pathCheck struct {
	m        *model
	r        *resolver
	f        *findings
	w        *warningList
	actor    account
	policy   *dockeredit.Policy
	folders  dockeredit.StackFolderMaker
	sockets  []string
	existing map[string]dockeredit.VolumeInfo // volumes that exist, by name
	// unreadable are bind sources the admin cannot read, files the secrets
	// and configs files as the worker saw them.
	unreadable map[string]bool
	files      map[string]ModelFile

	binds       []bindUse
	newFolders  []string
	secretFiles map[string]string // "secrets/<name>" → hash of the content
	// secretStates are the same files as inputs.
	secretStates []inputState
}

// secretInputs are the files of the secrets and configs, each once.
func (c *pathCheck) secretInputs() []inputState {
	out := slices.Clone(c.secretStates)
	slices.SortFunc(out, func(a, b inputState) int { return strings.Compare(a.Path, b.Path) })
	return slices.CompactFunc(out, func(a, b inputState) bool { return a.Path == b.Path })
}

// bind checks one source and records it. It reports false for a refused one.
func (c *pathCheck) bind(u bindUse, key string) bool {
	info, code := c.r.resolve(u.written)
	if code == "" && strings.ContainsRune(info.path, '$') {
		code = FindPathInvalid
	}
	if code != "" {
		c.f.add(Finding{Code: code, Service: u.service, Key: key, Path: u.written})
		return false
	}
	u.info = info
	c.binds = append(c.binds, u)
	return true
}

func mode(readOnly bool) string {
	if readOnly {
		return "ro"
	}
	return "rw"
}

// services checks the mounts of every service.
func (c *pathCheck) services() {
	for _, name := range slices.Sorted(maps.Keys(c.m.services)) {
		s := c.m.services[name]
		for _, v := range list(s["volumes"]) {
			mount := obj(v)
			switch text(mount["type"]) {
			case "bind":
				c.serviceBind(name, text(s["user"]), mount)
			case "volume":
				c.subpath(name, mount)
			case "tmpfs", "image", "npipe", "cluster":
			default:
				c.f.add(Finding{Code: FindVolumeUnsupported, Service: name, Key: "volumes"})
			}
		}
	}
}

func (c *pathCheck) serviceBind(service, user string, mount object) {
	options := maps.Clone(obj(mount["bind"]))
	delete(options, "create_host_path")
	u := bindUse{service: service, target: unescape(text(mount["target"])), written: unescape(text(mount["source"])),
		readOnly: isTrue(mount["read_only"])}
	if !c.bind(u, "volumes") {
		return
	}
	u = c.binds[len(c.binds)-1]
	source, info := u.info.path, u.info
	add := func(code, level string, value any) { c.w.add(code, level, service, "volumes", value, nil) }
	value := object{"source": source, "target": u.target, "mode": mode(u.readOnly), "options": options}
	level := LevelNormal
	if c.r.high(source) {
		level = LevelHigh
	}
	switch {
	case slices.Contains(c.sockets, source):
		add(WarnBindSocket, LevelHigh, value)
	default:
		add(WarnBind, level, value)
	}
	for _, k := range []string{"propagation", "selinux", "recursive"} {
		if present(options[k]) {
			add(WarnBindOption, LevelNormal, value)
			break
		}
	}
	if c.unreadable[u.written] {
		add(WarnBindUnreadable, LevelNormal, value)
	}
	if info.parentOthers {
		add(WarnParentWritable, LevelNormal, object{"source": source})
	}
	if c.policy != nil && !slices.ContainsFunc(c.policy.BindRoots, func(r string) bool { return within(source, r) }) {
		add(WarnPolicyBindRoot, LevelNormal, value)
	}
	if info.exists {
		return
	}
	if !c.creatable(u) {
		finding := Finding{Code: FindBindMissing, Service: service, Key: "volumes", Path: source}
		if reShellSafe.MatchString(source) {
			finding.Command = "mkdir -p '" + source + "'"
		}
		c.f.add(finding)
		return
	}
	if !slices.Contains(c.newFolders, source) {
		if len(c.newFolders) >= maxNewFolders {
			c.f.add(Finding{Code: FindModelLimit, Service: service, Key: "volumes"})
			return
		}
		c.newFolders = append(c.newFolders, source)
	}
	// A container that runs as someone else cannot write into the new folder.
	uid, _, _ := strings.Cut(user, ":")
	if uid != "" && uid != "0" && uid != "root" && uid != strconv.FormatUint(uint64(c.actor.uid), 10) {
		c.w.add(WarnBindOwnerManual, LevelNormal, service, "user", object{"source": source, "user": user}, nil)
	}
}

// creatable applies EF-10 and EF-11 to a missing bind source.
func (c *pathCheck) creatable(u bindUse) bool {
	p := u.info.path
	if u.readOnly || u.volume || u.info.linked || p != path.Clean(u.written) || c.folders == nil ||
		!within(p, c.actor.home) || p == c.actor.home || strings.Contains(path.Base(p), ".") ||
		strings.Contains(strings.TrimPrefix(p, c.actor.home), "/.") ||
		!c.folders.Creatable(c.actor.name, p) || c.folders.Reserved(p) {
		return false
	}
	// Every existing folder from the home down is the admin's or root's, on
	// one file system and writable by nobody else.
	var home, anchor *pathStat
	for i := range u.info.chain {
		s := &u.info.chain[i]
		if s.path == c.actor.home {
			home = s
		}
		if home == nil {
			continue
		}
		if !s.isDir() || s.others || s.dev != home.dev {
			return false
		}
		anchor = s
	}
	if anchor == nil || anchor.mode&syscall.S_ISGID != 0 {
		return false
	}
	fd, err := syscall.Open(c.r.real(anchor.path), oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer syscall.Close(fd) // O_PATH descriptor
	inherited, err := dockeredit.HasDefaultACL(fd)
	return err == nil && !inherited
}

// bindVolume reports the device of a local volume that dockerd binds.
func bindDevice(driver string, opts map[string]string) (string, bool) {
	if driver != "" && driver != "local" {
		return "", false
	}
	parts := strings.Split(opts["o"], ",")
	if slices.Contains(parts, "bind") || slices.Contains(parts, "rbind") {
		return opts["device"], true
	}
	return "", false
}

// subpath checks device plus subpath like a bind source.
func (c *pathCheck) subpath(service string, mount object) {
	sub := unescape(text(obj(mount["volume"])["subpath"]))
	if sub == "" {
		return
	}
	v := c.m.volumes[text(mount["source"])]
	if v == nil {
		return
	}
	name := unescape(text(v["name"]))
	driver, opts := unescape(text(v["driver"])), modelOptions(v)
	if existing, ok := c.existing[name]; ok {
		driver, opts = existing.Driver, existing.Options
	}
	device, is := bindDevice(driver, opts)
	if !is || !path.IsAbs(device) {
		return // refused by the volume check if not absolute
	}
	c.bind(bindUse{service: service, target: unescape(text(mount["target"])),
		written:  strings.TrimSuffix(device, "/") + "/" + strings.TrimPrefix(sub, "/"),
		readOnly: isTrue(mount["read_only"]), volume: true}, "volumes")
}

// modelOptions are the driver_opts of a volume or network of the model.
func modelOptions(entry object) map[string]string {
	out := map[string]string{}
	for k, v := range obj(entry["driver_opts"]) {
		out[k] = unescape(scalarText(v))
	}
	return out
}

// volumeRule is the judgement of SC-21 about the options of a local volume.
type volumeRule struct {
	code string // refusal
	// bind is the device that is a bind source, device one that is a block
	// device; both are checked like a bind.
	bind, device string
	// paths are further absolute paths to check against the deny rules.
	paths []string
	high  bool
}

var (
	remoteFS = set("nfs", "nfs4", "cifs")
	diskFS   = set("ext2", "ext3", "ext4", "xfs", "btrfs", "vfat", "exfat")
	nameFS   = set("tmpfs", "overlay")
	layerKey = set("lowerdir", "lowerdir+", "datadir+", "upperdir", "workdir")
)

// volumeOptions judges type, o and device of a volume of the driver local.
func volumeOptions(opts map[string]string) volumeRule {
	var out volumeRule
	typ, o, device := opts["type"], opts["o"], opts["device"]
	if strings.ContainsAny(o+device, "\\\"$") {
		return volumeRule{code: FindPathInvalid}
	}
	var bound bool
	for _, part := range strings.Split(o, ",") {
		key, value, has := strings.Cut(part, "=")
		switch {
		case part == "bind" || part == "rbind":
			bound = true
		case layerKey[key]:
			for _, entry := range strings.FieldsFunc(value, func(r rune) bool { return r == ':' }) {
				if !path.IsAbs(entry) {
					return volumeRule{code: FindPathInvalid}
				}
				out.paths = append(out.paths, entry)
			}
			out.high = true
		case has && path.IsAbs(value):
			out.paths = append(out.paths, value)
		}
	}
	switch {
	case bound:
		if !path.IsAbs(device) {
			return volumeRule{code: FindPathInvalid}
		}
		out.bind = device
	case nameFS[typ], remoteFS[typ]:
	case diskFS[typ]:
		if !path.IsAbs(device) {
			return volumeRule{code: FindPathInvalid}
		}
		out.device, out.high = device, true
	case typ == "zfs":
		out.high = true
	case typ == "" && device == "":
	default:
		return volumeRule{code: FindVolumeUnsupported}
	}
	return out
}

// maskOptions hides passwords of mount options.
func maskOptions(opts map[string]string) map[string]string {
	out := maps.Clone(opts)
	if o, ok := out["o"]; ok {
		parts := strings.Split(o, ",")
		for i, part := range parts {
			key, _, has := strings.Cut(part, "=")
			if has && (strings.HasPrefix(strings.ToLower(key), "pass") || strings.EqualFold(key, "cred")) {
				parts[i] = key + "=•••"
			}
		}
		out["o"] = strings.Join(parts, ",")
	}
	return out
}

// volume checks the options of one volume: those of the model and, if it
// exists, the actual ones.
func (c *pathCheck) volume(key string, entry object) {
	name := unescape(text(entry["name"]))
	check := func(driver string, opts map[string]string) {
		if driver != "" && driver != "local" {
			c.w.add(WarnVolumeDriver, LevelNormal, "", key,
				object{"name": name, "driver": driver, "options": opts},
				object{"name": name, "driver": driver, "options": slices.Sorted(maps.Keys(opts))})
			return
		}
		if len(opts) == 0 {
			return
		}
		rule := volumeOptions(opts)
		if rule.code != "" {
			c.f.add(Finding{Code: rule.code, Key: "volumes." + key, Name: name})
			return
		}
		for _, p := range rule.paths {
			if _, code := c.r.resolve(p); code != "" {
				c.f.add(Finding{Code: code, Key: "volumes." + key, Name: name, Path: p})
			}
		}
		high := rule.high
		for _, source := range []string{rule.bind, rule.device} {
			if source == "" || !c.bind(bindUse{written: source, volume: true}, "volumes."+key) {
				continue
			}
			u := c.binds[len(c.binds)-1]
			high = high || c.r.high(u.info.path) || slices.Contains(c.sockets, u.info.path)
			// Docker creates no missing device (EF-10).
			if !u.info.exists {
				c.f.add(Finding{Code: FindBindMissing, Key: "volumes." + key, Name: name, Path: u.info.path})
			}
			if c.unreadable[source] {
				c.w.add(WarnBindUnreadable, LevelNormal, "", key, object{"source": u.info.path}, nil)
			}
		}
		level := LevelNormal
		if high {
			level = LevelHigh
		}
		c.w.add(WarnVolumeOpts, level, "", key,
			object{"name": name, "driver": "local", "options": opts},
			object{"name": name, "driver": "local", "options": maskOptions(opts)})
	}
	if !isTrue(entry["external"]) {
		check(unescape(text(entry["driver"])), modelOptions(entry))
	}
	if existing, ok := c.existing[name]; ok {
		check(existing.Driver, existing.Options)
	}
}

// secretsFiles checks the file of every secret and config (S-2) and puts the
// resolved path into the model.
func (c *pathCheck) secretsFiles() {
	for _, section := range []struct {
		key     string
		entries map[string]object
	}{{"secrets", c.m.secrets}, {"configs", c.m.confs}} {
		for _, name := range slices.Sorted(maps.Keys(section.entries)) {
			entry := section.entries[name]
			if _, ok := entry["file"]; !ok {
				continue
			}
			written := unescape(text(entry["file"]))
			key := section.key + "." + name + ".file"
			info, code := c.r.resolve(written)
			switch {
			case code == "" && strings.ContainsRune(info.path, '$'):
				code = FindPathInvalid
			case code == "" && (!info.exists || c.files[written].State != FileReadOK):
				code = FindSecretUnreadable
			}
			if code != "" {
				c.f.add(Finding{Code: code, Key: key, Path: written})
				continue
			}
			c.secretFiles[section.key+"/"+name] = c.files[written].SHA256
			c.secretStates = append(c.secretStates, inputState{
				InputFile: InputFile{Path: written, SHA256: c.files[written].SHA256}, info: info})
			if info.path != path.Clean(written) {
				entry["file"] = escape(info.path)
			}
		}
	}
}

// recheck applies the deny rules to every path of the finished model (SC-18).
func (c *pathCheck) recheck() {
	var paths []string
	for _, s := range c.m.services {
		for _, v := range list(s["volumes"]) {
			if mount := obj(v); text(mount["type"]) == "bind" {
				paths = append(paths, unescape(text(mount["source"])))
			}
		}
	}
	for _, entries := range []map[string]object{c.m.secrets, c.m.confs} {
		for _, e := range entries {
			if _, ok := e["file"]; ok {
				paths = append(paths, unescape(text(e["file"])))
			}
		}
	}
	slices.Sort(paths)
	for _, p := range slices.Compact(paths) {
		_, code := c.r.resolve(p)
		reported := func(f Finding) bool { return f.Code == code && f.Path == p }
		if code != "" && !slices.ContainsFunc(c.f.list, reported) {
			c.f.add(Finding{Code: code, Path: p})
		}
	}
}
