package tags

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

const (
	// Bound is how many of a repository's tags its list holds, the newest.
	// It is the largest page every provider but Azure DevOps answers in one
	// call, and keeps a page of stacks on large repositories small.
	Bound = 100
	// SweepIntegrations is how many integrations one sweep job reads.
	SweepIntegrations = 100
	// SweepListings is how many listings one sweep queues for an
	// integration, a tenth of the calls GitHub allows an App's installation
	// in the hour between sweeps.
	//
	// ref: https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api
	SweepListings = 500
	// refresh is how long a list stands before a sweep lists it again.
	refresh = 24 * time.Hour
	// settled is how long a list no stack or module uses is kept, longer
	// than a module's write takes from its repository's first use.
	settled = time.Hour
	// sweepPriority runs a sweep's listings after every other job of their
	// queue, so many of them never delay a repository's first use.
	sweepPriority = 9
	// retryRace is how soon a listing a webhook overtook runs again.
	retryRace = time.Second
)

// The job kinds: List reads one repository's tags from its provider, and
// Sweep queues the listings that are due.
var (
	List  = queue.Kind{Name: "vcs.tags.list", Queue: queue.Default, Policy: queue.Coalesce}
	Sweep = queue.Kind{Name: "vcs.tags.sweep", Queue: queue.Maintenance, Policy: queue.Ignore}
)

var errPayload = errors.New("vcs: undecodable tag job")

// Key names a repository as an integration of an account reaches it.
type Key struct {
	Account     kernel.AccountID `json:"account"`
	Integration kernel.ULID      `json:"integration"`
	Namespace   string           `json:"namespace"`
	Name        string           `json:"name"`
}

// Repository is a repository with a stored list: whether its provider has
// listed it, and when a sweep lists it again.
type Repository struct {
	Namespace, Name string
	Listed          bool
	DueAt           time.Time
}

// IntegrationRef is an integration of any account.
type IntegrationRef struct {
	Account kernel.AccountID
	ID      kernel.ULID
}

// Binding is the repository a stack or module, ID, reads: through
// Integration, or through its provider's default when nil.
type Binding struct {
	ID              kernel.ULID
	Provider        string
	Integration     *kernel.ULID
	Namespace, Name string
}

// Store keeps the lists. Writes join the caller's transaction.
type Store interface {
	// UseTags gives k a list due at due, and reports whether its provider
	// has yet to list it; false when k's integration is gone.
	UseTags(ctx context.Context, k Key, due time.Time) (bool, error)
	// HeldTags reads k's list and its revision; false when it has none.
	HeldTags(ctx context.Context, k Key) ([]string, int64, bool, error)
	// PutTags stores a listing that began at revision, and reports whether
	// k's list was still at it.
	PutTags(ctx context.Context, k Key, revision int64, tags []string, at, due time.Time) (bool, error)
	// PushTag puts tag first in k's list, of at most bound, or removes it
	// when deleted, and answers how many it then holds; false when k has no
	// list.
	PushTag(ctx context.Context, k Key, tag string, deleted bool, bound int) (int, bool, error)
	// CopyTags gives the repository to the list of k, and reports whether
	// its provider has yet to list it.
	CopyTags(ctx context.Context, k Key, to stacksapi.VCSRepository) (bool, error)
	// TagRepositories lists the repositories of acct's integration with a list.
	TagRepositories(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]Repository, error)
	// DueTags moves when a sweep lists k again to due.
	DueTags(ctx context.Context, k Key, due time.Time) error
	// DropTags removes k's list.
	DropTags(ctx context.Context, k Key) error
	// TagIntegrations lists at most limit integrations of every account
	// after the integration after, by ID.
	TagIntegrations(ctx context.Context, after kernel.ULID, limit int) ([]IntegrationRef, error)
	// TagsOf reads the lists of bindings' repositories in one query, by
	// binding ID.
	TagsOf(ctx context.Context, acct kernel.AccountID, bindings []Binding) (map[kernel.ULID][]string, error)
}

// Jobs queues listings and settles sweeps.
type Jobs interface {
	EnqueueTx(ctx context.Context, kind queue.Kind, payload any, opts ...queue.Option) (int64, error)
	CompleteTx(ctx context.Context, job queue.Job) error
}

// Integrations reads an integration's binding, and opens it for a listing.
type Integrations interface {
	EventUse(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Use, bool, error)
	Use(ctx context.Context, acct kernel.AccountID, provider string, id *kernel.ULID) (port.Integration, bool, error)
}

// Deps are what the service works through. Providers holds the Tagger of
// each provider whose webhooks report tags; Modules is nil without a registry.
type Deps struct {
	DB           tx.Beginner
	Store        Store
	Jobs         Jobs
	Integrations Integrations
	Stacks       stacksapi.Stacks
	Modules      registryapi.Modules
	Providers    map[string]port.Tagger
	Now          func() time.Time
	Log          *slog.Logger
}

