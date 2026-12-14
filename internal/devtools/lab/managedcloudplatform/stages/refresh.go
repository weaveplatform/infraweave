package stages

import (
	"context"
	"sync"
	"time"
)

// RefreshInterval is how often KeepFresh renews every provider's
// credentials: inside the lifetime of the shortest token a cloud's
// federation issues, so no command of a long apply starts with an expired
// one.
const RefreshInterval = 4 * time.Minute

// KeepFresh renews every provider's credentials every RefreshInterval until
// stop is called or ctx is done, and stop returns once the renewals have
// ended. A failed renewal is reported through Progress and retried at the
// next tick; it never stops the run by itself, since the credentials it
// would have replaced may still be valid.
func (e *Engine) KeepFresh(ctx context.Context) (stop func()) {
	interval := e.refreshInterval
	if interval <= 0 {
		interval = RefreshInterval
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			for _, p := range e.Providers {
				// A tick and stop can be ready together and select picks
				// either: no renewal starts once stop has been called.
				if ctx.Err() != nil {
					return
				}
				if err := p.Refresh(ctx); err != nil && ctx.Err() == nil && e.Progress != nil {
					e.Progress.Line(p.ID(), "credential refresh failed, retried at the next refresh: "+err.Error())
				}
			}
		}
	})
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			wg.Wait()
		})
	}
}
