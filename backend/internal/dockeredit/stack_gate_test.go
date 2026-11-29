package dockeredit

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStackCheckGate(t *testing.T) {
	now := time.Now()
	s := &Service{Now: func() time.Time { return now }}
	acquire := func(user string) func() {
		t.Helper()
		ctx, release, err := s.beginStackCheck(t.Context(), user)
		if err != nil {
			t.Fatal(err)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > StackPreviewBudget {
			t.Errorf("invalid check deadline: %v", deadline)
		}
		t.Cleanup(release)
		return func() {
			release()
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Errorf("released context error = %v", ctx.Err())
			}
		}
	}
	expectLimited := func(user string) {
		t.Helper()
		_, release, err := s.beginStackCheck(t.Context(), user)
		if release != nil {
			release()
		}
		var limit *Error
		if !errors.As(err, &limit) || limit.Code != ErrCodeRateLimited {
			t.Errorf("beginStackCheck(%q) returned %v, want rate_limited", user, err)
		}
	}
	alice := acquire("alice")
	expectLimited("alice")
	bob := acquire("bob")
	expectLimited("carol")
	bob()
	bob()
	acquire("carol")()
	alice()
	for range 5 {
		acquire("alice")()
	}
	now = now.Add(59 * time.Second)
	expectLimited("alice")
	now = now.Add(time.Second)
	acquire("alice")()
}
