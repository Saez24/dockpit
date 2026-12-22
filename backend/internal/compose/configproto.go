package compose

import (
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
)

// The protocol between helper and config worker: the worker writes the ready
// line, the helper sends one [ConfigPlan] on stdin and closes it, and the
// worker answers with one [ConfigAnswer] as a line of JSON. The worker runs
// Compose under the UID of the admin, so its answer is untrusted (SC-16): it
// carries raw data only, the helper decides.

// Codes of a config answer.
const (
	ConfigOK = "ok"
	// ConfigRejected: the input files are not acceptable, see Findings.
	ConfigRejected = "rejected"
	// ConfigFailed: Compose refused the files, see Output.
	ConfigFailed = "config_failed"
	// ConfigConflict: an input file changed during the run.
	ConfigConflict = "conflict"
	// ConfigSandbox: the unit is not locked down as required (SC-20).
	ConfigSandbox = "sandbox_incomplete"
	ConfigError   = "failed"
)

var configCodes = []string{ConfigOK, ConfigRejected, ConfigFailed, ConfigConflict, ConfigSandbox, ConfigError}

// Results of the access check of a file the model names.
const (
	FileReadOK         = "ok"
	FileReadUnreadable = "unreadable"
	FileReadMissing    = "missing"
	FileReadInvalid    = "invalid"
)

// Bounds of the config protocol.
const (
	MaxConfigPlan   = 1 << 20
	MaxConfigAnswer = 3<<20 + 128<<10
	MaxModel        = 2 << 20
	maxKeys         = 4000
	maxLines        = 4000
	// MaxAccessFiles bounds the secrets and configs files of a model.
	MaxAccessFiles = 128
)

// ConfigPlan is what the config worker gets on stdin.
type ConfigPlan struct {
	UID uint32 `json:"uid"`
	// Home is the home of the owner of the stack; Compose gets it as HOME.
	Home string `json:"home"`
	Dir  string `json:"dir"`
	File string `json:"file"`
	Name string `json:"name"`
	// Version is the Compose version the availability check found.
	Version  string            `json:"version"`
	YAML     []byte            `json:"yaml"`
	Vars     map[string]string `json:"vars"`
	Profiles []string          `json:"profiles"`
	// Access, if set, asks for no model: the worker only reads the files and
	// tries the bind sources of the deployed one.
	Access *AccessPlan `json:"access,omitempty"`
}

// AccessPlan names the paths a model hands to containers.
type AccessPlan struct {
	Files []string `json:"files"`
	Binds []string `json:"binds"`
}

// Validate checks the plan.
func (p ConfigPlan) Validate() error {
	switch {
	case p.UID < minUID || p.UID > maxUID:
		return errors.New("plan: invalid uid")
	case !validHome(p.Home):
		return errors.New("plan: invalid home")
	case dirBelow("/home", p.Dir) != "":
		return errors.New("plan: invalid folder")
	case !ValidFile(p.File) || !ValidName(p.Name):
		return errors.New("plan: invalid name")
	case len(p.YAML) > MaxYAML || len(p.Profiles) > maxProfiles:
		return errors.New("plan: too large")
	case slices.ContainsFunc(p.Profiles, func(s string) bool { return !ValidProfile(s) }):
		return errors.New("plan: invalid profile")
	case p.Access != nil && (len(p.YAML) != 0 || len(p.Access.Files) > MaxAccessFiles || len(p.Access.Binds) > MaxBinds ||
		slices.ContainsFunc(slices.Concat(p.Access.Files, p.Access.Binds), func(s string) bool { return !path.IsAbs(s) })):
		return errors.New("plan: invalid access")
	case checkVars(p.Vars) != nil:
		return errors.New("plan: invalid variable")
	}
	return nil
}

// ConfigVariable is a variable the files use; default values stay in the
// worker.
type ConfigVariable struct {
	Name       string `json:"name"`
	Required   bool   `json:"required"`
	HasDefault bool   `json:"hasDefault"`
}

