package updatecheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Origin list: the proof per reference (spec §5.5). It is not a cache.
const (
	originsFile    = "update-origins.json"
	originsVersion = 1
	maxOriginsSize = 64 << 10
	maxOrigins     = 512
)

var errOriginsFull = errors.New("update origin list is full")

type originEntry struct {
	Canonical string    `json:"canonical"`
	Source    string    `json:"source"`
	User      string    `json:"user"`
	At        time.Time `json:"at"`
}

type originData struct {
	Version int           `json:"version"`
	Origins []originEntry `json:"origins"`
}

// validate checks syntax only; policy.registries is checked when an entry is
// used (CU-1), so removing a registry does not invalidate the list.
func (e originEntry) validate() error {
	p, code := dockeredit.ParsePullRef(e.Canonical)
	if code != "" || p.Canonical != e.Canonical || p.Tag == "" || p.Digest != "" ||
		(e.Source != OriginPulled && e.Source != OriginConsent) || !dockeredit.ValidActor(e.User) || e.At.IsZero() {
		return errors.New("update origin entry")
	}
	return nil
}

func parseOrigins(data []byte) (map[string]originEntry, error) {
	var f originData
	if err := dockeredit.DecodeStrict(bytes.NewReader(data), maxOriginsSize, &f); err != nil {
		return nil, fmt.Errorf("decode update origins: %w", err)
	}
	if f.Version != originsVersion || len(f.Origins) > maxOrigins {
		return nil, errors.New("update origins header")
	}
	out := make(map[string]originEntry, len(f.Origins))
	for _, e := range f.Origins {
		if err := e.validate(); err != nil {
			return nil, err
		}
		if _, dup := out[e.Canonical]; dup {
			return nil, errors.New("duplicate update origin")
		}
		out[e.Canonical] = e
	}
	return out, nil
}

// originStore serialises read, change and write of the list, so the pull job
// and origins.set never overwrite each other (spec §5.5).
type originStore struct {
	mu    sync.Mutex
	files *dockeredit.StateFiles
}

// load returns the list. An unreadable or invalid file is an error: then no
// reference has a proof, and the file is left as it is.
func (o *originStore) load() (map[string]originEntry, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.loadLocked()
}

func (o *originStore) loadLocked() (map[string]originEntry, error) {
	data, err := o.files.Read(originsFile, maxOriginsSize)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]originEntry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read update origins: %w", err)
	}
	return parseOrigins(data)
}

// update applies change to the current list and writes the result. An error
// of change writes nothing.
func (o *originStore) update(change func(map[string]originEntry) error) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	list, err := o.loadLocked()
	if err != nil {
		return err
	}
	before := len(list)
	if err := change(list); err != nil {
		return err
	}
	f := originData{Version: originsVersion, Origins: []originEntry{}}
	for _, k := range slices.Sorted(maps.Keys(list)) {
		if err := list[k].validate(); err != nil {
			return err
		}
		f.Origins = append(f.Origins, list[k])
	}
	data, err := json.Marshal(f)
	if err != nil {
		return fmt.Errorf("encode update origins: %w", err)
	}
	// Removing entries must always work; only growth can hit the limits.
	if len(list) > before && (len(list) > maxOrigins || len(data) > maxOriginsSize) {
		return errOriginsFull
	}
	if err := o.files.Write(originsFile, data); err != nil {
		return fmt.Errorf("write update origins: %w", err)
	}
	return nil
}
