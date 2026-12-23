package dockeredit

import (
	"slices"
	"testing"
	"testing/synctest"
)

// UR-T-8: the update previews carry origin_unverified for an image without
// proof of origin, per service for a stack.
func TestUpdatePreviewOriginUnverified(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _, src := newUpdateService(t, nil)
		if res := updatePreview(t, s, false); slices.Contains(res.Warnings, WarnOriginUnverified) {
			t.Errorf("proven: warnings = %v", res.Warnings)
		}
		src.cand.OriginUnverified = true
		if res := updatePreview(t, s, false); !slices.Contains(res.Warnings, WarnOriginUnverified) {
			t.Errorf("unverified: warnings = %v", res.Warnings)
		}
	})
}

func TestStackUpdatePreviewOriginUnverified(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		for _, unverified := range []bool{false, true} {
			f.src.cand.OriginUnverified = unverified
			res, err := f.updatePreview(t, stackUpdateReq())
			if err != nil {
				t.Fatal(errText(err))
			}
			for _, sv := range res.Services {
				if got := slices.Contains(sv.Warnings, WarnOriginUnverified); got != unverified {
					t.Errorf("%s: warnings = %v, unverified %t", sv.Service, sv.Warnings, unverified)
				}
			}
		}
	})
}