// InputFile is a file Compose reads to build the model.
type InputFile struct {
	// Path is the path as it is opened; absolute ones are not cleaned.
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Missing bool   `json:"missing"`
	// Dotenv marks the .env an include reads without env_file.
	Dotenv bool `json:"dotenv"`
}

// KeyUse is a key of the top level (Service "") or of a service in one of the
// parsed files.
type KeyUse struct {
	Service string `json:"service"`
	Key     string `json:"key"`
	// On is set for a use_api_socket of a service that is not literally false
	// or empty (UR-8).
	On bool `json:"on,omitempty"`
}

// ModelFile is the result of the access check, as the admin, of a secrets or
// configs file of the model.
type ModelFile struct {
	Path   string `json:"path"`
	State  string `json:"state"`
	SHA256 string `json:"sha256"`
}

// ConfigAnswer is the answer of the config worker.
type ConfigAnswer struct {
	Code     string    `json:"code"`
	Findings []Finding `json:"findings"`
	// Output is what Compose wrote to stderr; it can hold values.
	Output    []byte           `json:"output"`
	Profiles  []string         `json:"profiles"`
	Variables []ConfigVariable `json:"variables"`
	Model     json.RawMessage  `json:"model"`
	Inputs    []InputFile      `json:"inputs"`
	Keys      []KeyUse         `json:"keys"`
	// DeclaredName is the top level name of the main file, as written.
	DeclaredName string `json:"declaredName"`
	// DotenvDiff names the variables in which the .env of the folder differs
	// from the stored ones.
	DotenvDiff []string `json:"dotenvDiff"`
	// Lines maps "services/<name>/<key>" and "<top>/<name>" of the main file.
	Lines map[string]int `json:"lines"`
	Files []ModelFile    `json:"files"`
	// Unreadable are bind sources the admin cannot read.
	Unreadable []string `json:"unreadable"`
}

var reSHA256 = func(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}

func printablePath(p string) bool {
	return path.IsAbs(p) && len(p) <= maxDirLen && !strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// check validates the bounds and the form of an untrusted answer.
func (a *ConfigAnswer) check() error {
	bad := func(what string) error { return errors.New("config answer: invalid " + what) }
	if !slices.Contains(configCodes, a.Code) {
		return bad("code")
	}
	if len(a.Findings) > MaxFindings || len(a.Output) > MaxRawOutput || len(a.Model) > MaxModel ||
		len(a.Keys) > maxKeys || len(a.Lines) > maxLines || len(a.DeclaredName) > 256 {
		return bad("size")
	}
	if len(a.Profiles) > 128 || len(a.Variables) > 512 || len(a.DotenvDiff) > 512 || len(a.Unreadable) > MaxBinds ||
		len(a.Files) > 128 || len(a.Inputs) > MaxInputs {
		return bad("list size")
	}
	for _, f := range a.Findings {
		if !scanFindingCodes[f.Code] {
			return bad("finding")
		}
	}
	for _, p := range a.Profiles {
		if !ValidProfile(p) {
			return bad("profile")
		}
	}
	for _, v := range a.Variables {
		if !ValidKeyForm(v.Name) {
			return bad("variable")
		}
	}
	for _, k := range a.DotenvDiff {
		if !ValidKeyForm(k) {
			return bad("variable")
		}
	}
	seen := map[string]bool{}
	for _, in := range a.Inputs {
		if !printablePath(in.Path) || seen[in.Path] || in.Missing != (in.SHA256 == "") ||
			!in.Missing && !reSHA256(in.SHA256) {
			return bad("input")
		}
		seen[in.Path] = true
	}
	for _, f := range a.Files {
		states := []string{FileReadOK, FileReadUnreadable, FileReadMissing, FileReadInvalid}
		if !slices.Contains(states, f.State) || (f.State == FileReadOK) != reSHA256(f.SHA256) {
			return bad("file")
		}
	}
	return nil
}
