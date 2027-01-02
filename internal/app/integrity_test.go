package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/kernel"
	opapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
)

// TestAccOrphans checks integrity.orphans over every domain's declared
// columns on the migrated schema: nothing is logged while every held row
// is there, a space deleted outside any purge is logged at warn as one ID
// stacks holds and one the registry holds, and a state workspace and lock of no stack and no run are
// logged as the stack and run they hold.
func TestAccOrphans(t *testing.T) {
	ctx := t.Context()
	db := sqltest.Open(t)
	q := db.Primary()
	d, err := newDomains(
		unmetered,
		config.Defaults(),
		db,
		testKeyring(t, q),
		nil,
		nil,
		testEvents(t, q),
		slog.New(slog.DiscardHandler),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Features.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	op := kernel.WithPrincipal(ctx, kernel.Principal{Kind: kernel.PrincipalOperator, Source: "api", Identity: "key"})
	if _, err := d.Access.OperatorAPI().
		OrganizationCreate(op, opapi.OrganizationCreateRequestObject{
			Body: &opapi.OrganizationCreateInput{
				Slug: "orphans", Name: "Orphans",
				Account: opapi.AccountInput{Slug: "orphans", Name: "Orphans"},
			},
		}); err != nil {
		t.Fatal(err)
	}
	var (
		acct kernel.AccountID
		top  kernel.ULID
	)
	if err := q.QueryRow(ctx, `SELECT a.id, s.id FROM accounts a
		JOIN spaces s ON s.account_id = a.id AND s.parent_id IS NULL
		WHERE a.slug = 'orphans'`).Scan(&acct, &top); err != nil {
		t.Fatal(err)
	}
	child := kernel.NewULID()
	for _, s := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO spaces (account_id, id, slug, name, parent_id)
			VALUES ($1, $2, 'child', 'Child', $3)`, []any{acct, child, top}},
		{`INSERT INTO space_closure (account_id, ancestor_id, descendant_id, depth)
			VALUES ($1, $2, $2, 0), ($1, $3, $2, 1)`, []any{acct, child, top}},
		{
			`INSERT INTO stacks (account_id, id, slug, space_id, name, repository, branch,
			provider, vendor)
			VALUES ($1, $2, 'infra', $3, 'Infra', 'infra', 'main', 'GITHUB', 'terraform')`,
			[]any{acct, kernel.NewULID(), child},
		},
		{
			`INSERT INTO modules (account_id, id, slug, name, terraform_provider, space_id,
			provider, repository, branch, workflow_tool)
			VALUES ($1, $2, 'terraform-aws-vpc', 'vpc', 'aws', $3, 'GIT', 'terraform-aws-vpc',
			'main', 'TERRAFORM_FOSS')`,
			[]any{acct, kernel.NewULID(), child},
		},
		{
			`INSERT INTO terraform_providers (account_id, type, space_id) VALUES ($1, 'widgets', $2)`,
			[]any{acct, child},
		},
	} {
		if _, err := q.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatal(err)
		}
	}
	orphans, err := observe.NewGauge(noop.Meter{}, "orphans", "", "", time.Hour, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	run := func() []map[string]any {
		var buf bytes.Buffer
		task := orphansTask(q, slog.New(slog.NewJSONHandler(&buf, nil)), orphans)
		if task.Kind != CountOrphans || task.Every != orphansEvery {
			t.Errorf("task %+v", task)
		}
		if err := task.Handler(ctx, queue.Job{}); err != nil {
			t.Fatal(err)
		}
		var lines []map[string]any
		for line := range bytes.Lines(buf.Bytes()) {
			var m map[string]any
			if err := json.Unmarshal(line, &m); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, m)
		}
		return lines
	}
	if got := run(); len(got) != 0 {
		t.Errorf("with every held row there: %v", got)
	}
	if _, err := q.Exec(
		ctx,
		`DELETE FROM space_closure WHERE descendant_id = $1`,
		child,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `DELETE FROM spaces WHERE id = $1`, child); err != nil {
		t.Fatal(err)
	}
	got := run()
	if len(got) != 3 || got[0]["level"] != "WARN" ||
		got[0]["held"] != "stacks(account_id, space_id)" || got[0]["entity"] != "space" ||
		got[0]["ids"] != float64(1) || got[1]["level"] != "WARN" ||
		got[1]["held"] != "modules(account_id, space_id)" || got[1]["entity"] != "space" ||
		got[1]["ids"] != float64(1) || got[2]["level"] != "WARN" ||
		got[2]["held"] != "terraform_providers(account_id, space_id)" || got[2]["entity"] != "space" ||
		got[2]["ids"] != float64(1) {
		t.Errorf("after a space is deleted outside a purge: %v", got)
	}

	gone := kernel.NewULID()
	if _, err := q.Exec(ctx, `INSERT INTO state_workspaces (account_id, id, stack_id, name)
		VALUES ($1, gen_random_uuid(), $2, '')`, acct, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO state_locks
		(account_id, stack_id, workspace, lock_id, mode, run_id, triggered_by, info)
		VALUES ($1, $2, '', 'a', 'shared', $3, 'alice', '{}')`, acct, gone,
		kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO state_broken_locks
		(account_id, stack_id, workspace, lock_id, run_id) VALUES ($1, $2, '', 'b', $3)`,
		acct, gone, kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	entities := func(lines []map[string]any) []string {
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			out = append(out, fmt.Sprint(line["entity"], " ", line["held"], " ", line["ids"]))
		}
		return out
	}
	state := entities(run())
	want := make([]string, 0, 9)
	want = append(want,
		"space stacks(account_id, space_id) 1",
		"stack state_workspaces(account_id, stack_id) 1",
		"stack state_locks(account_id, stack_id) 1",
		"stack state_broken_locks(account_id, stack_id) 1",
		"run state_locks(account_id, run_id) 1",
		"run state_broken_locks(account_id, run_id) 1",
		"space modules(account_id, space_id) 1",
		"space terraform_providers(account_id, space_id) 1",
	)
	if strings.Join(state, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a workspace, lock and broken lock of no stack or run:\n%s\nwant:\n%s",
			strings.Join(state, "\n"), strings.Join(want, "\n"))
	}

	// A module's context attachment holds the context as a plain column,
	// which the count sees once the context's row is deleted outside any
	// purge.
	shared := kernel.NewULID()
	if _, err := q.Exec(ctx, `INSERT INTO contexts (account_id, id, slug, space_id, name)
		VALUES ($1, $2, 'shared', $3, 'Shared')`, acct, shared, top); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO module_context_attachments
		(account_id, id, module_id, context_id, priority, auto)
		SELECT $1, $2, id, $3, 0, false FROM modules WHERE account_id = $1`,
		acct, kernel.NewULID(), shared); err != nil {
		t.Fatal(err)
	}
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a module's context there:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := q.Exec(ctx, `DELETE FROM contexts WHERE id = $1`, shared); err != nil {
		t.Fatal(err)
	}
	want = append(want, "context module_context_attachments(account_id, context_id) 1")
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("after a module's context is deleted outside a purge:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// A module's policy attachment holds the policy the same way.
	guard := kernel.NewULID()
	if _, err := q.Exec(ctx, `INSERT INTO policies (account_id, id, space_id, name, body, type,
		engine_type, created_at, updated_at)
		VALUES ($1, $2, $3, 'Guard', 'package infraweave', 'PLAN', 'REGO', now(), now())`,
		acct, guard, top); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO module_policy_attachments
		(account_id, id, module_id, policy_id, auto)
		SELECT $1, $2, id, $3, false FROM modules WHERE account_id = $1`,
		acct, kernel.NewULID(), guard); err != nil {
		t.Fatal(err)
	}
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a module's policy there:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := q.Exec(ctx, `DELETE FROM policies WHERE id = $1`, guard); err != nil {
		t.Fatal(err)
	}
	want = append(want, "policy module_policy_attachments(account_id, policy_id) 1")
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("after a module's policy is deleted outside a purge:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// A module's AWS attachment holds the integration as a plain column,
	// which the count sees once the integration's row is deleted outside
	// any purge.
	deploy := kernel.NewULID()
	if _, err := q.Exec(ctx, `INSERT INTO aws_integrations (account_id, id, space_id, name,
		role_arn, duration_seconds) VALUES ($1, $2, $3, 'Deploy', 'arn:aws:iam::222222222222:role/deploy', 3600)`,
		acct, deploy, top); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO module_aws_attachments
		(account_id, id, module_id, integration_id, read, write)
		SELECT $1, $2, id, $3, true, false FROM modules WHERE account_id = $1`,
		acct, kernel.NewULID(), deploy); err != nil {
		t.Fatal(err)
	}
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a module's AWS integration there:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := q.Exec(ctx, `DELETE FROM aws_integrations WHERE id = $1`, deploy); err != nil {
		t.Fatal(err)
	}
	want = append(want, "aws_integration module_aws_attachments(account_id, integration_id) 1")
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("after a module's AWS integration is deleted outside a purge:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// A module's Azure attachment holds its integration as the AWS one
	// does.
	azure := kernel.NewULID()
	if _, err := q.Exec(ctx, `INSERT INTO azure_integrations (account_id, id, space_id, name,
		tenant_id, application_id, object_id, display_name)
		VALUES ($1, $2, $3, 'Azure', 'tenant', 'application', 'object', 'infraweave')`,
		acct, azure, top); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO module_azure_attachments
		(account_id, id, module_id, integration_id, read, write)
		SELECT $1, $2, id, $3, false, true FROM modules WHERE account_id = $1`,
		acct, kernel.NewULID(), azure); err != nil {
		t.Fatal(err)
	}
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a module's Azure integration there:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := q.Exec(ctx, `DELETE FROM azure_integrations WHERE id = $1`, azure); err != nil {
		t.Fatal(err)
	}
	want = append(want, "azure_integration module_azure_attachments(account_id, integration_id) 1")
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("after a module's Azure integration is deleted outside a purge:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// A module holds the VCS integration it binds the same way.
	bound := kernel.NewULID()
	if _, err := q.Exec(ctx, `INSERT INTO vcs_integrations (account_id, id, provider, slug,
			name, space_id, description, labels, is_default, credentials_sealed,
			webhook_secret_sealed)
		VALUES ($1, $2, 'GITLAB', 'bound', 'Bound', $3, '', '{}', false, '\x00', '\x00')`,
		acct, bound, top); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `UPDATE modules SET vcs_integration_id = $2 WHERE account_id = $1`,
		acct, bound); err != nil {
		t.Fatal(err)
	}
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a module's integration there:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := q.Exec(ctx, `DELETE FROM vcs_integrations WHERE id = $1`, bound); err != nil {
		t.Fatal(err)
	}
	want = append(want, "vcs_integration modules(account_id, vcs_integration_id) 1")
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("after a module's integration is deleted outside a purge:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A module version's test run holds the run the runs domain created.
	tested, release := kernel.NewULID(), kernel.NewULID()
	for _, s := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO modules (account_id, id, slug, name, terraform_provider, space_id, provider,
			repository, branch, workflow_tool)
		VALUES ($1, $2, 'terraform-aws-tested', 'tested', 'aws', $3, 'GIT', 'terraform-aws-tested',
			'main', 'TERRAFORM_FOSS')`, []any{acct, tested, top}},
		{`INSERT INTO module_versions (account_id, module_id, id, number, number_order, state, commit)
		VALUES ($1, $2, $3, '0.1.0', '\x00', 'PENDING', '{}')`, []any{acct, tested, release}},
		{`INSERT INTO module_version_test_runs (account_id, module_id, version_id, run_id, test_index,
			test_id, name, negative)
		VALUES ($1, $2, $3, gen_random_uuid(), 0, '', 'plain', false)`, []any{acct, tested, release}},
	} {
		if _, err := q.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatal(err)
		}
	}
	want = append(want, "run module_version_test_runs(account_id, run_id) 1")
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a version's test run whose run is gone:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A module version names the PARSE run that parses its metadata.
	if _, err := q.Exec(ctx, `INSERT INTO module_versions (account_id, module_id, id, number, number_order,
			state, commit, parse_run_id)
		VALUES ($1, $2, $3, '0.2.0', '\x01', 'PENDING', '{}', gen_random_uuid())`,
		acct, tested, kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	want = append(want, "run module_versions(account_id, parse_run_id) 1")
	if got := entities(run()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a version whose PARSE run is gone:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A module's run holds the module; deleting the module's row outside
	// its deletion leaves the run.
	if _, err := q.Exec(ctx, `INSERT INTO runs (account_id, id, module_id, module, type, state, commit, triggered_by)
		VALUES ($1, $2, $3, '{}', 'TESTING', 'FINISHED', '{}', 'registry')`, acct, kernel.NewULID(), tested); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `DELETE FROM modules WHERE id = $1`, tested); err != nil {
		t.Fatal(err)
	}
	if got := entities(run()); !slices.Contains(got, "module runs(account_id, module_id) 1") {
		t.Errorf("after a module is deleted before its runs:\n%s\nwant module runs(account_id, module_id) 1 among them",
			strings.Join(got, "\n"))
	}
	// A share of a module holds its target space as a plain column, which the
	// count sees when the space is not there.
	if _, err := q.Exec(ctx, `INSERT INTO module_shares (account_id, id, module_id, target_space_id)
		SELECT $1, $2, id, $3 FROM modules WHERE account_id = $1 AND slug = 'terraform-aws-vpc'`,
		acct, kernel.NewULID(), kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	if got := entities(run()); !slices.Contains(got, "space module_shares(account_id, target_space_id) 1") {
		t.Errorf("with a share to a space that is not there:\n%s\nwant space module_shares(account_id, target_space_id) 1 among them",
			strings.Join(got, "\n"))
	}
	// A share to another account holds the account as a plain column the
	// same way.
	if _, err := q.Exec(ctx, `INSERT INTO module_shares (account_id, id, module_id, target_account_id)
		SELECT $1, $2, id, $3 FROM modules WHERE account_id = $1 AND slug = 'terraform-aws-vpc'`,
		acct, kernel.NewULID(), kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	if got := entities(run()); !slices.Contains(got, "account module_shares(target_account_id) 1") {
		t.Errorf("with a share to an account that is not there:\n%s\nwant account module_shares(target_account_id) 1 among them",
			strings.Join(got, "\n"))
	}
	// The record of a module version a stack uses holds the stack and the
	// run in the consuming account, which is not the module's.
	if _, err := q.Exec(ctx, `WITH v AS (
			INSERT INTO module_versions (account_id, id, module_id, number, number_order, state, commit, triggered_by)
			SELECT $1, $2, id, '1.0.0', '\x00', 'ACTIVE', '{}', 'test' FROM modules
			WHERE account_id = $1 AND slug = 'terraform-aws-vpc'
			RETURNING account_id, id, module_id),
		runs AS (INSERT INTO module_consumers (account_id, stack_id, used_run, finished_run, consumer_run)
			VALUES ($3, $4, $5, $5, $5))
		INSERT INTO module_version_consumers (account_id, module_id, version_id, consumer_account_id, stack_id,
			run_id, recorded_at)
		SELECT account_id, module_id, id, $3, $4, $5, now() FROM v`,
		acct, kernel.NewULID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	consumed := entities(run())
	for _, held := range []string{
		"account module_version_consumers(consumer_account_id) 1",
		"stack module_version_consumers(consumer_account_id, stack_id) 1",
		"run module_version_consumers(consumer_account_id, run_id) 1",
		"account module_consumers(account_id) 1",
		"stack module_consumers(account_id, stack_id) 1",
		"run module_consumers(account_id, used_run) 1",
		"run module_consumers(account_id, finished_run) 1",
		"run module_consumers(account_id, consumer_run) 1",
	} {
		if !slices.Contains(consumed, held) {
			t.Errorf("with a version used by a stack that is not there:\n%s\nwant %s among them",
				strings.Join(consumed, "\n"), held)
		}
	}
	db.Close()
	if err := orphansTask(q, discard(), orphans).Handler(ctx, queue.Job{}); err == nil {
		t.Error("a closed database counted")
	}
}

// uncounted are the ID columns that name another domain's row and are
// deliberately not declared in held, by why a missing row is no orphan.
var uncounted = map[string][]string{
	"history that outlives the row it names": {
		"audit_trail_entries.account_id", "organization_audit_trail_entries.organization_id",
		"event_deliveries.policy_id", "policy_evaluations.policy_id", "policy_evaluations.run_id",
		"policy_evaluations.space_id", "run_flags.policy_id", "run_policy_receipts.policy_id",
		"runs.public_worker_pool_id", "runs.worker_pool_id", "slack_messages.run_id",
		"teams_messages.run_id", "vcs_check_action_effects.stack_id", "vcs_check_bindings.run_id",
		"vcs_deliveries.integration_id", "vcs_deployment_resources.run_id",
		"vcs_deployment_runs.run_id", "vcs_deployment_states.run_id",
		"vcs_pr_comments.integration_id", "vcs_pr_comments.run_id", "vcs_pr_comments.stack_id",
		"worker_pool_samples.worker_pool_id",
	},
	"a run that no longer exists has ended": {"drift_detection.run_id", "sessions.run_id"},
	"the access domain's own account or organization, in a row that expires": {
		"oauth_requests.account_id", "oauth_requests.organization_id",
		"terraform_login_codes.account_id", "terraform_login_codes.organization_id",
	},
	"a platform table, whose rows of no account have the zero or no ID": {
		"events.account_id", "integration_health.account_id", "jobs.account_id",
	},
}

// TestAccHeldColumnsAreDeclared fails on a column that holds another
// domain's ID with neither a foreign key, a declaration in held nor a
// reason in uncounted: integrity.orphans would never look at it, and its
// orphans would go unseen.
func TestAccHeldColumnsAreDeclared(t *testing.T) {
	known := map[string]string{}
	for _, h := range held() {
		known[h.Table+"."+h.Columns[len(h.Columns)-1]] = "declared"
	}
	for why, columns := range uncounted {
		for _, c := range columns {
			if known[c] != "" {
				t.Errorf("%s is both %s and uncounted", c, known[c])
			}
			known[c] = why
		}
	}
	// A bare integration_id names one without its kind.
	owned := keys()
	names := make([]string, 0, len(owned)+1)
	names = append(names, "integration_id")
	for _, k := range owned {
		names = append(names, k.Entity+"_id")
	}
	rows, err := sqltest.Open(t).Primary().Query(t.Context(), `
		SELECT c.relname || '.' || a.attname
		FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid
		WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p')
		  AND NOT c.relispartition AND a.attnum > 0 AND NOT a.attisdropped
		  AND a.atttypid = 'uuid'::regtype
		  AND EXISTS (SELECT 1 FROM unnest($1::text[]) n
		    WHERE a.attname = n OR a.attname LIKE '%\_' || n)
		  AND NOT EXISTS (SELECT 1 FROM pg_constraint k
		    WHERE k.conrelid = c.oid AND k.contype = 'f' AND a.attnum = ANY (k.conkey))
		ORDER BY 1`, names)
	if err != nil {
		t.Fatal(err)
	}
	columns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range columns {
		if known[c] == "" {
			t.Errorf("%s names another domain's row: declare it in its domain's Held, "+
				"or say in uncounted why a missing row is no orphan", c)
		}
	}
	for why, excused := range uncounted {
		for _, c := range excused {
			if !slices.Contains(columns, c) {
				t.Errorf("%s (%s) is no such column; drop it from uncounted", c, why)
			}
		}
	}
}
