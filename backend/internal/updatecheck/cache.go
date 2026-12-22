package updatecheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Cache file of the check results (spec §6.3).
const (
	cacheFile       = "update-check.json"
	cacheVersion    = 1
	maxCacheSize    = 256 << 10
	maxCacheEntries = 256
)

type cacheEntry struct {
	Canonical    string    `json:"canonical"`
	RemoteDigest string    `json:"remoteDigest"`
	CheckedAt    time.Time `json:"checkedAt,omitzero"` // last success
	AttemptedAt  time.Time `json:"attemptedAt"`
	Code         string    `json:"code"` // of the last attempt, "" on success
}

type cacheData struct {
	Version int          `json:"version"`
	Entries []cacheEntry `json:"entries"`
}

func validCode(c string) bool {
	switch c {
	case "", CodeImageNotFound, CodeRegistryRateLimited, CodeRegistryUnreachable, CodeRegistryInsecure,
		CodeTimeout, CodeCheckFailed, CodeRegistryAuthFailed:
		return true
	}
	return false
}

// parseCache decodes the cache strictly. One bad entry rejects the whole
// file: it is only a cache and is rebuilt. A well-formed entry of a registry
// that is no longer allowed is dropped on its own (registry spec §3.1).
func parseCache(data []byte, registries []string, now time.Time) (map[string]cacheEntry, error) {
	var f cacheData
	if err := dockeredit.DecodeStrict(bytes.NewReader(data), maxCacheSize, &f); err != nil {
		return nil, fmt.Errorf("decode update cache: %w", err)
	}
	if f.Version != cacheVersion || len(f.Entries) > maxCacheEntries {
		return nil, errors.New("update cache header")
	}
	out := make(map[string]cacheEntry, len(f.Entries))
	for _, e := range f.Entries {
		p, code := dockeredit.ParsePullRef(e.Canonical)
		_, dup := out[e.Canonical]
		if dup || code != "" || p.Canonical != e.Canonical || p.PinnedByDigest ||
			(e.RemoteDigest != "" && (!reDigest.MatchString(e.RemoteDigest) || e.CheckedAt.IsZero())) ||
			e.AttemptedAt.IsZero() || e.AttemptedAt.After(now) || e.CheckedAt.After(now) || !validCode(e.Code) {
			return nil, errors.New("update cache entry")
		}
		if !slices.Contains(registries, p.Domain) {
			continue
		}
		out[e.Canonical] = e
	}
	return out, nil
}

// encodeCache writes entries in a stable order. Above the entry limit the
// entries attempted longest ago are dropped from entries.
func encodeCache(entries map[string]cacheEntry) ([]byte, error) {
	for len(entries) > maxCacheEntries {
		oldest := slices.MinFunc(slices.Collect(maps.Values(entries)), func(a, b cacheEntry) int {
			if c := a.AttemptedAt.Compare(b.AttemptedAt); c != 0 {
				return c
			}
			return strings.Compare(a.Canonical, b.Canonical)
		})
		delete(entries, oldest.Canonical)
	}
	f := cacheData{Version: cacheVersion, Entries: []cacheEntry{}}
	for _, k := range slices.Sorted(maps.Keys(entries)) {
		f.Entries = append(f.Entries, entries[k])
	}
	data, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("encode update cache: %w", err)
	}
	if len(data) > maxCacheSize {
		return nil, errors.New("update cache too large")
	}
	return data, nil
}
