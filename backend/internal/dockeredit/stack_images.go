package dockeredit

import (
	"context"
	"errors"
	"fmt"
)

func (s *Service) inspectLocalImage(ctx context.Context, ref string) (*ImageConfig, *Error) {
	raw, err := s.Engine.ImageInspect(ctx, ref)
	if errors.Is(err, ErrNotFound) {
		return nil, editErr(ErrCodeImageMissing, err)
	}
	if err != nil {
		return nil, editErr(ErrCodeDockerUnavailable, err)
	}
	image, err := ParseImage(raw)
	if err != nil {
		return nil, editErr(ErrCodeUnsupported, fmt.Errorf("image inspect: %w", err))
	}
	if !reImageID.MatchString(image.ID) {
		return nil, editErr(ErrCodeUnsupported, errors.New("invalid image id"))
	}
	return image, nil
}

// StackMissingImage identifies an image reference that must be pulled.
type StackMissingImage struct {
	Service string `json:"service"`
	Ref     string `json:"ref"`
}

// stackServiceImages resolves each reference once for a single plan. Missing
// references are reported per service in dependency order.
func (s *Service) stackServiceImages(ctx context.Context, services map[string]EditSpec, order []string, pinned map[string]string) (map[string]*ImageConfig, []StackMissingImage, error) {
	resolved := make(map[string]*ImageConfig, len(order))
	byRef := make(map[string]*ImageConfig, len(order))
	missing := make([]StackMissingImage, 0)
	for _, service := range order {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		ref := services[service].Image
		if !ValidImageRef(ref) {
			return nil, nil, editErr(ErrCodeInvalid, nil)
		}
		if id := pinned[service]; id != "" {
			ref = id
		}
		image, cached := byRef[ref]
		if !cached {
			var failure *Error
			image, failure = s.inspectLocalImage(ctx, ref)
			if failure != nil && failure.Code != ErrCodeImageMissing {
				return nil, nil, failure
			}
			byRef[ref] = image
		}
		if image == nil {
			missing = append(missing, StackMissingImage{Service: service, Ref: ref})
			continue
		}
		resolved[service] = image
	}
	return resolved, missing, nil
}
