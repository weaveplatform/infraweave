package stages

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Each runs fn for every cloud, at most min(parallelism, len(clouds)) at
// once, starting them in order. Every fn that started runs to its end even
// after another fails, so each cloud that may own resources reaches a
// state its teardown can read; once ctx is done no further cloud starts.
// The errors are joined in cloud order, each prefixed with its cloud, and
// a cloud that never started reports ctx's cause.
func Each(ctx context.Context, parallelism int, clouds []string, fn func(ctx context.Context, cloud string) error) error {
	slots := make(chan struct{}, max(1, min(parallelism, len(clouds))))
	errs := make([]error, len(clouds))
	var wg sync.WaitGroup
	for i, cloud := range clouds {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		// A free slot and a done context can be ready together, and select
		// picks either: the check after it is what keeps a cancelled run
		// from starting a cloud.
		if ctx.Err() != nil {
			for j := i; j < len(clouds); j++ {
				errs[j] = fmt.Errorf("%s: not started: %w", clouds[j], context.Cause(ctx))
			}
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := fn(ctx, cloud); err != nil {
				errs[i] = fmt.Errorf("%s: %w", cloud, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}
