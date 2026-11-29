package dockeredit

import (
	"context"
	"sync"
	"time"
)

// StackPreviewBudget bounds host and Docker checks for a stack plan.
const StackPreviewBudget = 25 * time.Second

type stackCheckGate struct {
	mu     sync.Mutex
	active map[string]bool
	rate   stackRate
}

// beginStackCheck is shared by validate and preview. Callers release the
// permit when the entire operation finishes, including on cancellation.
func (s *Service) beginStackCheck(ctx context.Context, user string) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	g := &s.stackChecks
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active[user] || len(g.active) >= 2 || !g.rate.allow(user, s.now(), 6) {
		return nil, nil, editErr(ErrCodeRateLimited, nil)
	}
	if g.active == nil {
		g.active = make(map[string]bool)
	}
	g.active[user] = true
	ctx, cancel := context.WithTimeout(ctx, StackPreviewBudget)
	return ctx, sync.OnceFunc(func() {
		cancel()
		g.mu.Lock()
		delete(g.active, user)
		g.mu.Unlock()
	}), nil
}
