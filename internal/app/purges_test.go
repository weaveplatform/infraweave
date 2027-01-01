package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/kernel"
	opapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// TestAccPurges checks the purges as the server wires them: deleting an
// organization removes access' rows at once, and the outbox's workers then
// run each domain's purge, which remove the organization's entitlement,
// its accounts' limits and feature preview settings, their stacks, their contexts with their elements
// and attachments and the stacks' own elements, their worker pools with
// their workers, their stacks' state workspaces and locks, and their
// stacks' schedules, and their modules, their Terraform provider versions,
// drafts and published, with their platforms, whose files, pending or
// live, are marked for deletion, and leave
// another organization's. An account's own purge removes its limits and
// feature preview settings alone.
func TestAccPurges(t *testing.T) {
	ctx := t.Context()
	db := sqltest.Open(t)
	q := db.Primary()
	events := testEvents(t, q)
	keys := testKeyring(t, q)
	objects := testObjects(t, q, keys).Objects
	d, err := newDomains(
		unmetered,
		config.Defaults(),
		db,
		keys,
		objects,
		nil,
		events,
		slog.New(slog.DiscardHandler),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Features.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := newDomains(
		unmetered,
		config.Defaults(),
		db,
		keys,
		objects,
		nil,
		events,
		slog.New(slog.DiscardHandler),
	); err == nil {
		t.Error("the purges subscribed twice to one outbox")
	}
	op := kernel.WithPrincipal(ctx, kernel.Principal{Kind: kernel.PrincipalOperator, Source: "api", Identity: "key"})
	type tenant struct {
		org  kernel.OrganizationID
		acct kernel.AccountID
	}
	create := func(slug string) tenant {
		if _, err := d.Access.OperatorAPI().
			OrganizationCreate(op, opapi.OrganizationCreateRequestObject{
				Body: &opapi.OrganizationCreateInput{
					Slug: slug, Name: slug, Account: opapi.AccountInput{Slug: slug, Name: slug},
				},
			}); err != nil {
			t.Fatal(err)
		}
		var x tenant
		if err := q.QueryRow(ctx, `SELECT organization_id, id FROM accounts WHERE slug = $1`,
			slug).Scan(&x.org, &x.acct); err != nil {
			t.Fatal(err)
		}
		limit := d.Features.Entitlements().LimitNames()[0]
		if err := d.Features.Entitlements().
			SetAccountLimit(ctx, x.org, x.acct, limit, 1); err != nil {
			t.Fatal(err)
		}
		if err := d.Features.Entitlements().
			SetFeaturePreviewsEnabled(ctx, x.acct, true); err != nil {
			t.Fatal(err)
		}
		if err := d.Features.Entitlements().
			SetPersonalFeaturePreviewsEnabled(ctx, x.acct, kernel.NewMemberID(), false); err != nil {
			t.Fatal(err)
		}
		for i := range 3 {
			if _, err := q.Exec(
				ctx,
				`INSERT INTO stacks (account_id, id, slug, space_id, name,
				repository, branch, provider, vendor)
				VALUES ($1, $2, $3, $4, 'Infra', 'infra', 'main', 'GITHUB', 'terraform')`,
				x.acct,
				kernel.NewULID(),
				fmt.Sprintf("infra-%d", i),
				kernel.NewULID(),
			); err != nil {
				t.Fatal(err)
			}
		}
		shared, stack, pool, policy := kernel.NewULID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
		draft, published := kernel.NewULID(), kernel.NewULID()
		for _, stmt := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO member_preview_feature_opt_outs (account_id, member_id, feature)
				VALUES ($1, $2, 'insights')`, []any{kernel.NewULID()}},
			{`INSERT INTO policies (account_id,id,space_id,name,body,type,engine_type,created_at,updated_at)
				VALUES ($1,$2,$3,'Guard','package infraweave','PLAN','REGO_V1',now(),now())`, []any{policy, x.acct.ULID}},
			{`INSERT INTO policy_stack_attachments (account_id,id,policy_id,stack_id,created_at)
				VALUES ($1,$4,$2,$3,now())`, []any{policy, stack, kernel.NewULID()}},
			{`INSERT INTO contexts (account_id, id, slug, space_id, name)
				VALUES ($1, $2, 'shared', $3, 'Shared')`, []any{shared, kernel.NewULID()}},
			{
				`INSERT INTO config_elements (account_id, id, context_id, stack_id, element,
				file_mount, value_sealed, checksum, write_only)
				VALUES ($1, $2, $3, NULL, 'A', false, '\x00', '', false),
					($1, $4, NULL, $5, 'B', false, '\x00', '', false)`,
				[]any{kernel.NewULID(), shared, kernel.NewULID(), stack},
			},
			{`INSERT INTO context_attachments (account_id, id, context_id, stack_id)
				VALUES ($1, $2, $3, $4)`, []any{kernel.NewULID(), shared, stack}},
			{
				`INSERT INTO worker_pools (account_id, id, name, space_id, certificate, serial,
				organization_id) VALUES ($1, $2, 'Builders', $3, '\x00', 2, $4)`,
				[]any{pool, kernel.NewULID(), x.org},
			},
			{`INSERT INTO workers (account_id, id, pool_id, serial, organization_id)
				VALUES ($1, $2, $3, 2, $4)`, []any{kernel.NewULID(), pool, x.org}},
			{`INSERT INTO worker_nonces (account_id, pool_id, jti, expires_at)
				VALUES ($1, $2, 'j', now())`, []any{pool}},
			{`INSERT INTO worker_runner_images (account_id, private_image)
				VALUES ($1, 'x')`, nil},
			{`INSERT INTO worker_pool_samples (account_id, worker_pool_id, sampled_at,
				busy_workers, registered_workers, queued_runs)
				VALUES ($1, $2, now(), 0, 1, 0)`, []any{pool}},
			{`INSERT INTO state_workspaces (account_id, id, stack_id, name)
				VALUES ($1, gen_random_uuid(), $2, '')`, []any{stack}},
			{
				`INSERT INTO state_locks (account_id, stack_id, workspace, lock_id, mode, run_id,
				triggered_by, info) VALUES ($1, $2, '', 'l', 'shared', $3, 'alice', '{}')`,
				[]any{stack, kernel.NewULID()},
			},
			{
				`INSERT INTO state_broken_locks (account_id, stack_id, workspace, lock_id, run_id)
				VALUES ($1, $2, '', 'b', $3)`,
				[]any{stack, kernel.NewULID()},
			},
			{
				`INSERT INTO scheduled_jobs (account_id, id, stack_id, kind, timestamp_schedule,
				next_fire_at) VALUES ($1, $2, $3, 'delete', now(), now())`,
				[]any{kernel.NewULID(), stack},
			},
			{
				`INSERT INTO modules (account_id, id, slug, name, terraform_provider, space_id,
				provider, repository, branch, workflow_tool)
				VALUES ($1, $2, 'terraform-aws-vpc', 'vpc', 'aws', $3, 'GIT', 'terraform-aws-vpc',
				'main', 'TERRAFORM_FOSS')`,
				[]any{kernel.NewULID(), kernel.NewULID()},
			},
			{
				`INSERT INTO module_context_attachments (account_id, id, module_id, context_id, priority,
				auto) SELECT $1, $2, id, $3, 0, false FROM modules WHERE account_id = $1`,
				[]any{kernel.NewULID(), kernel.NewULID()},
			},
			{
				`INSERT INTO module_policy_attachments (account_id, id, module_id, policy_id, auto)
				SELECT $1, $2, id, $3, false FROM modules WHERE account_id = $1`,
				[]any{kernel.NewULID(), kernel.NewULID()},
			},
			{
				`INSERT INTO module_aws_attachments (account_id, id, module_id, integration_id, read, write)
				SELECT $1, $2, id, $3, true, false FROM modules WHERE account_id = $1`,
				[]any{kernel.NewULID(), kernel.NewULID()},
			},
			{
				`INSERT INTO module_azure_attachments (account_id, id, module_id, integration_id, read, write)
				SELECT $1, $2, id, $3, false, true FROM modules WHERE account_id = $1`,
				[]any{kernel.NewULID(), kernel.NewULID()},
			},
			{
				`INSERT INTO module_config_elements (account_id, module_id, name, file_mount, value_sealed,
				checksum, write_only) SELECT $1, id, 'TOKEN', false, '\x00', '', true FROM modules
				WHERE account_id = $1`,
				nil,
			},
			{
				`INSERT INTO module_versions (account_id, module_id, id, number, number_order, state, commit)
				SELECT $1, id, $2, '0.1.0', '\x00', 'PENDING', '{}' FROM modules WHERE account_id = $1`,
				[]any{kernel.NewULID()},
			},
			{
				`INSERT INTO module_version_test_runs (account_id, module_id, version_id, run_id, test_index,
				test_id, name, negative) SELECT $1, module_id, id, $2, 0, '', 'plain', false
				FROM module_versions WHERE account_id = $1`,
				[]any{kernel.NewULID()},
			},
			{
				`INSERT INTO gpg_keys (account_id, id, key_id, name, ascii_armor, created_by)
				VALUES ($1, $2, 'B50361E549F7E95C', 'release', 'armour', 'admin')`,
				[]any{kernel.NewULID()},
			},
			{
				`INSERT INTO terraform_providers (account_id, type, space_id) VALUES ($1, 'widgets', $2)`,
				[]any{kernel.NewULID()},
			},
			{
				`INSERT INTO provider_versions (account_id, id, provider_type, number, status, gpg_key_id,
				sums_key, sums_sha256, sums_size, signature_key, signature_sha256, signature_size)
				SELECT $1, $2, 'widgets', '1.2.0', 'DRAFT', id, $3 || '/sums', '00', 1,
				$3 || '/sig', '00', 1 FROM gpg_keys WHERE account_id = $1`,
				[]any{draft, x.acct.String()},
			},
			{
				`INSERT INTO provider_version_platforms (account_id, version_id, os, arch, archive_key,
				archive_sha256, archive_size, binary_sha256)
				VALUES ($1, $2, 'linux', 'amd64', $3 || '/archive', '00', 1, '00')`,
				[]any{draft, x.acct.String()},
			},
			{
				`INSERT INTO provider_versions (account_id, id, provider_type, number, status, gpg_key_id,
				sums_key, sums_sha256, sums_size, signature_key, signature_sha256, signature_size, published_at)
				SELECT $1, $2, 'widgets', '1.1.0', 'PUBLISHED', id, $3 || '/published-sums', '00', 1,
				$3 || '/published-sig', '00', 1, now() FROM gpg_keys WHERE account_id = $1`,
				[]any{published, x.acct.String()},
			},
			{
				`INSERT INTO provider_version_platforms (account_id, version_id, os, arch, archive_key,
				archive_sha256, archive_size, binary_sha256)
				VALUES ($1, $2, 'linux', 'amd64', $3 || '/published-archive', '00', 1, '00')`,
				[]any{published, x.acct.String()},
			},
			{
				`INSERT INTO blob_objects (store, key, size, sha256, state)
				SELECT 'modules', $2 || k, 1, decode(repeat('00', 32), 'hex'), 'live'
				FROM unnest(ARRAY['/published-sums', '/published-sig', '/published-archive',
					'/published-docs']) k
				WHERE $1::uuid IS NOT NULL`,
				[]any{x.acct.String()},
			},
			{
				`INSERT INTO blob_objects (store, key, size, state, kept)
				SELECT 'modules', $2 || k, 1, 'pending', true FROM unnest(ARRAY['/sums', '/sig', '/archive']) k
				WHERE $1::uuid IS NOT NULL`,
				[]any{x.acct.String()},
			},
			{
				`INSERT INTO provider_version_docs (account_id, version_id, key, filename, type, object_key, size)
				VALUES ($1, $2, 'docs/index.md', 'index.md', 'OVERVIEW', $3 || '/published-docs', 1)`,
				[]any{published, x.acct.String()},
			},
		} {
			if _, err := q.Exec(ctx, stmt.sql, append([]any{x.acct}, stmt.args...)...); err != nil {
				t.Fatal(err)
			}
		}
		return x
	}
	gone, kept := create("gone"), create("kept")
	count := func(query string, args ...any) int {
		var n int
		if err := q.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	held := func(x tenant) int {
		return count(`SELECT
			(SELECT count(*) FROM stacks WHERE account_id = $2)
			+ (SELECT count(*) FROM account_limits WHERE account_id = $2)
			+ (SELECT count(*) FROM account_feature_previews WHERE account_id = $2)
			+ (SELECT count(*) FROM member_feature_preview_opt_outs WHERE account_id = $2)
			+ (SELECT count(*) FROM member_preview_feature_opt_outs WHERE account_id = $2)
			+ (SELECT count(*) FROM organization_entitlements WHERE organization_id = $1)
			+ (SELECT count(*) FROM contexts WHERE account_id = $2)
			+ (SELECT count(*) FROM config_elements WHERE account_id = $2)
			+ (SELECT count(*) FROM context_attachments WHERE account_id = $2)
			+ (SELECT count(*) FROM policies WHERE account_id = $2)
			+ (SELECT count(*) FROM policy_stack_attachments WHERE account_id = $2)
			+ (SELECT count(*) FROM worker_pools WHERE account_id = $2)
			+ (SELECT count(*) FROM workers WHERE account_id = $2)
			+ (SELECT count(*) FROM worker_nonces WHERE account_id = $2)
			+ (SELECT count(*) FROM worker_runner_images WHERE account_id = $2)
			+ (SELECT count(*) FROM worker_pool_samples WHERE account_id = $2)
			+ (SELECT count(*) FROM state_workspaces WHERE account_id = $2)
			+ (SELECT count(*) FROM state_locks WHERE account_id = $2)
			+ (SELECT count(*) FROM state_broken_locks WHERE account_id = $2)
			+ (SELECT count(*) FROM scheduled_jobs WHERE account_id = $2)
			+ (SELECT count(*) FROM modules WHERE account_id = $2)
			+ (SELECT count(*) FROM module_context_attachments WHERE account_id = $2)
			+ (SELECT count(*) FROM module_config_elements WHERE account_id = $2)
			+ (SELECT count(*) FROM module_policy_attachments WHERE account_id = $2)
			+ (SELECT count(*) FROM module_aws_attachments WHERE account_id = $2)
			+ (SELECT count(*) FROM module_azure_attachments WHERE account_id = $2)
			+ (SELECT count(*) FROM module_versions WHERE account_id = $2)
			+ (SELECT count(*) FROM module_version_test_runs WHERE account_id = $2)
			+ (SELECT count(*) FROM gpg_keys WHERE account_id = $2)
			+ (SELECT count(*) FROM provider_versions WHERE account_id = $2)
			+ (SELECT count(*) FROM provider_version_platforms WHERE account_id = $2)
			+ (SELECT count(*) FROM provider_version_docs WHERE account_id = $2)
			+ (SELECT count(*) FROM terraform_providers WHERE account_id = $2)`,
			x.org, x.acct)
	}

	if _, err := d.Access.OperatorAPI().OrganizationDelete(op,
		opapi.OrganizationDeleteRequestObject{Organization: "gone"}); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM accounts WHERE id = $1`, gone.acct); n != 0 {
		t.Errorf("the deleted organization's account is still there")
	}
	if n := held(gone); n != 38 {
		t.Fatalf("before the purges: %d rows of the deleted organization, want 38", n)
	}

	reg := queue.NewRegistry()
	if err := events.Register(reg); err != nil {
		t.Fatal(err)
	}
	cfg := queue.Defaults()
	cfg.PollInterval = 20 * time.Millisecond
	w := queue.NewWorkers(queue.New(q), reg, cfg, queue.AllowAll{}, nil, discard(), "test")
	running, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { w.Run(running) })
	t.Cleanup(func() {
		stop()
		wg.Wait()
	})
	deadline := time.After(15 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for held(gone) != 0 {
		select {
		case <-deadline:
			t.Fatalf("after the purges: %d rows of the deleted organization", held(gone))
		case <-tick.C:
		}
	}
	if n := held(kept); n != 38 {
		t.Errorf("another organization keeps %d rows, want 38", n)
	}
	if _, err := d.Registry.Modules().BySlug(ctx, gone.acct, "terraform-aws-vpc"); !errors.Is(err, registryapi.ErrNotFound) {
		t.Errorf("a purged account's module reads %v, want registryapi.ErrNotFound", err)
	}
	if _, err := d.Registry.Modules().BySlug(ctx, kept.acct, "terraform-aws-vpc"); err != nil {
		t.Errorf("another account's module reads %v", err)
	}
	if n := count(`SELECT count(*) FROM blob_objects WHERE key LIKE $1 AND state <> 'deleting'`,
		gone.acct.String()+"/%"); n != 0 {
		t.Errorf("%d of the purged account's provider version files are not deleting or gone", n)
	}
	if n := count(`SELECT count(*) FROM blob_objects WHERE key LIKE $1 AND state = 'pending'`,
		kept.acct.String()+"/%"); n != 3 {
		t.Errorf("another account keeps %d pending provider version files, want 3", n)
	}
	if n := count(`SELECT count(*) FROM blob_objects WHERE key LIKE $1 AND state = 'live'`,
		kept.acct.String()+"/%"); n != 4 {
		t.Errorf("another account keeps %d live provider version files, want 4", n)
	}

	if err := d.Features.Purge(ctx, kept.org, kept.acct, false); err != nil {
		t.Fatal(err)
	}
	if n := held(kept); n != 34 {
		t.Errorf("after an account's own features purge, %d rows, want 34", n)
	}
}

// TestUnitPurgeHandler checks that a document that does not decode never
// reaches the purge and kills its job at once.
func TestUnitPurgeHandler(t *testing.T) {
	ran := false
	h := purge(func(context.Context, accessapi.Deleted) error {
		ran = true
		return nil
	})
	err := h(t.Context(), outbox.Event{Kind: accessapi.DeletedKind, Document: []byte(`[]`)},
		queue.Job{})
	if err == nil || ran {
		t.Errorf("a bad document = %v, ran %t", err, ran)
	}
	if err := h(t.Context(), outbox.Event{Document: []byte(`{}`)}, queue.Job{}); err != nil ||
		!ran {
		t.Errorf("a document = %v, ran %t", err, ran)
	}
}
