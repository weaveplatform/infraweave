package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Integrations finds the integration a stack uses now, with its secrets
// opened: its own, id, or its provider's default when id is nil; false
// when it names none and the provider has no default.
type Integrations interface {
	Use(ctx context.Context, acct kernel.AccountID, provider string, id *kernel.ULID) (port.Integration, bool, error)
}

// Identities follows native identities and known installation availability.
type Identities interface {
	Check(context.Context, kernel.AccountID, kernel.ULID, string, string) error
	SeedReferenceAt(context.Context, kernel.AccountID, kernel.ULID, stacksapi.Use, stacksapi.VCSRepository, vcsapi.Repository, time.Time) error
}

// Tags hears of every repository a stack or module reads, to list its tags.
type Tags interface {
	Use(ctx context.Context, acct kernel.AccountID, repo port.Repository) error
}

// Service implements vcsapi.Sources over the provider of each stack's
// repository.
type Service struct {
	db           tx.Beginner
	identities   Identities
	stacks       stacksapi.Stacks
	providers    map[string]port.Source
	integrations Integrations
	tags         Tags
	fetcher      port.Fetcher
	archiver     port.Archiver
	objects      Objects
	now          func() time.Time
	retryEvery   time.Duration
}

var _ vcsapi.Sources = (*Service)(nil)

// Deps are what the service reads and writes through: the database fencing
// native identity and pointer initialization, the stacks domain's api,
// each provider's Source keyed by its served VCSProvider value, the
// domain's Integrations, the Fetcher a module's tree is fetched through
// on the server, the Tags that hear of each repository, nil for none, the
// Archiver a run's source is packed through and the
// Objects of the sources store it is kept in, and the clock.
type Deps struct {
	DB           tx.Beginner
	Identities   Identities
	Stacks       stacksapi.Stacks
	Providers    map[string]port.Source
	Integrations Integrations
	Tags         Tags
	Fetcher      port.Fetcher
	Archiver     port.Archiver
	Objects      Objects
	Now          func() time.Time
}

// New returns the service over d.
func New(d Deps) *Service {
	return &Service{
		db: d.DB, identities: d.Identities, stacks: d.Stacks, providers: d.Providers, integrations: d.Integrations,
		tags: d.Tags, fetcher: d.Fetcher, archiver: d.Archiver, objects: d.Objects, now: d.Now,
		retryEvery: retryEvery,
	}
}

// Resolve tries a provider that fails or drops its call resolveTries times
// in all, retryEvery apart: it answers a person's request, which nothing
// else retries, and a resolve only reads.
const (
	resolveTries = 3
	retryEvery   = 500 * time.Millisecond
)

// resolve is src's ResolveRef, tried again after a transient failure of
// its provider while ctx lasts. A spent rate limit is a
// *kernel.ProviderFailure too, so its answer says when it lifts.
func (s *Service) resolve(ctx context.Context, src port.Source, repo port.Repository, ref string) (vcsapi.Commit, error) {
	for try := 1; ; try++ {
		c, err := src.ResolveRef(ctx, repo, ref)
		if rl, ok := errors.AsType[*port.RateLimited](err); ok {
			return c, fmt.Errorf("%w: %w: %w", kernel.ErrUnavailable, &kernel.ProviderFailure{
				Provider: "The provider", Status: http.StatusTooManyRequests,
				Message: "its rate limit refuses the call until " + rl.Reset.UTC().Format(time.RFC3339),
			}, err)
		}
		failure, ok := errors.AsType[*kernel.ProviderFailure](err)
		if !ok || !failure.Transient() || try == resolveTries {
			return c, err //nolint:wrapcheck // Resolve names it
		}
		select {
		case <-ctx.Done():
			return c, err //nolint:wrapcheck // as above
		case <-time.After(s.retryEvery):
		}
	}
}

// Resolve implements vcsapi.Sources.
func (s *Service) Resolve(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, ref string) (vcsapi.Commit, error) {
	src, repo, err := s.source(ctx, acct, stack)
	if err != nil {
		return vcsapi.Commit{}, err
	}
	c, err := s.resolve(ctx, src, repo, ref)
	if errors.Is(err, port.ErrNotFound) {
		return vcsapi.Commit{}, fmt.Errorf("%w: %s", vcsapi.ErrRefNotFound, ref)
	}
	if errors.Is(err, port.ErrNoIntegration) {
		return vcsapi.Commit{}, &kernel.Invalid{
			Detail: "The stack's repository is reached only through a VCS integration.",
			Errors: []kernel.FieldError{{
				Pointer: "/vcsIntegrationId", Reason: kernel.ReasonRequired,
				Message: "The stack names no integration and its provider has no default.",
			}},
		}
	}
	if errors.Is(err, port.ErrRepositoryURL) {
		return vcsapi.Commit{}, &kernel.Invalid{
			Detail: "The stack's repository URL is not one infraweave reaches.",
			Errors: []kernel.FieldError{
				{
					Pointer: "/repositoryURL",
					Reason:  kernel.ReasonRule,
					Message: "The repository URL must be an https URL without a credential, query or fragment.",
				},
			},
		}
	}
	if err != nil {
		return vcsapi.Commit{}, fmt.Errorf("vcs: resolve %s: %w", ref, err)
	}
	return c, nil
}

// Resolver is the service as the stacks domain's commit operations reach
// it, through stacksapi.StackSources.
func (s *Service) Resolver() stacksapi.StackSources { return resolver{s} }

