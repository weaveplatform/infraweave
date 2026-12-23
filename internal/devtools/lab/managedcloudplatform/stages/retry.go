package stages

import (
	"context"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// unsaved makes err final when the state its attempt left could not be
// saved: another attempt could create what no teardown would find.
func unsaved(err, saved error) error {
	if err == nil || saved == nil {
		return err
	}
	return fmt.Errorf("%w: %w", terraform.ErrFinal, err)
}

// retry runs attempt on st within bound while terraform.Retryable says a
// later one can pass. A version control provider's stage is attempted
// once: its caller retries it, naming before each plan the repositories
// its root imports.
func (e *Engine) retry(ctx context.Context, st Stage, bound time.Duration, attempt func(left time.Duration) error) error {
	if st.Role == capabilityprofile.RootVersionControlProvider {
		return attempt(bound)
	}
	r := terraform.Retrier{Now: e.now, Wait: e.wait}
	if r.Now == nil {
		r.Now = time.Now
	}
	if r.Wait == nil {
		r.Wait = pause
	}
	if e.Progress != nil {
		r.Line = func(message string) { e.Progress.Line(e.cloud(st), e.name(st)+": "+message) }
	}
	return r.Do(ctx, bound, attempt) //nolint:wrapcheck // the caller names the stage
}

// pause waits d or until ctx ends.
func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", context.Cause(ctx))
	case <-t.C:
		return nil
	}
}
