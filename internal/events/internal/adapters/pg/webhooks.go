package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// The sealed columns of a webhook.
//
// ref: decision 0013
var (
	webhookSecret   = crypt.Column{Table: "webhooks", Name: "secret_sealed", Key: []string{"account_id", "id"}}
	webhookHeader   = crypt.Column{Table: "webhook_secret_headers", Name: "value_sealed", Key: []string{"account_id", "webhook_id", "name"}}
	webhookExchange = crypt.Column{Table: "webhook_deliveries", Name: "exchange_sealed", Key: []string{"account_id", "id"}}
)

const webhookColumns = `w.account_id, w.id, w.space_id, coalesce(w.stack_id, w.module_id), w.module_id IS NOT NULL,
	coalesce(w.slug, ''), coalesce(w.name, ''), w.endpoint, w.enabled, w.retry_on_failure, w.kind = 'audit', w.include_runs, w.labels,
	ARRAY(SELECT h.name FROM webhook_secret_headers h WHERE h.account_id = w.account_id AND h.webhook_id = w.id ORDER BY h.name COLLATE "C"),
	w.created_at, w.updated_at, w.version`

func scanWebhook(row pgx.Row, extra ...any) (webhooks.Webhook, error) {
	var w webhooks.Webhook
	var space, owner *kernel.ULID
	err := row.Scan(append([]any{
		&w.Account, &w.ID, &space, &owner, &w.Owner.Module, &w.Slug, &w.Name, &w.Endpoint, &w.Enabled, &w.Retry, &w.Audit, &w.Runs, &w.Labels, &w.Headers,
		&w.CreatedAt, &w.UpdatedAt, &w.Version,
	}, extra...)...)
	if space != nil {
		w.Space = *space
	}
	if owner != nil {
		w.Owner.ID = *owner
	}
	return w, err //nolint:wrapcheck // each caller names its query
}

// sealSecret is secret sealed for the webhook id, nil when there is none.
func (s *Store) sealSecret(ctx context.Context, account kernel.AccountID, id kernel.ULID, secret *crypt.Value) ([]byte, error) {
	if secret == nil {
		return nil, nil
	}
	sealed, err := s.seal.SealColumn(ctx, webhookSecret, []string{account.UUID(), id.UUID()}, secret.Reveal())
	if err != nil {
		return nil, fmt.Errorf("seal a webhook's secret: %w", err)
	}
	return sealed, nil
}

// webhookError names a refused write: a name, an ID or an endpoint another
// webhook holds.
func webhookError(err error) error {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		switch pe.ConstraintName {
		case "webhooks_name":
			return &webhooks.Taken{Detail: webhooks.NameTaken}
		case "webhooks_slug":
			return &webhooks.Taken{Detail: webhooks.IDTaken}
		case "webhooks_stack_endpoint", "webhooks_module_endpoint":
			return &webhooks.Taken{Detail: webhooks.EndpointTaken}
		}
	}
	return fmt.Errorf("write a webhook: %w", sql.Unavailable(err))
}

// CreateWebhook inserts w. The name is looked for first, because
// PostgreSQL names whichever unique index it checks first, and a name in
// use has its ID in use as well.
func (s *Store) CreateWebhook(ctx context.Context, w webhooks.Webhook, secret *crypt.Value) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	sealed, err := s.sealSecret(ctx, w.Account, w.ID, secret)
	if err != nil {
		return err
	}
	if w.Audit || !w.Owner.ID.IsZero() {
		return s.createOwned(ctx, w, sealed)
	}
	var taken bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT FROM webhooks WHERE account_id = $1 AND name = $2 AND kind = 'named')`,
		w.Account, w.Name).Scan(&taken); err != nil {
		return fmt.Errorf("look for a webhook's name: %w", sql.Unavailable(err))
	}
	if taken {
		return &webhooks.Taken{Detail: webhooks.NameTaken}
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `
INSERT INTO webhooks (account_id, id, kind, space_id, slug, name, endpoint, secret_sealed, enabled, retry_on_failure, labels, created_at, updated_at, version)
VALUES ($1, $2, 'named', $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		w.Account, w.ID, w.Space, w.Slug, w.Name, w.Endpoint, sealed, w.Enabled, w.Retry, w.Labels, w.CreatedAt, w.UpdatedAt, w.Version); err != nil {
		return webhookError(err)
	}
	return nil
}

