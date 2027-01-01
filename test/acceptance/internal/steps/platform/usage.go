package platform

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// usageSteps give an account runs and worker samples on past days, which no
// scenario can wait for. The usage reads count UTC days that have closed.
//
// ref: report 19 § 11
type usageSteps struct {
	w *harness.World
}

func (u *usageSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^(\d+) days? ago the account "([a-z-]+)" had a (TRACKED|PROPOSED) run "(\w+)" of the stack "(\w+)" `+
		`on (a public worker|the pool "(\w+)") that was "([^"]+)"$`, u.ran)
	harness.ProcessOnly(sc, `^(\d+) days? ago the account "([a-z-]+)" had (\d+) workers of the pool "(\w+)" registered for (\d+) minutes$`,
		u.registered)
	harness.ProcessOnly(sc, `^the last month's first day has (\d+) workers of the pool "(\w+)" and (\d+) of the pool "(\w+)" registered all day$`,
		u.lastMonth)
	sc.Step(`^midnight UTC (\d+) days ago is "(\w+)", and tomorrow's is "(\w+)"$`, u.midnight)
	sc.Step(`^the answer is the CSV$`, u.isCSV)
}

func ago(days int) time.Time {
	return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -days)
}

// midnight keeps two times as the scenario's IDs, in Unix seconds.
func (u *usageSteps) midnight(days int, name, tomorrow string) {
	u.w.IDs[name] = strconv.FormatInt(ago(days).Unix(), 10)
	u.w.IDs[tomorrow] = strconv.FormatInt(ago(-1).Unix(), 10)
}

// id is the scenario's ID of name, a new one when it has none.
func (u *usageSteps) id(name string) string {
	if u.w.IDs[name] == "" {
		u.w.IDs[name] = kernel.NewULID().String()
	}
	return harness.UUIDOf(u.w.IDs[name])
}

// ran stores a run that began at 01:00 UTC on the day, went through states,
// each written as its name and seconds, and then finished. The scenario's ID
// run_2 is when it entered the second, in Unix seconds.
func (u *usageSteps) ran(ctx context.Context, days int, account, typ, run, stack, on, pool, states string) error {
	// The API names a stack by its slug, where the export names it by ULID.
	if _, err := kernel.ParseULID(u.w.IDs[stack]); err != nil && u.w.IDs[stack] != "" {
		var id kernel.ULID
		if err := u.w.Row(ctx, `SELECT id FROM stacks WHERE slug = $1`, []any{u.w.IDs[stack]}, &id); err != nil {
			return err //nolint:wrapcheck // names the query
		}
		u.w.IDs[stack] = id.String()
	}
	worker := "NULL"
	if on != "a public worker" {
		worker = harness.Literal(u.id(pool))
	}
	at := ago(days).Add(time.Hour)
	q := fmt.Sprintf(`INSERT INTO runs (account_id, id, stack_id, worker_pool_id, type, state, commit, triggered_by, created_at)
		SELECT id, '%s', '%s', %s, '%s', 'FINISHED', '{"hash":"abc"}', 'alice', '%s' FROM accounts WHERE slug = '%s';`,
		u.id(run), u.id(stack), worker, typ, at.Format(time.RFC3339), account)
	sequence := 0
	step := func(state string, terminal bool) {
		sequence++
		u.w.IDs[fmt.Sprintf("%s_%d", run, sequence)] = strconv.FormatInt(at.Unix(), 10)
		q += fmt.Sprintf(`INSERT INTO run_state_transitions (account_id, run_id, sequence, state, timestamp, terminal)
			SELECT id, '%s', %d, '%s', '%s', %t FROM accounts WHERE slug = '%s';`,
			u.id(run), sequence, state, at.Format(time.RFC3339), terminal, account)
	}
	for s := range strings.SplitSeq(states, ", ") {
		name, seconds, _ := strings.Cut(s, " ")
		n, err := strconv.Atoi(seconds)
		if err != nil {
			return fmt.Errorf("%w: the state %q has no seconds", harness.ErrStep, s)
		}
		step(name, false)
		at = at.Add(time.Duration(n) * time.Second)
	}
	step("FINISHED", true)
	_, err := u.w.Query(ctx, q)
	return err
}

func (u *usageSteps) registered(ctx context.Context, days int, account string, workers int, pool string, minutes int) error {
	return u.sample(ctx, ago(days), account, workers, pool, minutes)
}

// lastMonth samples two pools of the accountAdmin account over the first day
// of the billing cycle before the current one.
func (u *usageSteps) lastMonth(ctx context.Context, n1 int, pool1 string, n2 int, pool2 string) error {
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, time.UTC)
	if err := u.sample(ctx, first, "acme", n1, pool1, 24*60); err != nil {
		return err
	}
	return u.sample(ctx, first, "acme", n2, pool2, 24*60)
}

// sample stores a sample of the pool for each of minutes from from.
func (u *usageSteps) sample(ctx context.Context, from time.Time, account string, workers int, pool string, minutes int) error {
	_, err := u.w.Query(ctx, fmt.Sprintf(`INSERT INTO worker_pool_samples (account_id, worker_pool_id, sampled_at,
			busy_workers, registered_workers, queued_runs)
		SELECT a.id, '%s', '%s'::timestamptz + m * interval '1 minute', 0, %d, 0
			FROM accounts a, generate_series(0, %d) m WHERE a.slug = '%s'`,
		u.id(pool), from.Format(time.RFC3339), workers, minutes-1, account))
	return err
}

// isCSV checks the last answer's lines against want's, with each {name}
// resolved.
func (u *usageSteps) isCSV(want *godog.DocString) error {
	r := u.w.Last()
	if r.Status != http.StatusOK || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/csv") ||
		strings.TrimSpace(string(r.Body)) != strings.TrimSpace(u.w.Resolve(want.Content)) {
		return fmt.Errorf("%w: answered %d %s %s, want %s", harness.ErrStep, r.Status,
			r.Header.Get("Content-Type"), r.Body, u.w.Resolve(want.Content))
	}
	return nil
}
