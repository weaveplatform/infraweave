package trail

import (
	"context"
	"errors"
	"fmt"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Fields are the fields a search of the trail filters and orders by, under
// the names Spacelift's console sends.
//
// ref: Spacelift as observed, 2027-01-01
var Fields = []search.Field{
	{Name: "createdAt", Type: search.Time, Orderable: true},
	{Name: "action", Type: search.String},
	{Name: "event_type", Type: search.Enum, Values: []string{"CREATE", "UPDATE", "DELETE", "NONE", "UNKNOWN"}},
	{Name: "username", Type: search.String},
	{Name: "affected_resource_type", Type: search.String},
	{Name: "affected_resource_id", Type: search.String},
	{Name: "related_resource_type", Type: search.String},
	{Name: "related_resource_id", Type: search.String},
}

// Store keeps the entries.
type Store interface {
	SearchTrail(ctx context.Context, account kernel.AccountID, in search.Input) (search.Result[kernel.AuditEntry], error)
	SuggestTrail(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput) (search.Suggestions, error)
	// PruneTrail deletes at most limit entries recorded before before, of
	// accounts and as many of organizations, and answers the larger count.
	PruneTrail(ctx context.Context, before time.Time, limit int) (int64, error)
}

// Day is the unit of a retention.
const Day = 24 * time.Hour

// ErrRetention reports a retention that isn't at least a day, in whole days.
var ErrRetention = errors.New("audit.retention must be whole days and at least 24h")

// CheckRetention refuses a retention that auditTrailRetentionDays cannot
// answer.
func CheckRetention(d time.Duration) error {
	if d < Day || d%Day != 0 {
		return fmt.Errorf("%w, not %s", ErrRetention, d)
	}
	return nil
}

// Entry is an entry as a reader sees it. Subdomain is its account's slug, and
// RunStack the slug of the acting run's stack, or its ULID once the stack is
// gone.
type Entry struct {
	kernel.AuditEntry
	Subdomain, RunStack string
}

// Deps are the service's. Retention is how long an entry is kept.
type Deps struct {
	Store     Store
	Accounts  accessapi.Accounts
	Stacks    stacksapi.Stacks
	Retention time.Duration
	Now       func() time.Time
}

// Service is the trail as its readers see it.
type Service struct{ d Deps }

// New constructs the service on d. Its clock defaults to the process clock.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// PageSize is how many entries a page holds unless a search asks for
// another number.
//
// ref: decision 0015 § "Audit trail"
const PageSize int32 = 50

// Search reads a page of account's entries.
func (s *Service) Search(ctx context.Context, account kernel.AccountID, in search.Input) (search.Result[Entry], error) {
	if in.First == nil {
		in.First = new(PageSize)
	}
	found, err := s.d.Store.SearchTrail(ctx, account, in)
	if err != nil {
		return search.Result[Entry]{}, err //nolint:wrapcheck // the store names the read
	}
	entries := make([]kernel.AuditEntry, 0, len(found.Edges))
	for _, e := range found.Edges {
		entries = append(entries, e.Node)
	}
	seen, err := s.Describe(ctx, account, entries)
	if err != nil {
		return search.Result[Entry]{}, err
	}
	out := search.Result[Entry]{Start: found.Start, End: found.End, HasNext: found.HasNext, HasPrevious: found.HasPrevious}
	for i, e := range found.Edges {
		out.Edges = append(out.Edges, search.Edge[Entry]{Cursor: e.Cursor, Node: seen[i]})
	}
	return out, nil
}

// Describe adds to entries of account what their rows refer to.
func (s *Service) Describe(ctx context.Context, account kernel.AccountID, entries []kernel.AuditEntry) ([]Entry, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	subdomain, err := s.d.Accounts.Slug(ctx, account)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	var ids []kernel.ULID
	for _, e := range entries {
		if !e.Actor.Stack.IsZero() {
			ids = append(ids, e.Actor.Stack)
		}
	}
	var stacks map[kernel.ULID]stacksapi.Stack
	if len(ids) > 0 {
		if stacks, err = s.d.Stacks.ByIDs(ctx, account, ids); err != nil {
			return nil, err //nolint:wrapcheck // the stacks domain names the read
		}
	}
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		seen := Entry{AuditEntry: e, Subdomain: subdomain}
		if stack, ok := stacks[e.Actor.Stack]; ok {
			seen.RunStack = stack.Slug
		} else if !e.Actor.Stack.IsZero() {
			seen.RunStack = e.Actor.Stack.String()
		}
		out = append(out, seen)
	}
	return out, nil
}

// Suggest lists the values account's entries hold.
func (s *Service) Suggest(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput) (search.Suggestions, error) {
	return s.d.Store.SuggestTrail(ctx, account, in) //nolint:wrapcheck // as above
}

// RetentionDays is how many days an entry is kept.
func (s *Service) RetentionDays() int32 { return int32(s.d.Retention / Day) } //nolint:gosec // a duration holds under 110,000 days

// Batch bounds one statement of Prune.
const Batch = 1000

// Prune deletes the entries older than the retention.
func (s *Service) Prune(ctx context.Context) error {
	before := s.d.Now().Add(-s.d.Retention)
	for {
		n, err := s.d.Store.PruneTrail(ctx, before, Batch)
		if err != nil || n < Batch {
			return err //nolint:wrapcheck // the store names the cleanup
		}
	}
}
