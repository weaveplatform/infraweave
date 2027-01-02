package version

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
)

// Fields are the fields a search of a module's versions filters and
// orders on, those Spacelift answers: committedAt is the commit's time, createdBy who
// released the version, "" when nobody did, number orders by
// semantic version, and tests by how many test cases the version's file
// names. A search that names no order reads the newest first.
//
// ref: Spacelift as observed, 2026-12-20
var Fields = []search.Field{
	{Name: "committedAt", Type: search.Ordering, Orderable: true},
	{Name: "createdAt", Type: search.Ordering, Orderable: true},
	{Name: "createdBy", Type: search.String, Orderable: true},
	{Name: "number", Type: search.Ordering, Orderable: true},
	{Name: "state", Type: search.Enum, Values: []string{string(StateActive), string(StatePending), string(StateFailed)}},
	{Name: "tests", Type: search.Ordering, Orderable: true},
}

// Searcher searches a module's versions; the registry's postgres adapter is
// one. space is the module's space, which the caller may read.
type Searcher interface {
	SearchVersions(ctx context.Context, acct kernel.AccountID, module, space kernel.ULID, in search.Input) (search.Result[Version], error)
	SuggestVersions(ctx context.Context, acct kernel.AccountID, module, space kernel.ULID, in search.SuggestionsInput) (search.Suggestions, error)
}

// Search reads a page of acct's module's versions that in keeps. The
// module lives in space, which the caller has been found to read.
func (s *Service) Search(ctx context.Context, acct kernel.AccountID, module, space kernel.ULID, in search.Input) (search.Result[Version], error) {
	return s.store.SearchVersions(ctx, acct, module, space, in) //nolint:wrapcheck // the store names the read
}

// Suggest lists the values acct's module's versions that in keeps hold.
func (s *Service) Suggest(ctx context.Context, acct kernel.AccountID, module, space kernel.ULID, in search.SuggestionsInput) (search.Suggestions, error) {
	return s.store.SuggestVersions(ctx, acct, module, space, in) //nolint:wrapcheck // as above
}