type resolver struct{ s *Service }

// Resolve implements stacksapi.StackSources.
func (r resolver) Resolve(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, ref string) (stacksapi.Commit, error) {
	c, err := r.s.Resolve(ctx, acct, stack, ref)
	if errors.Is(err, vcsapi.ErrRefNotFound) {
		return stacksapi.Commit{}, fmt.Errorf("%w: %w", stacksapi.ErrRefNotFound, err)
	}
	return stackCommit(c), err
}

// stackCommit is c as the stacks domain keeps it.
func stackCommit(c vcsapi.Commit) stacksapi.Commit {
	return stacksapi.Commit{
		Hash: c.Hash, Tag: c.Tag, URL: c.URL, Message: c.Message, AuthorName: c.AuthorName,
		AuthorLogin: c.AuthorLogin, Timestamp: c.Timestamp,
	}
}

// Track sets acct's stack id's branch head and tracked commit to the
// head of its branch, set by infraweave. A stack deleted since, or on a
// provider infraweave reads no source of, has nothing to track; a branch
// the repository lacks, and a repository with no integration to reach it
// through, are queue.Permanent failures, which no retry mends, and the
// stack keeps what it tracked.
func (s *Service) Track(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	tracked := s.track(ctx, acct, stack)
	// Tracking can move the stack to its repository's canonical path, so the
	// repository is read again; a branch it lacks leaves its tags readable.
	if err := s.useStackTags(ctx, acct, stack); err != nil {
		return err
	}
	return tracked
}

// useStackTags has the tags of stack's repository listed; a stack deleted
// meanwhile, or whose source cannot be read, has none to list.
func (s *Service) useStackTags(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	if s.tags == nil {
		return nil
	}
	_, repo, err := s.source(ctx, acct, stack)
	if _, ok := errors.AsType[*kernel.Invalid](err); ok || errors.Is(err, stacksapi.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.tags.Use(ctx, acct, repo) //nolint:wrapcheck // the tag service names the write
}

func (s *Service) track(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	src, repo, err := s.source(ctx, acct, stack)
	if _, ok := errors.AsType[*kernel.Invalid](err); ok || errors.Is(err, stacksapi.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	st, err := s.stacks.Settings(ctx, acct, stack)
	if err != nil {
		return err //nolint:wrapcheck // stacks names the read
	}
	started := time.Now()
	if s.now != nil {
		started = s.now()
	}
	var c vcsapi.Commit
	if native, ok := src.(port.RepositorySource); ok && repo.Integration != nil && s.identities != nil {
		var resolved port.Resolution
		resolved, err = native.ResolveRepositoryRef(ctx, repo, st.Branch)
		c = resolved.Commit
		if err == nil {
			err = s.trackRepository(ctx, acct, stack, st, repo, resolved, started)
			if err == nil {
				return nil
			}
		}
	} else {
		c, err = src.ResolveRef(ctx, repo, st.Branch)
	}
	if errors.Is(err, port.ErrNotFound) || errors.Is(err, port.ErrRepositoryURL) ||
		errors.Is(err, port.ErrNoIntegration) {
		//nolint:wrapcheck // marks it
		return queue.Permanent(fmt.Errorf("vcs: track %s of stack %s: %w", st.Branch, stack, err))
	}
	if limited, ok := errors.AsType[*port.RateLimited](err); ok {
		//nolint:wrapcheck // queue scheduling control consumes no attempt
		return queue.SnoozeFor(max(limited.Reset.Sub(started), time.Second), limited)
	}
	if err != nil {
		return fmt.Errorf("vcs: track %s of stack %s: %w", st.Branch, stack, err)
	}
	head := stackCommit(c)
	//nolint:wrapcheck // stacks names the write
	return s.stacks.SetTracked(ctx, acct, stack, &head, &head, "infraweave")
}

// source is the Source of the provider acct's stack id names, and the
// stack's repository as it reaches it.
func (s *Service) source(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) (port.Source, port.Repository, error) {
	st, err := s.stacks.Settings(ctx, acct, stack)
	if err != nil {
		return nil, port.Repository{}, err //nolint:wrapcheck // stacks names the read
	}
	src, ok := s.providers[st.Provider]
	if !ok {
		return nil, port.Repository{}, &kernel.Invalid{
			Detail: fmt.Sprintf(
				"The stack's provider %s has no source infraweave reads.",
				st.Provider,
			),
			Errors: []kernel.FieldError{{
				Pointer: "/provider",
				Reason:  kernel.ReasonRule,
				Message: fmt.Sprintf("Provider %s has no source infraweave reads.", st.Provider),
			}},
		}
	}
	if st.VCSDetached {
		return nil, port.Repository{}, &kernel.Invalid{
			Detail: "The stack's VCS integration was deleted.",
		}
	}
	repo := port.Repository{Namespace: st.Namespace, Name: st.Repository}
	if st.RepositoryURL != nil {
		repo.URL = *st.RepositoryURL
	}
	in, ok, err := s.integrations.Use(ctx, acct, st.Provider, st.VCSIntegration)
	if err != nil {
		return nil, port.Repository{}, err //nolint:wrapcheck // the store names the read
	}
	if ok {
		repo.Integration = &in
		if s.identities != nil {
			if err := s.identities.Check(ctx, acct, in.ID, repo.Namespace, repo.Name); err != nil {
				return nil, port.Repository{}, err //nolint:wrapcheck // the called boundary names the failed operation
			}
		}
	}
	return src, repo, nil
}
