package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// contextColumns are a module context attachment's columns as
// scanContext reads them.
const contextColumns = `account_id, id, module_id, context_id, priority, auto, created_at`

func scanContext(row pgx.Row) (configapi.ModuleContextAttachment, error) {
	var a configapi.ModuleContextAttachment
	err := row.Scan(&a.Account, &a.ID, &a.Module, &a.Context, &a.Priority, &a.Auto, &a.CreatedAt)
	return a, err //nolint:wrapcheck // callers name the read
}

// AttachContext writes a, or sets the priority of the attachment its
// context already has to its module and makes it one by hand. An
// automatic a leaves an existing attachment as it is, so a label never
// takes over an attachment an admin made.
func (s *Store) AttachContext(ctx context.Context, a configapi.ModuleContextAttachment) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_context_attachments AS m
			(`+contextColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (account_id, module_id, context_id)
		DO UPDATE SET priority = CASE WHEN EXCLUDED.auto THEN m.priority ELSE EXCLUDED.priority END,
			auto = m.auto AND EXCLUDED.auto`,
		a.Account, a.ID, a.Module, a.Context, a.Priority, a.Auto, a.CreatedAt)
	if err != nil {
		return fmt.Errorf("registry: attach context %s to module %s: %w", a.Context, a.Module,
			sql.Unavailable(err))
	}
	return nil
}

// DetachContext deletes acct's module context attachment id and answers
// it as it was.
func (s *Store) DetachContext(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (configapi.ModuleContextAttachment, bool, error) {
	a, err := scanContext(tx.Q(ctx, s.db).QueryRow(ctx, `DELETE FROM module_context_attachments
		WHERE account_id = $1 AND id = $2 RETURNING `+contextColumns, acct, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return configapi.ModuleContextAttachment{}, false, nil
	case err != nil:
		return configapi.ModuleContextAttachment{}, false, fmt.Errorf(
			"registry: detach module context attachment %s: %w", id, sql.Unavailable(err))
	}
	return a, true, nil
}

// ContextAttachment reads acct's module context attachment id.
func (s *Store) ContextAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (configapi.ModuleContextAttachment, bool, error) {
	a, err := scanContext(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+contextColumns+`
		FROM module_context_attachments WHERE account_id = $1 AND id = $2`, acct, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return configapi.ModuleContextAttachment{}, false, nil
	case err != nil:
		return configapi.ModuleContextAttachment{}, false, fmt.Errorf(
			"registry: read module context attachment %s: %w", id, sql.Unavailable(err))
	}
	return a, true, nil
}

// ContextAttachments lists the module attachments of acct's contexts, by
// context and then module.
func (s *Store) ContextAttachments(ctx context.Context, acct kernel.AccountID, contexts ...kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return s.contextAttachments(ctx, `SELECT `+contextColumns+` FROM module_context_attachments
		WHERE account_id = $1 AND context_id = ANY($2::uuid[]) ORDER BY context_id, module_id`, acct, contexts)
}

// ContextDeleted deletes every module attachment of acct's context.
func (s *Store) ContextDeleted(ctx context.Context, acct kernel.AccountID, context kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM module_context_attachments
		WHERE account_id = $1 AND context_id = $2`, acct, context); err != nil {
		return fmt.Errorf("registry: detach deleted context %s from modules: %w", context,
			sql.Unavailable(err))
	}
	return nil
}

// InSpaces lists acct's modules in spaces, by ID.
func (s *Store) InSpaces(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]port.Module, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+columns+` FROM modules m
		WHERE m.account_id = $1 AND m.space_id = ANY($2) ORDER BY m.id`, acct, spaces)
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of spaces: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Module, error) { return scan(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of spaces: %w", sql.Unavailable(err))
	}
	return out, nil
}

func (s *Store) contextAttachments(ctx context.Context, q string, args ...any) ([]configapi.ModuleContextAttachment, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("registry: read module context attachments: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (configapi.ModuleContextAttachment, error) {
		return scanContext(row)
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read module context attachments: %w", sql.Unavailable(err))
	}
	return out, nil
}
