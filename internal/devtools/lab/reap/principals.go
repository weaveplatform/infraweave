package reap

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// PrincipalReport is what the sweep of one cloud's integration principals
// found and did. Cutoff is the latest creation time a deleted principal may
// have: MaxTTL before the reap started, since a principal older than the
// longest run outlived the run that created it.
type PrincipalReport struct {
	Cutoff time.Time `json:"cutoff"`
	// Deleted were deleted and read back as absent; Kept are what the
	// cloud's filter keeps, each with its reason; Remaining are what the
	// filter admits that are not deleted, by a dry run or a failed delete.
	Deleted   []Principal `json:"deleted"`
	Kept      []Principal `json:"kept"`
	Remaining []Principal `json:"remaining"`
	// Error is why the listing, or a delete, failed.
	Error string `json:"error,omitempty"`
}

// Principal is one integration principal of a PrincipalReport.
type Principal struct {
	Kind      string    `json:"kind"`
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	CreatedAt time.Time `json:"createdAt,omitzero"`
	// Reason is why it is kept, or why its delete failed.
	Reason string `json:"reason,omitempty"`
	// Deletion is what the delete of a deleted principal leaves, as its
	// cloud names it.
	Deletion string `json:"deletion,omitempty"`
}

func principalOf(p provider.Principal, reason string) Principal {
	return Principal{Kind: p.Kind, ID: p.ID, Name: p.Name, CreatedAt: p.CreatedAt, Reason: reason}
}

// sweepPrincipals sweeps the integration principals of every cloud whose
// provider is a PrincipalSweeper and records each sweep under its cloud's
// entry, which candidates gives every registered cloud. The sweep names no
// owner, so it runs whether or not the cloud's labelled resources were read.
func (r *reaper) sweepPrincipals(ctx context.Context, report *Report) {
	ttl, ttlErr := MaxTTL()
	cutoff := r.now.Add(-ttl)
	for i := range report.Clouds {
		cloud := report.Clouds[i].Cloud
		pr, _ := r.t.Providers.Lookup(cloud)
		sweeper, ok := pr.(provider.PrincipalSweeper)
		if !ok {
			continue
		}
		if ttlErr != nil {
			report.Clouds[i].Principals = &PrincipalReport{Deleted: []Principal{}, Kept: []Principal{}, Remaining: []Principal{}, Error: ttlErr.Error()}
			continue
		}
		report.Clouds[i].Principals = r.sweepCloud(ctx, sweeper, r.ids[cloud], cutoff)
	}
}

// sweepCloud lists one cloud's principals and, unless this is a dry run,
// deletes each one the filter admits within the bound.
func (r *reaper) sweepCloud(ctx context.Context, s provider.PrincipalSweeper, ids provider.Identifiers, cutoff time.Time) *PrincipalReport {
	out := &PrincipalReport{Cutoff: cutoff, Deleted: []Principal{}, Kept: []Principal{}, Remaining: []Principal{}}
	listed, err := s.Principals(ctx, ids, cutoff)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	bounded, cancel := context.WithTimeout(ctx, r.s.Bound)
	defer cancel()
	var errs []error
	for _, p := range listed {
		switch {
		case p.Keep != "":
			out.Kept = append(out.Kept, principalOf(p, p.Keep))
		case r.s.DryRun:
			out.Remaining = append(out.Remaining, principalOf(p, ""))
		default:
			if err := s.DeletePrincipal(bounded, ids, p, cutoff); err != nil {
				errs = append(errs, err)
				out.Remaining = append(out.Remaining, principalOf(p, err.Error()))
				continue
			}
			deleted := principalOf(p, "")
			deleted.Deletion = p.Deletion
			out.Deleted = append(out.Deleted, deleted)
		}
	}
	if err := errors.Join(errs...); err != nil {
		out.Error = err.Error()
	}
	return out
}

// principalsPassed reports whether every sweep was read and deleted all
// the filter admits; a dry run's remaining principals are what it would
// delete.
func principalsPassed(r Report) bool {
	for _, c := range r.Clouds {
		if p := c.Principals; p != nil && (p.Error != "" || !r.DryRun && len(p.Remaining) > 0) {
			return false
		}
	}
	return true
}