// createOwned inserts the webhook of a stack, a module or the account.
func (s *Store) createOwned(ctx context.Context, w webhooks.Webhook, sealed []byte) error {
	kind, stack, module := "stack", &w.Owner.ID, (*kernel.ULID)(nil)
	switch {
	case w.Audit:
		kind, stack = "audit", nil
	case w.Owner.Module:
		stack, module = nil, &w.Owner.ID
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `
INSERT INTO webhooks (account_id, id, kind, stack_id, module_id, endpoint, secret_sealed, enabled, retry_on_failure, include_runs, created_at, updated_at, version)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		w.Account, w.ID, kind, stack, module, w.Endpoint, sealed, w.Enabled, w.Retry, w.Runs, w.CreatedAt, w.UpdatedAt, w.Version); err != nil {
		return webhookError(err)
	}
	return nil
}

// WriteWebhook replaces what a change may set. A webhook that is switched on
// again starts without failures.
func (s *Store) WriteWebhook(ctx context.Context, w webhooks.Webhook, secret *crypt.Value) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	sealed, err := s.sealSecret(ctx, w.Account, w.ID, secret)
	if err != nil {
		return err
	}
	if w.Enabled {
		if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM webhook_failure_counts c USING webhooks w
WHERE w.account_id = $1 AND w.id = $2 AND NOT w.enabled AND c.account_id = w.account_id AND c.webhook_id = w.id`, w.Account, w.ID); err != nil {
			return fmt.Errorf("clear a webhook's failures: %w", sql.Unavailable(err))
		}
	}
	var space *kernel.ULID
	var name *string
	if w.Owner.ID.IsZero() && !w.Audit {
		space, name = &w.Space, &w.Name
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE webhooks SET space_id = $3, name = $4, endpoint = $5, enabled = $6,
	retry_on_failure = $7, labels = $8, updated_at = $9, version = $10, secret_sealed = coalesce($11, secret_sealed), include_runs = $12
WHERE account_id = $1 AND id = $2`,
		w.Account, w.ID, space, name, w.Endpoint, w.Enabled, w.Retry, w.Labels, w.UpdatedAt, w.Version, sealed, w.Runs); err != nil {
		return webhookError(err)
	}
	return nil
}

// DeleteWebhook deletes a webhook; its secret headers go with it.
func (s *Store) DeleteWebhook(ctx context.Context, account kernel.AccountID, id kernel.ULID) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM webhooks WHERE account_id = $1 AND id = $2`, account, id); err != nil {
		return fmt.Errorf("delete a webhook: %w", sql.Unavailable(err))
	}
	return nil
}

// NamedWebhook reads account's named webhook slug.
func (s *Store) NamedWebhook(ctx context.Context, account kernel.AccountID, slug string, lock webhooks.Lock) (webhooks.Webhook, error) {
	return s.webhook(ctx, slug, lock, `w.account_id = $1 AND w.slug = $2 AND w.kind = 'named'`, account, slug)
}

// OwnedWebhook reads the webhook id of account's stack or module owner.
func (s *Store) OwnedWebhook(ctx context.Context, account kernel.AccountID, owner, id kernel.ULID, lock webhooks.Lock) (webhooks.Webhook, error) {
	return s.webhook(ctx, id.String(), lock, `w.account_id = $1 AND w.id = $2 AND coalesce(w.stack_id, w.module_id) = $3`, account, id, owner)
}

func (s *Store) webhook(ctx context.Context, name string, lock webhooks.Lock, where string, args ...any) (webhooks.Webhook, error) {
	query := `SELECT ` + webhookColumns + ` FROM webhooks w WHERE ` + where
	if lock == webhooks.Update {
		if !tx.In(ctx) {
			return webhooks.Webhook{}, queue.ErrNoTransaction
		}
		query += ` FOR UPDATE OF w`
	}
	w, err := scanWebhook(tx.Q(ctx, s.db).QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return webhooks.Webhook{}, fmt.Errorf("%w: %q", webhooks.ErrNotFound, name)
	}
	if err != nil {
		return webhooks.Webhook{}, fmt.Errorf("read a webhook: %w", sql.Unavailable(err))
	}
	return w, nil
}

