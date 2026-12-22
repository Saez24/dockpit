package updatecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Proofs of origin per image (registry spec §6.4): the digests Dockpit loaded
// itself or found in the registry. In the containerd store a locally built
// image carries RepoDigests too, so only such a proof tells the two apart.
const (
	proofsFile    = "update-proofs.json"
	proofsVersion = 1
	maxProofsSize = 128 << 10
	maxProofs     = 512
	// seenRefresh is how old a proof must be before seeing it again rewrites
	// the file.
	seenRefresh = 24 * time.Hour
)

// Sources of a proof.
const (
	proofPulled = "pulled"
	proofSeen   = "seen"
)

var errProofsInvalid = errors.New("update proof list is invalid")

type proofEntry struct {
	// Canonical is the repository <domain>/<path>, without tag or digest.
	Canonical string    `json:"canonical"`
	Digest    string    `json:"digest"`
	Source    string    `json:"source"`
	At        time.Time `json:"at"`
}

func (e proofEntry) key() string { return e.Canonical + "@" + e.Digest }

func (e proofEntry) valid() bool {
	p, code := dockeredit.ParsePullRef(e.key())
	return code == "" && p.FromImage == e.Canonical && p.Tag == "" && reDigest.MatchString(e.Digest) &&
		(e.Source == proofPulled || e.Source == proofSeen) && !e.At.IsZero()
}

type proofData struct {
	Version int          `json:"version"`
	Entries []proofEntry `json:"entries"`
}

func parseProofs(data []byte) (map[string]proofEntry, error) {
	var f proofData
	if err := dockeredit.DecodeStrict(bytes.NewReader(data), maxProofsSize, &f); err != nil {
		return nil, fmt.Errorf("%w: %w", errProofsInvalid, err)
	}
	if f.Version != proofsVersion || len(f.Entries) > maxProofs {
		return nil, fmt.Errorf("%w: header", errProofsInvalid)
	}
	out := make(map[string]proofEntry, len(f.Entries))
	for _, e := range f.Entries {
		if _, dup := out[e.key()]; dup || !e.valid() {
			return nil, fmt.Errorf("%w: entry", errProofsInvalid)
		}
		out[e.key()] = e
	}
	return out, nil
}

// encodeProofs writes the entries in a stable order; above a limit the oldest
// ones are dropped from entries.
func encodeProofs(entries map[string]proofEntry) ([]byte, error) {
	oldest := slices.SortedFunc(maps.Values(entries), func(a, b proofEntry) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.key(), b.key())
	})
	for {
		f := proofData{Version: proofsVersion, Entries: []proofEntry{}}
		for _, k := range slices.Sorted(maps.Keys(entries)) {
			f.Entries = append(f.Entries, entries[k])
		}
		data, err := json.Marshal(f)
		if err != nil {
			return nil, fmt.Errorf("encode update proofs: %w", err)
		}
		if len(entries) <= maxProofs && len(data) <= maxProofsSize {
			return data, nil
		}
		drop := max(len(entries)-maxProofs, 1)
		for _, e := range oldest[:drop] {
			delete(entries, e.key())
		}
		oldest = oldest[drop:]
	}
}

// proofStore serialises read, change and write of the list; the pull job, the
// check run and compose jobs all add to it.
type proofStore struct {
	mu    sync.Mutex
	files *dockeredit.StateFiles // nil if the state directory is unusable
	log   *slog.Logger
}

func (p *proofStore) load() (map[string]proofEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loadLocked()
}

func (p *proofStore) loadLocked() (map[string]proofEntry, error) {
	if p.files == nil {
		return nil, errors.New("no state directory")
	}
	data, err := p.files.Read(proofsFile, maxProofsSize)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]proofEntry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read update proofs: %w", err)
	}
	return parseProofs(data)
}

// add records the references repo@digest. An invalid file is replaced: losing
// proofs only adds warnings. One that cannot be read is left alone.
func (p *proofStore) add(source string, refs []string, now time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	list, err := p.loadLocked()
	if errors.Is(err, errProofsInvalid) {
		// The error is left out: it can quote the file.
		p.log.Warn("update proofs invalid, list is started anew", "file", proofsFile)
		list, err = map[string]proofEntry{}, nil
	}
	if err != nil {
		return err
	}
	changed := false
	for _, ref := range refs {
		r, code := dockeredit.ParsePullRef(ref)
		if code != "" {
			continue
		}
		e := proofEntry{Canonical: r.FromImage, Digest: r.Digest, Source: source, At: now.UTC()}
		if !e.valid() {
			continue
		}
		if old, ok := list[e.key()]; ok {
			if now.Sub(old.At) < seenRefresh {
				continue
			}
			if old.Source == proofPulled {
				e.Source = proofPulled
			}
		}
		list[e.key()], changed = e, true
	}
	if !changed {
		return nil
	}
	data, err := encodeProofs(list)
	if err != nil {
		return err
	}
	if err := p.files.Write(proofsFile, data); err != nil {
		return fmt.Errorf("write update proofs: %w", err)
	}
	return nil
}

func (s *Service) record(source string, refs []string) {
	if s.proofs.files == nil || len(refs) == 0 {
		return
	}
	if err := s.proofs.add(source, refs, time.Now()); err != nil {
		s.log.Warn("update proofs not recorded", "error", err)
	}
}

// RecordLoaded notes the images Dockpit loaded itself, as repo@digest
// references: the helper's pull job and a compose run with pull "always".
// It never fails the caller.
func (s *Service) RecordLoaded(repoDigests ...string) { s.record(proofPulled, repoDigests) }

// judge reports whether an image with these digests of repo has no proof of
// origin. repo is "" for a reference that names no readable repository.
type judge func(repo string, digests []string) bool

// judge takes one look at the image store and, if needed, at the proofs. In
// the classic store RepoDigests only come from a pull or a push, so nothing
// is unverified there. An unclear store or an unreadable list fails closed.
func (s *Service) judge(ctx context.Context) judge {
	containerd, err := s.engine.ContainerdStore(ctx)
	if err != nil {
		s.log.Warn("update check: image store unclear", "error", err)
	} else if !containerd {
		return func(string, []string) bool { return false }
	}
	var proofs map[string]proofEntry
	if err == nil {
		if proofs, err = s.proofs.load(); err != nil {
			s.log.Warn("update proofs unusable: no image has a proof", "error", err)
		}
	}
	return func(repo string, digests []string) bool {
		return !slices.ContainsFunc(digests, func(d string) bool {
			_, ok := proofs[repo+"@"+d]
			return ok
		})
	}
}

// Unverified returns a judge for the images of a compose model: it reports
// whether the image that ref names, with these RepoDigests, has no proof of
// origin (registry spec §6.4). The store and the proofs are read once.
func (s *Service) Unverified(ctx context.Context) func(ref string, repoDigestEntries []string) bool {
	unverified := s.judge(ctx)
	return func(ref string, entries []string) bool {
		repo := repository(ref)
		return unverified(repo, repoDigests(entries, repo))
	}
}

// repository returns <domain>/<path> of an image reference, "" if it cannot
// be read.
func repository(ref string) string {
	if !strings.Contains(ref, "@") && !hasTag(ref) {
		ref += ":latest"
	}
	p, code := dockeredit.ParsePullRef(ref)
	if code != "" {
		return ""
	}
	return p.FromImage
}
