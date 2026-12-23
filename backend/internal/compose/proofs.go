package compose

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Proofs of origin of images (docs/specs/updates-registry-settings.md §6.4).

// ImageProofs judges and records where images came from.
type ImageProofs interface {
	// Unverified returns a judge of one moment: it reports whether the image
	// ref names, with these RepoDigests, has no proof of origin.
	Unverified(ctx context.Context) func(ref string, repoDigests []string) bool
	// RecordLoaded notes images as repo@digest that were just loaded.
	RecordLoaded(repoDigests ...string)
}

// replaceable are the images of one service that a run with pull "always" may
// replace: those its containers run, or else the local image of its reference.
func replaceable(service, ref string, containers []dockeredit.StackContainer) []string {
	var out []string
	for _, c := range containers {
		if c.Labels[labelService] == service && !slices.Contains(out, c.ImageID) {
			out = append(out, c.ImageID)
		}
	}
	if len(out) == 0 {
		out = []string{ref}
	}
	return out
}

// originWarnings warns for every service, and every image volume, whose image
// has no proof of origin. A reference pinned by digest or ID cannot bring
// another image.
func (s *Service) originWarnings(ctx context.Context, m *model, d *dockerState, w *warningList) error {
	if s.proofs == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, engineTimeout)
	defer cancel()
	unverified := s.proofs.Unverified(ctx)
	check := func(service, key, ref string, images []string) error {
		if ref == "" || strings.Contains(ref, "@") || isImageID(ref) {
			return nil
		}
		for _, image := range images {
			_, digests, found, err := s.inspectImage(ctx, image)
			if err != nil {
				return dockerError(err)
			}
			// A reference without a local image replaces nothing. A running
			// image that cannot be found has no proof.
			if !found && image == ref {
				continue
			}
			if unverified(ref, digests) {
				w.add(WarnOriginUnverified, LevelHigh, service, key, object{"image": ref}, nil)
				return nil
			}
		}
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(m.services)) {
		service := m.services[name]
		ref := unescape(text(service["image"]))
		if err := check(name, "image", ref, replaceable(name, ref, d.project)); err != nil {
			return err
		}
		for _, v := range list(service["volumes"]) {
			if mount := obj(v); text(mount["type"]) == "image" {
				source := unescape(text(mount["source"]))
				if err := check(name, "volumes", source, []string{source}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// inspectImage returns the ID and RepoDigests of a local image; found is
// false if there is none.
func (s *Service) inspectImage(ctx context.Context, ref string) (id string, digests []string, found bool, err error) {
	if !dockeredit.ValidImageRef(ref) {
		return "", nil, false, nil
	}
	raw, err := s.engine.ImageInspect(ctx, ref)
	if errors.Is(err, dockeredit.ErrNotFound) {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	var v struct {
		ID          string   `json:"Id"`
		RepoDigests []string `json:"RepoDigests"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", nil, false, errors.New("image inspect not readable")
	}
	return v.ID, v.RepoDigests, true, nil
}

// recordLoaded notes what a successful run with pull "always" loaded: per
// service the digests of the image its reference and its container name.
func (s *Service) recordLoaded(d *deployment) {
	if s.proofs == nil || d.plan.Pull != PullAlways {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), engineTimeout)
	defer cancel()
	var loaded []string
	for _, svc := range d.as.services {
		running := d.images[svc.name]
		if running == "" {
			continue // no container: nothing shows what was loaded
		}
		id, digests, found, err := s.inspectImage(ctx, svc.ref)
		if err != nil {
			s.log.Warn("compose deploy: image not recorded", "stack", d.job.stack, "error", err)
			continue
		}
		if found && id == running {
			loaded = append(loaded, ofRepository(svc.ref, digests)...)
		}
	}
	s.proofs.RecordLoaded(loaded...)
}

// ofRepository keeps the digests that belong to the repository of ref: an
// image can carry names of others, which this run did not load.
func ofRepository(ref string, digests []string) []string {
	repo := func(ref string) string {
		if !strings.Contains(ref, "@") && !strings.Contains(ref[strings.LastIndexByte(ref, '/')+1:], ":") {
			ref += ":latest"
		}
		p, code := dockeredit.ParsePullRef(ref)
		if code != "" {
			return ""
		}
		return p.FromImage
	}
	want := repo(ref)
	var out []string
	for _, d := range digests {
		if p, code := dockeredit.ParsePullRef(d); code == "" && want != "" && p.FromImage == want && p.Digest != "" {
			out = append(out, d)
		}
	}
	return out
}
