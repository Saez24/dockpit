package compose

import "time"

// The record of the last successful deployment in project.json (spec §3.2).
// The check compares against it; deploying writes it. It holds hashes, no
// value, path or image reference.

type deployed struct {
	At           time.Time         `json:"at"`
	By           string            `json:"by"`
	Revision     string            `json:"revision"`
	VarsRevision string            `json:"varsRevision"`
	ModelHash    string            `json:"modelHash"`
	Profiles     []string          `json:"profiles"`
	Inputs       []deployedInput   `json:"inputs"`
	Warnings     []deployedWarning `json:"warnings"`
	Secrets      []deployedSecret  `json:"secrets"`
	Services     []deployedService `json:"services"`
	Volumes      []string          `json:"volumes"`
	// State names the files of this state, see deployedFiles.
	State string `json:"state,omitempty"`
}

type deployedInput struct {
	Path     string `json:"path"`     // SHA-256 of the path
	Resolved string `json:"resolved"` // SHA-256 of the resolved path
	Content  string `json:"content"`  // SHA-256 of the content, "" if missing
}

type deployedWarning struct {
	Code    string `json:"code"`
	Service string `json:"service"`
	Value   string `json:"value"` // SHA-256
}

type deployedSecret struct {
	Name string `json:"name"` // "secrets/<name>" or "configs/<name>"
	Hash string `json:"hash"`
}

type deployedService struct {
	Name    string `json:"name"`
	Ref     string `json:"ref"` // SHA-256 of the image reference
	ImageID string `json:"imageId"`
}

// takeover are the foreign containers an admin confirmed (§10).
type takeover struct {
	ContainerIDs []string  `json:"containerIds"`
	By           string    `json:"by"`
	At           time.Time `json:"at"`
}

func (d *deployed) valid() bool {
	if d == nil {
		return true
	}
	ok := !d.At.IsZero() && ValidRevision(d.Revision) && reSHA256(d.ModelHash) && (d.State == "" || ValidJobID(d.State))
	for _, in := range d.Inputs {
		ok = ok && reSHA256(in.Path) && reSHA256(in.Resolved) && (in.Content == "" || reSHA256(in.Content))
	}
	for _, w := range d.Warnings {
		ok = ok && reSHA256(w.Value)
	}
	for _, s := range d.Secrets {
		ok = ok && reSHA256(s.Hash)
	}
	return ok
}

func (t *takeover) valid() bool {
	if t == nil {
		return true
	}
	ok := !t.At.IsZero()
	for _, id := range t.ContainerIDs {
		ok = ok && reContainerID.MatchString(id)
	}
	return ok
}

// takeoverIDs returns the confirmed containers of p.
func (p *project) takeoverIDs() []string {
	if p.Takeover == nil {
		return nil
	}
	return p.Takeover.ContainerIDs
}
