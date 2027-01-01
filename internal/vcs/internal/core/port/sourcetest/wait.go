package sourcetest

import (
	"context"
	"errors"
	"time"

	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// maxWait is the longest a call waits for a rate limit's reset. GitLab.com and
// Bitbucket Cloud count requests by the minute; a reset further away, such as
// GitHub's hourly one, fails the contract with the limit's own error.
const maxWait = 2 * time.Minute

// waiting is src, whose calls wait for the reset a rate limit names and are
// then made once more.
func waiting(src port.Source) port.Source {
	w := waitingSource{src}
	if tags, ok := src.(port.TagResolver); ok {
		return waitingTagSource{w, tags}
	}
	return w
}

type waitingSource struct{ port.Source }

func (w waitingSource) ResolveRef(ctx context.Context, repo port.Repository, ref string) (vcsapi.Commit, error) {
	return afterReset(ctx, func() (vcsapi.Commit, error) { return w.Source.ResolveRef(ctx, repo, ref) })
}

func (w waitingSource) ReadFile(ctx context.Context, repo port.Repository, ref, path string) ([]byte, error) {
	return afterReset(ctx, func() ([]byte, error) { return w.Source.ReadFile(ctx, repo, ref, path) })
}

func (w waitingSource) AffectedFiles(ctx context.Context, repo port.Repository, base, head string, mode ...port.DiffMode) ([]string, error) {
	return afterReset(ctx, func() ([]string, error) { return w.Source.AffectedFiles(ctx, repo, base, head, mode...) })
}

type waitingTagSource struct {
	waitingSource
	tags port.TagResolver
}

func (w waitingTagSource) ResolveTag(ctx context.Context, repo port.Repository, head string) (vcsapi.Commit, error) {
	return afterReset(ctx, func() (vcsapi.Commit, error) { return w.tags.ResolveTag(ctx, repo, head) })
}

// afterReset is call's answer, or its second answer when a rate limit that
// resets within maxWait refused the first.
func afterReset[T any](ctx context.Context, call func() (T, error)) (T, error) {
	out, err := call()
	limited, ok := errors.AsType[*port.RateLimited](err)
	if !ok {
		return out, err
	}
	wait := time.Until(limited.Reset)
	if wait > maxWait {
		return out, err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return out, err
	case <-timer.C:
		return call()
	}
}
