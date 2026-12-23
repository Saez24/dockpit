package imagepull

import (
	"testing"
	"testing/synctest"
)

// Pulls of a helper run do not count against the user's quota, and Await ends
// with the job.
func TestPullForRunAndAwait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		s, _, _ := newTestService(t, e, newFakeSpace())
		lines, id := blockingPull(t, e, s)
		for range 8 {
			res, created, err := s.PullForRun(t.Context(), testUser, "alpine:3.20")
			if err != nil || created || res.JobID != id {
				t.Fatalf("join: %+v %v %v", res, created, err)
			}
		}
		if _, _, err := s.PullForRun(t.Context(), testUser, "nginx:1"); pullErrOf(t, err).Code != CodePullBusy {
			t.Errorf("busy: %v", err)
		}
		if _, err := s.Await(t.Context(), "other", id); pullErrOf(t, err).Status != 404 {
			t.Errorf("foreign await: %v", err)
		}
		done := make(chan *Status, 1)
		go func() {
			st, err := s.Await(t.Context(), testUser, id)
			if err != nil {
				t.Error(err)
			}
			done <- st
		}()
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("await returned before the end")
		}
		e.finish("docker.io/library/alpine:3.20")
		close(lines)
		if st := <-done; st == nil || st.Outcome == nil {
			t.Fatalf("status %+v", st)
		}
		// The job lock is free again once Await returned.
		if _, created, err := s.PullForRun(t.Context(), testUser, "nginx:1"); err != nil || !created {
			t.Errorf("next pull: %v %v", created, err)
		}
	})
}
