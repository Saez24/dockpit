package imagepull

import (
	"slices"
	"testing"
)

// Registry spec §6.4: every successful pull reports the digest it loaded, by
// tag and by digest; nothing else does.
func TestPulledHook(t *testing.T) {
	const loaded = "docker.io/library/nginx@" + testDigest
	tests := []struct {
		name, ref, canonical string
		present, fail        bool
		want                 []string
	}{
		{name: "tag", ref: "nginx:1", canonical: "docker.io/library/nginx:1", want: []string{loaded}},
		{name: "digest", ref: "nginx@" + testDigest, canonical: "docker.io/library/nginx@" + testDigest, want: []string{loaded}},
		{name: "tag and digest", ref: "nginx:1@" + testDigest, canonical: "docker.io/library/nginx:1@" + testDigest, want: []string{loaded}},
		{name: "failed", ref: "nginx:1", canonical: "docker.io/library/nginx:1", fail: true},
		{name: "image present", ref: "nginx:1", canonical: "docker.io/library/nginx:1", present: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newFakeEngine()
			e.pulled.RepoDigests = []string{loaded}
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
				Pulled: func(rd string) { got = append(got, rd) }}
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
