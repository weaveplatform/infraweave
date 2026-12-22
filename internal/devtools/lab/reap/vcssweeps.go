package reap

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// VCSSweep is one hosted VCS provider's sweep of the run repositories that
// runs of it left. Their names carry their creation time and no owner, so
// the sweep runs once a reap, apart from the owners, by the provider's own
// prefix and age rule.
type VCSSweep interface {
	// Provider names the provider in the report.
	Provider() string
	// Unset names the variables the sweep reads that are unset; a sweep
	// with any is skipped.
	Unset() []string
	// Secrets are the values, by variable, that no record may show.
	Secrets() map[string]string
	// Stale lists what Sweep would delete now, deleting nothing.
	Stale(ctx context.Context) ([]string, error)
	// Sweep deletes what Stale lists and returns the names it deleted,
	// those deleted before an error included.
	Sweep(ctx context.Context) ([]string, error)
	// Remaining reads back names Sweep deleted and returns those that
	// still answered. Anything it cannot read is an error, never absent.
	Remaining(ctx context.Context, names []string) ([]string, error)
}

// VCSProviderReport is what one hosted VCS provider's sweep found and did.
type VCSProviderReport struct {
	Provider string `json:"provider"`
	// Skipped is why the sweep did not run: its variables are unset.
	Skipped string `json:"skipped,omitempty"`
	// Deleted were deleted and read back as absent; Remaining are what a
	// dry run would delete, or what still answered after its delete.
	Deleted   []string `json:"deleted"`
	Remaining []string `json:"remaining"`
	// Error is why the listing, a delete or the readback failed.
	Error string `json:"error,omitempty"`
}

// vcsPhasePrefix starts the name of a provider's phase in result.json; an
// owner's phase is named by the owner, which never contains a slash.
const vcsPhasePrefix = "vcs-provider/"

// redactVCS adds every sweep's secrets to redactor, each replaced by its
// variable's name in brackets.
func redactVCS(sweeps []VCSSweep, redactor *evidence.Redactor) {
	for _, s := range sweeps {
		secrets := s.Secrets()
		for _, name := range slices.Sorted(maps.Keys(secrets)) {
			redactor.Secret(secrets[name], "["+name+"]")
		}
	}
}

// sweepVCS runs every hosted provider's sweep within the bound and records
// each in the report. A dry run lists what each would delete.
func (r *reaper) sweepVCS(ctx context.Context, report *Report) {
	for _, s := range r.t.VCSSweeps {
		report.VCSProviders = append(report.VCSProviders, r.sweepProvider(ctx, s))
	}
}

func (r *reaper) sweepProvider(ctx context.Context, s VCSSweep) VCSProviderReport {
	out := VCSProviderReport{Provider: s.Provider(), Deleted: []string{}, Remaining: []string{}}
	if unset := s.Unset(); len(unset) > 0 {
		out.Skipped = fmt.Sprintf("%s's sweep needs %s, which %s unset", s.Provider(), strings.Join(unset, " and "), areOrIs(len(unset)))
		return out
	}
	bounded, cancel := context.WithTimeout(ctx, r.s.Bound)
	defer cancel()
	if r.s.DryRun {
		stale, err := s.Stale(bounded)
		out.Remaining = sorted(stale)
		if err != nil {
			out.Error = err.Error()
		}
		return out
	}
	swept, sweepErr := s.Sweep(bounded)
	var remaining []string
	var readErr error
	if len(swept) > 0 {
		remaining, readErr = s.Remaining(bounded, swept)
	}
	for _, name := range sorted(swept) {
		if !slices.Contains(remaining, name) {
			out.Deleted = append(out.Deleted, name)
		}
	}
	out.Remaining = sorted(remaining)
	if err := errors.Join(sweepErr, readErr); err != nil {
		out.Error = err.Error()
	}
	return out
}

func sorted(names []string) []string {
	out := slices.Clone(names)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return out
}

func areOrIs(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// vcsPassed reports whether every sweep that ran was read and deleted all
// it listed; a dry run's remaining names are what it would delete, and a
// skipped sweep fails nothing.
func vcsPassed(r Report) bool {
	for _, v := range r.VCSProviders {
		if v.Error != "" || !r.DryRun && len(v.Remaining) > 0 {
			return false
		}
	}
	return true
}

// vcsPhase is the result.json phase of one provider's sweep.
func vcsPhase(v VCSProviderReport, dryRun bool) journal.Phase {
	p := journal.Phase{Name: vcsPhasePrefix + v.Provider, Error: v.Error, Skipped: v.Skipped}
	if v.Skipped != "" {
		return p
	}
	p.Passed = v.Error == "" && (dryRun || len(v.Remaining) == 0)
	switch {
	case dryRun && len(v.Remaining) > 0:
		p.Note = "would delete: " + strings.Join(v.Remaining, ", ")
	case len(v.Deleted) > 0:
		p.Note = "deleted: " + strings.Join(v.Deleted, ", ")
	}
	if p.Error == "" && !p.Passed {
		p.Error = fmt.Sprintf("%d stale run repositories remain: %s", len(v.Remaining), strings.Join(v.Remaining, ", "))
	}
	return p
}
