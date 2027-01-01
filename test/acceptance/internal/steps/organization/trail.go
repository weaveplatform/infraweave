package organization

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// trailSteps read the accountAdmin account's audit trail from its table, so
// a scenario sees exactly what was recorded, whatever the search answers.
type trailSteps struct {
	w *harness.World
	// before is when the last entry of the page read last was recorded.
	before int32
}

func (s *trailSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^the accountAdmin account's audit trail holds (?:(\d+) )?"([a-z_.]+)"$`, s.holds)
	harness.ProcessOnly(
		sc,
		`^the accountAdmin account's audit trail holds "([a-z_.]+)" by "([^"]+)", shown as "([^"]+)"$`,
		s.holdsBy,
	)
	harness.ProcessOnly(sc, `^the accountAdmin account's audit trail holds by the (\w+) key:$`, s.holdsAll)
	harness.ProcessOnly(sc, `^the accountAdmin account's audit trail holds nothing by the (\w+) key$`, s.holdsNone)
	harness.ProcessOnly(sc, `^the accountAdmin account's audit trail holds no "([a-z_.]+)"$`, s.lacks)
	harness.ProcessOnly(sc, `^the accountAdmin account's audit trail holds (\d+) older entries$`, s.fill)
	sc.Step(`^the answer holds (\d+) audit entries, newest first$`, s.pages)
	sc.Step(`^the browser lists the organization's next page of audit entries through ([AB])$`, s.next)
}

// entries are the recorded entries that the condition where selects, each as
// its action, its affected resource and its actor.
func (s *trailSteps) entries(ctx context.Context, where string, args ...any) ([]string, error) {
	var out []string
	err := s.w.Row(ctx, `SELECT coalesce(array_agg(action || ' ' || affected_type || ' '
			|| coalesce(affected_metadata->>'id', affected_id) || ' by ' || actor_username ORDER BY id), '{}')
		FROM audit_trail_entries WHERE account_id = $1 AND `+where,
		append([]any{harness.UUIDOf(harness.AccountAdmin.Account)}, args...), &out)
	return out, err //nolint:wrapcheck // the harness names the query
}

func (s *trailSteps) holds(ctx context.Context, times, action string) error {
	want, err := strconv.Atoi(cmp.Or(times, "1"))
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	got, err := s.entries(ctx, `action = $2`, action)
	if err != nil {
		return err
	}
	if len(got) != want {
		return fmt.Errorf("%w: the trail holds %d %q entries: %q", harness.ErrStep, len(got), action, got)
	}
	return nil
}

func (s *trailSteps) holdsBy(ctx context.Context, action, who, name string) error {
	return deps.Eventually(ctx, action+" by "+who+" in the trail", //nolint:wrapcheck // names itself
		func(ctx context.Context) (bool, error) {
			all, err := s.entries(ctx, `action = $2`, action)
			if err != nil || len(all) != 1 {
				return false, err
			}
			by, err := s.entries(ctx, `action = $2 AND actor_username = $3 AND body->>'displayName' = $4`, action, who, name)
			return len(by) == 1, err
		})
}

// holdsAll checks each row's action: the trail holds it the given number of
// times of the resource, by the tenant's key, from an address. Every other
// entry of the action must have a row of its own.
func (s *trailSteps) holdsAll(ctx context.Context, tenant string, table *godog.Table) error {
	actor := harness.Tenants[tenant].Actor()
	want, actions := map[string]int{}, map[string]bool{}
	for _, row := range table.Rows[1:] {
		action, of := row.Cells[0].Value, s.w.Resolve(row.Cells[1].Value)
		n, err := strconv.Atoi(row.Cells[2].Value)
		if err != nil {
			return fmt.Errorf("%w: the times of %s: %w", harness.ErrStep, action, err)
		}
		want[action+" "+of+" by "+actor], actions[action] = n, true
	}
	got := map[string]int{}
	var all []string
	for action := range actions {
		entries, err := s.entries(ctx, `action = $2 AND actor_username = $3 AND coalesce(remote_ip, '') <> ''`, action, actor)
		if err != nil {
			return err
		}
		for _, e := range entries {
			got[e]++
		}
		all = append(all, entries...)
	}
	for e := range got {
		if got[e] != want[e] {
			return fmt.Errorf("%w: the trail holds %d of %q, want %d, in:\n%s", harness.ErrStep, got[e], e, want[e], strings.Join(all, "\n"))
		}
	}
	for e := range want {
		if got[e] != want[e] {
			return fmt.Errorf("%w: the trail holds %d of %q, want %d, in:\n%s", harness.ErrStep, got[e], e, want[e], strings.Join(all, "\n"))
		}
	}
	return nil
}

