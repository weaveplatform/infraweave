package read

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// ModuleRanges reads a module's runs by when they were created. Each
// method joins the transaction its context carries.
type ModuleRanges interface {
	// ModuleRange reads up to q.Limit+1 of acct's module's runs created
	// from q.From until q.To, newest first, those after q.After.
	ModuleRange(ctx context.Context, acct kernel.AccountID, module kernel.ULID, q Query) ([]lifecycle.Run, error)
}

// ModuleRange reads pages of a module's runs created in a range, oldest
// first, rendered by the reads of a Service.
type ModuleRange struct {
	db     tx.Beginner
	ranges ModuleRanges
	views  *Service
}

// NewModuleRange returns the range reads over ranges, rendered by views.
func NewModuleRange(db tx.Beginner, ranges ModuleRanges, views *Service) *ModuleRange {
	return &ModuleRange{db: db, ranges: ranges, views: views}
}

// Runs reads a page of p's module's runs created from q.From until q.To,
// newest first. The caller has decided the access to the module's space.
func (m *ModuleRange) Runs(ctx context.Context, p kernel.Principal, module kernel.ULID, q Query) (Page, error) {
	return snapshot(ctx, m.db, func(ctx context.Context) (Page, error) {
		runs, err := m.ranges.ModuleRange(ctx, p.AccountID, module, q)
		if err != nil {
			return Page{}, err //nolint:wrapcheck // the store names the read
		}
		more := len(runs) > int(q.Limit)
		views, err := m.views.Views(ctx, p, runs[:min(len(runs), int(q.Limit))]...)
		return Page{Views: views, More: more}, err
	})
}
