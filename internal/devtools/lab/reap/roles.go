package reap

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// rolesPhasePrefix starts the name of the phase of result.json that a
// cloud's left custom roles fail.
const rolesPhasePrefix = "custom roles "

// RoleReport is the custom roles that runs left in one cloud. The reaper
// deletes none of them, so a person has to.
type RoleReport struct {
	// Cutoff is the latest creation time a left role may have: MaxTTL before
	// the reap started, since no run lives longer.
	Cutoff time.Time `json:"cutoff"`
	Left   []Role    `json:"left"`
	// Error is why the roles could not be listed.
	Error string `json:"error,omitempty"`
}

// Role is one custom role a run left.
type Role struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
	// CreatedAt is absent when the cloud names no time; such a role is
	// reported, as its age is unknown.
	CreatedAt time.Time `json:"createdAt,omitzero"`
}

// reportRoles records, for each cloud whose provider is a RoleReporter, the
// custom roles created before the age bound, without those of a run that the
// owners' decisions found active. It reads them after the owners were taken,
// as a teardown deletes the roles of its own run.
func (r *reaper) reportRoles(ctx context.Context, report *Report) {
	active := map[string]bool{}
	for _, o := range report.Owners {
		if o.Decision == DecisionSkippedRunActive || o.Decision == DecisionSkippedInsideTTL {
			active[o.Owner] = true
		}
	}
	ttl, ttlErr := MaxTTL()
	for i := range report.Clouds {
		pr, _ := r.t.Providers.Lookup(report.Clouds[i].Cloud)
		reporter, ok := pr.(provider.RoleReporter)
		if !ok {
			continue
		}
		out := &RoleReport{Cutoff: r.now.Add(-ttl), Left: []Role{}}
		report.Clouds[i].CustomRoles = out
		if ttlErr != nil {
			out.Error = ttlErr.Error()
			continue
		}
		listed, err := reporter.CustomRoles(ctx, r.ids[report.Clouds[i].Cloud])
		if err != nil {
			out.Error = err.Error()
			continue
		}
		for _, role := range listed {
			if !active[role.Owner] && !role.CreatedAt.After(out.Cutoff) {
				out.Left = append(out.Left, Role(role))
			}
		}
	}
}

// rolesPassed reports whether every cloud's custom roles were listed and no
// run left one.
func rolesPassed(r Report) bool {
	for _, c := range r.Clouds {
		if c.CustomRoles != nil && (c.CustomRoles.Error != "" || len(c.CustomRoles.Left) > 0) {
			return false
		}
	}
	return true
}

// rolesPhase is result.json's phase for the custom roles of c.
func rolesPhase(c CloudReport) journal.Phase {
	p := journal.Phase{Name: rolesPhasePrefix + c.Cloud, Error: c.CustomRoles.Error}
	if left := c.CustomRoles.Left; p.Error == "" && len(left) > 0 {
		names := make([]string, 0, len(left))
		for _, role := range left {
			names = append(names, role.Name)
		}
		p.Error = fmt.Sprintf("%d custom roles remain, which a person deletes: %s", len(left), strings.Join(names, ", "))
	}
	p.Passed = p.Error == ""
	return p
}
