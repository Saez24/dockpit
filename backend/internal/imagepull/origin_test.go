package imagepull

import (
	"slices"
	"testing"
)

// CU-T-19 (container-update spec §5.5): only a successful pull of a tag
// reference without digest is reported.
func TestPulledHook(t *testing.T) {
	tests := []struct {
		name, ref, canonical string
		present, fail        bool
		want                 []string
	}{
		{name: "tag", ref: "nginx:1", canonical: "docker.io/library/nginx:1", want: []string{"docker.io/library/nginx:1|" + testUser}},
		{name: "digest", ref: "nginx@" + testDigest, canonical: "docker.io/library/nginx@" + testDigest},
		{name: "tag and digest", ref: "nginx:1@" + testDigest, canonical: "docker.io/library/nginx:1@" + testDigest},
		{name: "failed", ref: "nginx:1", canonical: "docker.io/library/nginx:1", fail: true},
		{name: "image present", ref: "nginx:1", canonical: "docker.io/library/nginx:1", present: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newFakeEngine()
			e.pulled.RepoDigests = []string{"docker.io/library/nginx@" + testDigest}
			if tt.present {
				e.images[tt.canonical] = e.pulled
			}
			data := []byte("")
			if tt.fail {
				data = []byte(`{"errorDetail":{"message":"manifest unknown"},"error":"manifest unknown"}` + "\n")
			}
			e.fixedStream(tt.canonical, data)
			regs := []string{"docker.io"}
			var got []string
			s := &Service{Engine: e, Space: newFakeSpace(), Registries: &regs,
				Pulled: func(c, u string) { got = append(got, c+"|"+u) }}
			s.Start(t.Context())
			res, _, err := s.Pull(t.Context(), testUser, tt.ref)
			if (err != nil) != tt.present {
				t.Fatalf("Pull: %v", err)
			}
			s.Wait()
			if res != nil {
				st, err := s.Status(testUser, res.JobID)
				if err != nil || (*st.Outcome == OutcomePulled) == tt.fail {
					t.Fatalf("status %+v, %v", st, err)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Pulled = %v, want %v", got, tt.want)
			}
		})
	}
}