func (s *trailSteps) holdsNone(ctx context.Context, tenant string) error {
	got, err := s.entries(ctx, `actor_username = $2`, harness.Tenants[tenant].Actor())
	if err != nil {
		return err
	}
	if len(got) != 0 {
		return fmt.Errorf("%w: the trail holds %q", harness.ErrStep, got)
	}
	return nil
}

func (s *trailSteps) lacks(ctx context.Context, action string) error {
	got, err := s.entries(ctx, `action = $2`, action)
	if err != nil {
		return err
	}
	if len(got) != 0 {
		return fmt.Errorf("%w: the trail holds %q", harness.ErrStep, got)
	}
	return nil
}

// fill records n entries, a second apart, the newest an hour ago.
func (s *trailSteps) fill(ctx context.Context, n int) error {
	var recorded int
	return s.w.Row(ctx, `WITH made AS (INSERT INTO audit_trail_entries
			(account_id, id, actor_username, action, event_type, affected_type, affected_id, created_at)
		SELECT $1, gen_random_uuid(), 'oidc::alice', 'stack.update', 'UPDATE', 'STACK', 'infra', now() - interval '1 hour' - n * interval '1 second'
		FROM generate_series(1, $2) n RETURNING 1) SELECT count(*) FROM made`,
		[]any{harness.UUIDOf(harness.AccountAdmin.Account), n}, &recorded) //nolint:wrapcheck // the harness names the query
}

// pages checks a page of the search and names the cursor of the next.
func (s *trailSteps) pages(want int) error {
	var page api.SearchAuditTrailEntriesOutput
	if err := json.Unmarshal(s.w.Last().Body, &page); err != nil {
		return fmt.Errorf("decode a page of the audit trail: %w", err)
	}
	newest := func(a, b api.AuditTrailEntriesConnection) int { return cmp.Compare(b.Node.CreatedAt, a.Node.CreatedAt) }
	if len(page.Edges) != want || !slices.IsSortedFunc(page.Edges, newest) {
		return fmt.Errorf("%w: the page holds %d entries: %s", harness.ErrStep, len(page.Edges), s.w.Last().Body)
	}
	// The cursor of an earlier page names the entry before its first.
	if s.before != 0 && page.Edges[0].Node.CreatedAt > s.before {
		return fmt.Errorf("%w: the page begins at %d, after %d", harness.ErrStep, page.Edges[0].Node.CreatedAt, s.before)
	}
	last := page.Edges[want-1]
	s.before, s.w.IDs["next"] = last.Node.CreatedAt, last.Cursor
	return nil
}

func (s *trailSteps) next(ctx context.Context, replica string) error {
	var page api.OrganizationAuditTrailEntryPage
	if err := json.Unmarshal(s.w.Last().Body, &page); err != nil || page.NextCursor == nil {
		return fmt.Errorf("%w: no next page in %s", harness.ErrStep, s.w.Last().Body)
	}
	return s.w.SendAs(
		ctx,
		"the browser",
		http.MethodGet,
		"/api/v1/organization/audit-trail-entries?limit=1&cursor="+url.QueryEscape(*page.NextCursor),
		"",
		replica,
	) //nolint:wrapcheck // the harness names the request
}