// OwnedWebhooks reads the webhooks of account's stacks and modules owners,
// oldest first.
func (s *Store) OwnedWebhooks(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) ([]webhooks.Webhook, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+webhookColumns+` FROM webhooks w
WHERE w.account_id = $1 AND (w.stack_id = ANY($2) OR w.module_id = ANY($2)) ORDER BY w.id`, account, owners)
	if err != nil {
		return nil, fmt.Errorf("read the webhooks of stacks and modules: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (webhooks.Webhook, error) { return scanWebhook(row) })
	if err != nil {
		return nil, fmt.Errorf("read the webhooks of stacks and modules: %w", sql.Unavailable(err))
	}
	return out, nil
}

// DeleteOwned deletes every webhook and chat subscription of account's stack or
// module owner.
func (s *Store) DeleteOwned(ctx context.Context, account kernel.AccountID, owner kernel.ULID) error {
	for _, table := range []string{"webhooks", "stack_slack_subscriptions", "stack_teams_subscriptions"} {
		if err := s.write(
			ctx,
			"delete the "+table+" of a stack or module",
			`DELETE FROM `+table+` WHERE account_id = $1 AND (stack_id = $2 OR module_id = $2)`,
			account,
			owner,
		); err != nil {
			return err
		}
	}
	return nil
}

// SetWebhookHeaders seals headers onto w and records its new version.
func (s *Store) SetWebhookHeaders(ctx context.Context, w webhooks.Webhook, headers []webhooks.Header) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	for _, h := range headers {
		sealed, err := s.seal.SealColumn(ctx, webhookHeader, []string{w.Account.UUID(), w.ID.UUID(), h.Name}, h.Value.Reveal())
		if err != nil {
			return fmt.Errorf("seal a webhook's header: %w", err)
		}
		if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO webhook_secret_headers (account_id, webhook_id, name, value_sealed)
VALUES ($1, $2, $3, $4) ON CONFLICT (account_id, webhook_id, name) DO UPDATE SET value_sealed = excluded.value_sealed`,
			w.Account, w.ID, h.Name, sealed); err != nil {
			return fmt.Errorf("set a webhook's header: %w", sql.Unavailable(err))
		}
	}
	return s.touchWebhook(ctx, w)
}

// DeleteWebhookHeaders removes the headers names from w and records its new
// version.
func (s *Store) DeleteWebhookHeaders(ctx context.Context, w webhooks.Webhook, names []string) ([]string, error) {
	if !tx.In(ctx) {
		return nil, queue.ErrNoTransaction
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `DELETE FROM webhook_secret_headers
WHERE account_id = $1 AND webhook_id = $2 AND name = ANY($3) RETURNING name`, w.Account, w.ID, names)
	if err != nil {
		return nil, fmt.Errorf("delete a webhook's headers: %w", sql.Unavailable(err))
	}
	removed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("delete a webhook's headers: %w", sql.Unavailable(err))
	}
	return removed, s.touchWebhook(ctx, w)
}

func (s *Store) touchWebhook(ctx context.Context, w webhooks.Webhook) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE webhooks SET updated_at = $3, version = $4 WHERE account_id = $1 AND id = $2`,
		w.Account, w.ID, w.UpdatedAt, w.Version); err != nil {
		return fmt.Errorf("write a webhook's version: %w", sql.Unavailable(err))
	}
	return nil
}

// webhookColumn is the SQL of each of webhooks.Fields.
var webhookColumn = map[string]sqlsearch.Column{
	"name":      {Expr: "w.name", Cast: "text", Text: true},
	"label":     {Expr: "w.labels", Many: true, Text: true},
	"space":     {Expr: "w.space_id", SpaceTree: true},
	"enabled":   {Expr: "w.enabled", Cast: "boolean"},
	"createdAt": {Expr: "w.created_at", Cast: "timestamptz"},
	"updatedAt": {Expr: "w.updated_at", Cast: "timestamptz"},
}

var webhookSearch = func() sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "named-webhooks", From: "webhooks w", Select: webhookColumns, Space: "w.space_id", ID: "w.slug",
		Order: []search.Order{{Field: "name"}},
	}
	for _, field := range webhooks.Fields {
		c := webhookColumn[field.Name]
		c.Field = field
		e.Columns = append(e.Columns, c)
	}
	return e
}()

func webhookScope(account kernel.AccountID, scope webhooks.Scope) sqlsearch.Scope {
	spaces := make([]sqlsearch.SpaceNode, len(scope.Tree))
	for i, n := range scope.Tree {
		spaces[i] = sqlsearch.SpaceNode{Space: n.ID, Parent: n.Parent, ID: n.Slug, Display: n.Name}
	}
	return sqlsearch.Scope{Where: "w.account_id = $1 AND w.kind = 'named'", Args: []any{account}, Reachable: scope.Reachable, Spaces: spaces}
}

// SearchWebhooks reads a page of account's named webhooks in scope.
func (s *Store) SearchWebhooks(ctx context.Context, account kernel.AccountID, in search.Input, scope webhooks.Scope) (search.Result[webhooks.Webhook], error) {
	out, err := sqlsearch.Find(ctx, tx.Q(ctx, s.db), webhookSearch, webhookScope(account, scope), in, scanWebhook)
	if err != nil {
		return out, fmt.Errorf("search webhooks: %w", err)
	}
	return out, nil
}

// SuggestWebhooks lists the values those webhooks hold.
func (s *Store) SuggestWebhooks(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput, scope webhooks.Scope) (search.Suggestions, error) {
	out, err := sqlsearch.Suggest(ctx, tx.Q(ctx, s.db), webhookSearch, webhookScope(account, scope), in)
	if err != nil {
		return out, fmt.Errorf("suggest webhooks: %w", err)
	}
	return out, nil
}

// CountNamedWebhooks counts account's named webhooks.
func (s *Store) CountNamedWebhooks(ctx context.Context, account kernel.AccountID) (int64, error) {
	var n int64
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT count(*) FROM webhooks WHERE account_id = $1 AND kind = 'named'`, account).Scan(&n); err != nil {
		return 0, fmt.Errorf("count webhooks: %w", sql.Unavailable(err))
	}
	return n, nil
}

// WebhookInSpace reports whether a webhook of account lives in space.
func (s *Store) WebhookInSpace(ctx context.Context, account kernel.AccountID, space kernel.ULID) (bool, error) {
	var found bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT FROM webhooks WHERE account_id = $1 AND space_id = $2)`,
		account, space).Scan(&found); err != nil {
		return false, fmt.Errorf("look for a space's webhooks: %w", sql.Unavailable(err))
	}
	return found, nil
}

var _ webhooks.Store = (*Store)(nil)