// Service keeps the lists.
type Service struct{ d Deps }

// New returns the service over d.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{d}
}

// Use queues the listing of repo, which a stack or module of acct reads,
// unless its provider has listed it. It calls no provider.
func (s *Service) Use(ctx context.Context, acct kernel.AccountID, repo port.Repository) error {
	if repo.Integration == nil || s.d.Providers[repo.Integration.Provider] == nil {
		return nil
	}
	return s.use(ctx, Key{Account: acct, Integration: repo.Integration.ID, Namespace: repo.Namespace, Name: repo.Name})
}

func (s *Service) use(ctx context.Context, k Key) error {
	return tx.Do(ctx, s.d.DB, tx.Options{}, func(ctx context.Context) error { //nolint:wrapcheck // each step names its boundary
		unlisted, err := s.d.Store.UseTags(ctx, k, s.d.Now().Add(refresh))
		if err != nil || !unlisted {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.enqueue(ctx, k)
	})
}

func (s *Service) enqueue(ctx context.Context, k Key, opts ...queue.Option) error {
	_, err := s.d.Jobs.EnqueueTx(ctx, List, k, append([]queue.Option{
		queue.Account(k.Account.ULID), queue.UniqueKey(k.Integration.String() + "/" + path(k.Namespace, k.Name)),
	}, opts...)...)
	return err //nolint:wrapcheck // the queue names the kind
}

// Pushed changes k's list for a push of tag, or for its deletion, in the
// caller's transaction. A list that was full lists again after a deletion,
// for the older tag that now belongs in it.
func (s *Service) Pushed(ctx context.Context, k Key, tag string, deleted bool) error {
	left, found, err := s.d.Store.PushTag(ctx, k, tag, deleted, Bound)
	if err != nil || !found || !deleted || left != Bound-1 {
		return err //nolint:wrapcheck // the store names the write
	}
	return s.enqueue(ctx, k)
}

// Moved gives the list of acct's repository from to to, its path after a
// rename, in the caller's transaction. A module still reads from.
func (s *Service) Moved(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, from, to stacksapi.VCSRepository) error {
	unlisted, err := s.d.Store.CopyTags(ctx, Key{Account: acct, Integration: integration, Namespace: from.Namespace, Name: from.Name}, to)
	if err != nil || !unlisted {
		return err //nolint:wrapcheck // the store names the write
	}
	return s.enqueue(ctx, Key{Account: acct, Integration: integration, Namespace: to.Namespace, Name: to.Name})
}

// Listed handles a List job: it lists the repository's tags and stores them,
// unless a webhook changed the list meanwhile, when it lists them again.
func (s *Service) Listed(ctx context.Context, j queue.Job) error {
	var k Key
	if json.Unmarshal(j.Payload, &k) != nil {
		return queue.Permanent(errPayload) //nolint:wrapcheck // marks it
	}
	use, found, err := s.d.Integrations.EventUse(ctx, k.Account, k.Integration)
	if err != nil || !found {
		return err //nolint:wrapcheck // the integration service names the read
	}
	tagger := s.d.Providers[use.Provider]
	held, revision, listed, err := s.d.Store.HeldTags(ctx, k)
	if err != nil || !listed || tagger == nil {
		return err //nolint:wrapcheck // the store names the read
	}
	in, found, err := s.d.Integrations.Use(ctx, k.Account, use.Provider, &k.Integration)
	if err != nil || !found {
		return err //nolint:wrapcheck // the integration service names the read
	}
	got, err := tagger.Tags(ctx, port.Repository{Namespace: k.Namespace, Name: k.Name, Integration: &in}, Bound)
	if err != nil {
		return s.failed(ctx, k, err)
	}
	now := s.d.Now()
	stored, err := s.d.Store.PutTags(ctx, k, revision, merge(held, Newest(got)), now, now.Add(refresh))
	if err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	if !stored {
		return queue.Snooze(retryRace) //nolint:wrapcheck // the handler's result
	}
	return nil
}

// failed is a listing's failure as the queue retries it: once a rate limit
// lifts, not at all for what only a change at the provider mends, which the
// daily sweep asks again, and with the queue's own delays otherwise. The
// queue logs every failure but a snooze.
func (s *Service) failed(ctx context.Context, k Key, err error) error {
	named := fmt.Errorf("vcs: list the tags of %s: %w", path(k.Namespace, k.Name), err)
	if limited, ok := errors.AsType[*port.RateLimited](err); ok {
		s.d.Log.WarnContext(ctx, "vcs: tag listing waits for the provider's rate limit",
			"integration", k.Integration, "repository", path(k.Namespace, k.Name), "error", named)
		return queue.SnoozeFor(max(retryRace, limited.Reset.Sub(s.d.Now())), limited) //nolint:wrapcheck // the handler's result
	}
	if errors.Is(err, port.ErrNotFound) || errors.Is(err, port.ErrCredential) || errors.Is(err, port.ErrNoIntegration) {
		return queue.Permanent(named) //nolint:wrapcheck // marks it
	}
	return named
}

type cursor struct {
	After kernel.ULID `json:"after"`
}

// Swept handles a Sweep job over one page of integrations and queues the
// next page's.
func (s *Service) Swept(ctx context.Context, j queue.Job) error {
	var c cursor
	if len(j.Payload) > 0 && json.Unmarshal(j.Payload, &c) != nil {
		return queue.Permanent(errPayload) //nolint:wrapcheck // marks it
	}
	refs, err := s.d.Store.TagIntegrations(ctx, c.After, SweepIntegrations)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	for _, ref := range refs {
		if err := s.sweep(ctx, ref); err != nil {
			return err
		}
	}
	return tx.Do(ctx, s.d.DB, tx.Options{}, func(ctx context.Context) error { //nolint:wrapcheck // each step names its boundary
		if len(refs) == SweepIntegrations {
			after := refs[len(refs)-1].ID
			if _, err := s.d.Jobs.EnqueueTx(ctx, Sweep, cursor{After: after}, queue.UniqueKey("after:"+after.String())); err != nil {
				return err //nolint:wrapcheck // the queue names the kind
			}
		}
		return s.d.Jobs.CompleteTx(ctx, j) //nolint:wrapcheck // as above
	})
}

// sweep queues the due listings of one integration's repositories, those
// never listed first, and removes the lists nothing uses.
func (s *Service) sweep(ctx context.Context, ref IntegrationRef) error {
	use, found, err := s.d.Integrations.EventUse(ctx, ref.Account, ref.ID)
	if err != nil || !found || s.d.Providers[use.Provider] == nil {
		return err //nolint:wrapcheck // the integration service names the read
	}
	held, err := s.d.Store.TagRepositories(ctx, ref.Account, ref.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	used, err := s.used(ctx, ref.Account, use)
	if err != nil {
		return err
	}
	now := s.d.Now()
	key := func(r Repository) Key {
		return Key{Account: ref.Account, Integration: ref.ID, Namespace: r.Namespace, Name: r.Name}
	}
	var due, unused []Repository
	for _, r := range held {
		repo := stacksapi.VCSRepository{Namespace: r.Namespace, Name: r.Name}
		inUse := used[repo]
		delete(used, repo)
		switch {
		case !inUse && r.DueAt.Before(now.Add(refresh-settled)):
			unused = append(unused, r)
		case inUse && !r.DueAt.After(now):
			due = append(due, r)
		}
	}
	for repo := range used {
		due = append(due, Repository{Namespace: repo.Namespace, Name: repo.Name})
	}
	slices.SortFunc(due, byNeed)
	return tx.Do(ctx, s.d.DB, tx.Options{}, func(ctx context.Context) error { //nolint:wrapcheck // each step names its boundary
		for _, r := range unused {
			if err := s.d.Store.DropTags(ctx, key(r)); err != nil {
				return err //nolint:wrapcheck // the store names the write
			}
		}
		for _, r := range due[:min(len(due), SweepListings)] {
			if _, err := s.d.Store.UseTags(ctx, key(r), now.Add(refresh)); err != nil {
				return err //nolint:wrapcheck // as above
			}
			if err := s.d.Store.DueTags(ctx, key(r), now.Add(refresh)); err != nil {
				return err //nolint:wrapcheck // as above
			}
			if err := s.enqueue(ctx, key(r), queue.Priority(sweepPriority)); err != nil {
				return err
			}
		}
		return nil
	})
}

// used is the repositories acct's stacks and modules read through u.
func (s *Service) used(ctx context.Context, acct kernel.AccountID, u stacksapi.Use) (map[stacksapi.VCSRepository]bool, error) {
	repositories, err := s.d.Stacks.VCSRepositories(ctx, acct, u)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks domain names the read
	}
	out := map[stacksapi.VCSRepository]bool{}
	for _, repo := range repositories {
		out[repo] = true
	}
	if s.d.Modules == nil {
		return out, nil
	}
	defaults := []string{}
	if u.Default {
		defaults = append([]string{u.Provider}, u.Aliases...)
	}
	modules, err := s.d.Modules.UsersOfIntegration(ctx, acct, u.Integration, defaults)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	for _, m := range modules {
		out[stacksapi.VCSRepository{Namespace: m.Namespace, Name: m.Repository}] = true
	}
	return out, nil
}
