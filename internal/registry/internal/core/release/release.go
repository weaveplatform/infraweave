package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Store is what the service reads. Every method joins the transaction its
// context carries.
type Store interface {
	// ByID reads acct's module id; port.ErrNotFound when acct lacks it.
	ByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (port.Module, error)
	// Version reads acct's module's version id; version.ErrNotFound when
	// the module lacks it.
	Version(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (version.Version, error)
	// TestRuns reads acct's module's version id's test runs, oldest first.
	TestRuns(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]version.TestRun, error)
	// HighestActiveVersion reads acct's module's ACTIVE version of the
	// highest number; version.ErrNotFound when it has none.
	HighestActiveVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (version.Version, error)
	// HighestActiveBefore reads the version that was acct's module's
	// ACTIVE one of the highest number when its version id became ACTIVE;
	// version.ErrNotFound when it had none.
	HighestActiveBefore(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (version.Version, error)
	// ConsumingStacks reads the IDs of acct's stacks that consume v, and
	// how many stacks of any account do.
	ConsumingStacks(ctx context.Context, acct kernel.AccountID, v version.Version) (stacks []kernel.ULID, all int, err error)
}

// Events appends an event to the outbox; *outbox.Outbox is one.
type Events interface {
	Append(ctx context.Context, ev outbox.Event) (outbox.Event, error)
}

// Deps are what the service is constructed over: the store, the runs
// domain's facts of a version's test runs, the access domain's facts of a
// module's space and the workers domain's of its pool, the outbox, the
// request for a release's trigger policies, and the clock, time.Now when
// nil.
type Deps struct {
	Store    Store
	Runs     runsapi.CheckFacts
	Spaces   accessapi.PolicySpaceReader
	Pools    workersapi.PoolMetadataReader
	Events   Events
	Triggers runsapi.ReleaseTriggers
	Now      func() time.Time
}

// Service tells what became of a version.
type Service struct{ d Deps }

// New returns the service over d.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

var (
	_ version.Outcomes         = (*Service)(nil)
	_ policyapi.ModuleReleases = (*Service)(nil)
)

// Settled appends the event of v, which just left PENDING for the state it
// has, and asks for its module's trigger policies when that is ACTIVE, in
// the transaction that changed it.
//
// ref: decision 0014 § "Module versions", "Events"
func (s *Service) Settled(ctx context.Context, v version.Version) error {
	m, err := s.d.Store.ByID(ctx, v.Account, v.Module)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	module, err := s.Module(ctx, m)
	if err != nil {
		return err
	}
	facts, err := s.version(ctx, m, v)
	if err != nil {
		return err
	}
	doc, err := json.Marshal(document(module, facts))
	if err != nil {
		return fmt.Errorf("registry: encode the outcome of version %s: %w", v.ID, err)
	}
	if _, err := s.d.Events.Append(ctx, outbox.Event{
		Account: v.Account.ULID, Kind: registryapi.VersionUpdatedKind, SchemaVersion: registryapi.VersionUpdatedVersion,
		Space: m.Space.String(), Subject: outbox.Subject{Kind: "version", ID: v.ID.String()}, Sequence: 1,
		OccurredAt: s.d.Now(), Document: doc,
	}); err != nil {
		return err //nolint:wrapcheck // the outbox names the append
	}
	if v.State != version.StateActive {
		return nil
	}
	return s.d.Triggers.Enqueue(ctx, v.Account, v.Module, v.ID) //nolint:wrapcheck // the runs domain names the request
}

// Release reads account's module's version for its module's trigger
// policies, with the stacks of the account that consume the version that
// was the module's highest ACTIVE one before the release, whichever number
// the release has.
//
// ref: report 15 § 8; capture C55
func (s *Service) Release(ctx context.Context, account kernel.AccountID, module, id kernel.ULID) (policyapi.ModuleRelease, error) {
	fail := func(err error) (policyapi.ModuleRelease, error) {
		if errors.Is(err, port.ErrNotFound) || errors.Is(err, version.ErrNotFound) {
			err = fmt.Errorf("%w: version %s", policyapi.ErrReleaseGone, id)
		}
		return policyapi.ModuleRelease{}, err
	}
	m, err := s.d.Store.ByID(ctx, account, module)
	if err != nil {
		return fail(err)
	}
	v, err := s.d.Store.Version(ctx, account, module, id)
	if err != nil {
		return fail(err)
	}
	out := policyapi.ModuleRelease{Space: m.Space}
	if out.Module, err = s.Module(ctx, m); err != nil {
		return policyapi.ModuleRelease{}, err
	}
	if out.Version, err = s.version(ctx, m, v); err != nil {
		return policyapi.ModuleRelease{}, err
	}
	previous, err := s.d.Store.HighestActiveBefore(ctx, account, module, id)
	if errors.Is(err, version.ErrNotFound) {
		return out, nil
	} else if err != nil {
		return policyapi.ModuleRelease{}, err //nolint:wrapcheck // the store names the read
	}
	if out.Consumers, _, err = s.d.Store.ConsumingStacks(ctx, account, previous); err != nil {
		return policyapi.ModuleRelease{}, err //nolint:wrapcheck // as above
	}
	slices.SortFunc(out.Consumers, func(a, b kernel.ULID) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}

// Module is m as every policy input that describes a module has it.
func (s *Service) Module(ctx context.Context, m port.Module) (policyapi.ModuleFacts, error) {
	space, err := s.d.Spaces.PolicySpace(ctx, m.Account, m.Space)
	if err != nil {
		return policyapi.ModuleFacts{}, fmt.Errorf("registry: read the space of module %s: %w", m.ID, err)
	}
	out := policyapi.ModuleFacts{
		Administrative: m.Administrative, Branch: m.Branch, ID: m.Slug, Labels: slices.Clone(m.Labels), Name: m.Name,
		Namespace: m.Namespace, Repository: m.Repository, TerraformProvider: m.TerraformProvider,
		Space: policyapi.SpaceFacts{ID: space.Slug, Name: space.Name, Labels: known(space.Labels)},
	}
	if m.ProjectRoot != nil {
		out.ProjectRoot = *m.ProjectRoot
	}
	if m.WorkerPool != nil {
		p, err := s.d.Pools.PoolMetadata(ctx, m.Account, *m.WorkerPool)
		if err != nil {
			return policyapi.ModuleFacts{}, fmt.Errorf("registry: read the worker pool of module %s: %w", m.ID, err)
		}
		out.WorkerPool = &policyapi.WorkerPoolFacts{
			ID: known(p.ID.String()), Name: known(p.Name), Labels: known(p.Labels), Public: p.Public,
		}
	}
	return out, nil
}

func known[T any](v T) policyapi.Fact[T] { return policyapi.Fact[T]{Known: true, Value: &v} }

// version is v of m as every policy input that describes a version has
// it, its test runs as they are now.
func (s *Service) version(ctx context.Context, m port.Module, v version.Version) (policyapi.VersionFacts, error) {
	latest, err := s.d.Store.HighestActiveVersion(ctx, v.Account, v.Module)
	if err != nil && !errors.Is(err, version.ErrNotFound) {
		return policyapi.VersionFacts{}, err //nolint:wrapcheck // the store names the read
	}
	tests, err := s.d.Store.TestRuns(ctx, v.Account, v.Module, v.ID)
	if err != nil {
		return policyapi.VersionFacts{}, err //nolint:wrapcheck // as above
	}
	runs := make([]policyapi.VersionTestRunFacts, len(tests))
	for i, t := range tests {
		run, err := s.d.Runs.Run(ctx, v.Account, t.Run)
		if err != nil {
			return policyapi.VersionFacts{}, err //nolint:wrapcheck // the runs domain names the read
		}
		runs[i] = policyapi.VersionTestRunFacts{
			ID: t.Run.String(), Title: t.Name, State: string(run.State), CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt,
		}
	}
	at := v.Commit.Timestamp
	if at.IsZero() {
		// A pushed version's caller names its commit and no time.
		at = v.CreatedAt
	}
	return policyapi.VersionFacts{
		Commit: policyapi.CommitFacts{
			Author: v.Commit.AuthorName, Branch: m.Branch, Message: v.Commit.Message, At: at,
			Hash: known(v.Commit.Hash), Tag: known(v.Commit.Tag), URL: known(v.Commit.URL),
		},
		CreatedAt: v.CreatedAt, ID: v.ID.String(), Number: v.Number.String(), State: string(v.State),
		Latest: err == nil && latest.ID == v.ID, TestRuns: runs,
	}, nil
}

// document is the event's document of m and v.
func document(m policyapi.ModuleFacts, v policyapi.VersionFacts) registryapi.VersionUpdated {
	labels := func(l []string) []string { return append([]string{}, l...) }
	out := registryapi.VersionUpdated{
		Module: registryapi.VersionModule{
			Administrative: m.Administrative, Branch: m.Branch, ID: m.ID, Labels: labels(m.Labels), Name: m.Name,
			Namespace: m.Namespace, ProjectRoot: m.ProjectRoot, Repository: m.Repository, TerraformProvider: m.TerraformProvider,
			Space: registryapi.NamedLabels{ID: m.Space.ID, Name: m.Space.Name, Labels: labels(*m.Space.Labels.Value)},
		},
		Version: registryapi.VersionDocument{
			Commit: registryapi.VersionCommit{
				Author: v.Commit.Author, Branch: v.Commit.Branch, CreatedAt: v.Commit.At.UnixNano(), Hash: *v.Commit.Hash.Value,
				Message: v.Commit.Message, Tag: *v.Commit.Tag.Value, URL: *v.Commit.URL.Value,
			},
			CreatedAt: v.CreatedAt.UnixNano(), ID: v.ID, Latest: v.Latest, Number: v.Number, State: v.State,
			TestRuns: make([]registryapi.VersionTestRun, len(v.TestRuns)),
		},
	}
	if p := m.WorkerPool; p != nil {
		out.Module.WorkerPool = &registryapi.VersionPool{
			ID: *p.ID.Value, Name: *p.Name.Value, Labels: labels(*p.Labels.Value), Public: p.Public,
		}
	}
	for i, r := range v.TestRuns {
		out.Version.TestRuns[i] = registryapi.VersionTestRun{
			CreatedAt: r.CreatedAt.UnixNano(), ID: r.ID, State: r.State, Title: r.Title, UpdatedAt: r.UpdatedAt.UnixNano(),
		}
	}
	return out
}
