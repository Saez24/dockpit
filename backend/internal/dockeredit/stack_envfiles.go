package dockeredit

// Sources of a [StackEnvFile].
const (
	StackEnvProject = "project" // below the Compose project directory
	StackEnvUI      = "ui"      // below a release made in the web UI
	StackEnvPolicy  = "policy"  // below a secretRoots entry of the policy
)

// Bounds of the env file list of an import, shared by the helper and
// dockpitd. 512 is every entry an accepted stack can have (16 services with
// 32 env files each).
const (
	MaxStackEnvFiles     = 512
	MaxStackEnvNameBytes = 64 << 10 // sum of all names
)

// StackEnvFile names one env file an import read from the host for a
// service. Name is relative to the project directory or secret root given by
// Source; it is never absolute and never holds contents.
type StackEnvFile struct {
	Service string `json:"service"`
	Name    string `json:"name"`
	Source  string `json:"source"`
}

// StackImportResult is the answer of an import, its preview before the first
// deployment.
type StackImportResult struct {
	Revision string         `json:"revision"`
	Findings []StackFinding `json:"findings"`
	EnvFiles []StackEnvFile `json:"envFiles"`
	// EnvFilesTruncated reports that EnvFiles leaves out files that were
	// read, because of the list bounds.
	EnvFilesTruncated bool `json:"envFilesTruncated"`
}

// boundStackEnvFiles cuts files to the list bounds and reports whether it
// left anything out. The result is never nil.
func boundStackEnvFiles(files []StackEnvFile) ([]StackEnvFile, bool) {
	size := 0
	for i, f := range files {
		size += len(f.Name)
		if i >= MaxStackEnvFiles || size > MaxStackEnvNameBytes {
			return append([]StackEnvFile{}, files[:i]...), true
		}
	}
	return append([]StackEnvFile{}, files...), false
}
