package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// awsColumns are a module AWS attachment's columns as scanAws reads them.
const awsColumns = `account_id, id, module_id, integration_id, read, write, created_at`

func scanAws(row pgx.Row) (cloudapi.ModuleAwsAttachment, error) {
	var a cloudapi.ModuleAwsAttachment
	err := row.Scan(&a.Account, &a.ID, &a.Module, &a.Integration, &a.Read, &a.Write, &a.CreatedAt)
	return a, err //nolint:wrapcheck // callers name the read
}

// AttachAws writes a; cloudapi.ErrModuleAttached when its integration is
// attached to its module already.
func (s *Store) AttachAws(ctx context.Context, a cloudapi.ModuleAwsAttachment) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_aws_attachments (`+awsColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		a.Account, a.ID, a.Module, a.Integration, a.Read, a.Write, a.CreatedAt)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		return cloudapi.ErrModuleAttached
	} else if err != nil {
		return fmt.Errorf("registry: attach AWS integration %s to module %s: %w", a.Integration, a.Module,
			sql.Unavailable(err))
	}
	return nil
}

// UpdateAws sets the sides of acct's module AWS attachment id.
func (s *Store) UpdateAws(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_aws_attachments SET read = $3, write = $4
		WHERE account_id = $1 AND id = $2`, acct, id, read, write)
	if err != nil {
		return false, fmt.Errorf("registry: update module AWS attachment %s: %w", id, sql.Unavailable(err))
	}
	return tag.RowsAffected() > 0, nil
}

// DetachAws deletes acct's module AWS attachment id and answers it as it
// was.
func (s *Store) DetachAws(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error) {
	a, err := scanAws(tx.Q(ctx, s.db).QueryRow(ctx, `DELETE FROM module_aws_attachments
		WHERE account_id = $1 AND id = $2 RETURNING `+awsColumns, acct, id))
	return found(a, err, "detach module AWS attachment "+id.String())
}

// AwsAttachment reads acct's module AWS attachment id.
func (s *Store) AwsAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error) {
	a, err := scanAws(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+awsColumns+`
		FROM module_aws_attachments WHERE account_id = $1 AND id = $2`, acct, id))
	return found(a, err, "read module AWS attachment "+id.String())
}

// AwsAttachments lists the module attachments of acct's AWS integration,
// oldest first.
func (s *Store) AwsAttachments(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	return s.awsAttachments(ctx, `SELECT `+awsColumns+` FROM module_aws_attachments
		WHERE account_id = $1 AND integration_id = $2 ORDER BY created_at, id`, acct, integration)
}

// ModuleAws lists the AWS attachments of acct's module, oldest first.
func (s *Store) ModuleAws(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	return s.awsAttachments(ctx, `SELECT `+awsColumns+` FROM module_aws_attachments
		WHERE account_id = $1 AND module_id = $2 ORDER BY created_at, id`, acct, module)
}

func (s *Store) awsAttachments(ctx context.Context, q string, args ...any) ([]cloudapi.ModuleAwsAttachment, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("registry: read module AWS attachments: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (cloudapi.ModuleAwsAttachment, error) {
		return scanAws(row)
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read module AWS attachments: %w", sql.Unavailable(err))
	}
	return out, nil
}

// azureColumns are a module Azure attachment's columns as scanAzure reads
// them.
const azureColumns = `account_id, id, module_id, integration_id, read, write, subscription_id, created_at`

func scanAzure(row pgx.Row) (cloudapi.ModuleAzureAttachment, error) {
	var a cloudapi.ModuleAzureAttachment
	err := row.Scan(&a.Account, &a.ID, &a.Module, &a.Integration, &a.Read, &a.Write, &a.SubscriptionID, &a.CreatedAt)
	return a, err //nolint:wrapcheck // callers name the read
}

// AttachAzure writes a; cloudapi.ErrModuleAttached when its integration
// is attached to its module already.
func (s *Store) AttachAzure(ctx context.Context, a cloudapi.ModuleAzureAttachment) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_azure_attachments (`+azureColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		a.Account, a.ID, a.Module, a.Integration, a.Read, a.Write, a.SubscriptionID, a.CreatedAt)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		return cloudapi.ErrModuleAttached
	} else if err != nil {
		return fmt.Errorf("registry: attach Azure integration %s to module %s: %w", a.Integration, a.Module,
			sql.Unavailable(err))
	}
	return nil
}

// UpdateAzure sets the sides and the subscription of acct's module Azure
// attachment id.
func (s *Store) UpdateAzure(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool, sub *string) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_azure_attachments
		SET read = $3, write = $4, subscription_id = $5 WHERE account_id = $1 AND id = $2`,
		acct, id, read, write, sub)
	if err != nil {
		return false, fmt.Errorf("registry: update module Azure attachment %s: %w", id, sql.Unavailable(err))
	}
	return tag.RowsAffected() > 0, nil
}

// DetachAzure deletes acct's module Azure attachment id and answers it as
// it was.
func (s *Store) DetachAzure(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error) {
	a, err := scanAzure(tx.Q(ctx, s.db).QueryRow(ctx, `DELETE FROM module_azure_attachments
		WHERE account_id = $1 AND id = $2 RETURNING `+azureColumns, acct, id))
	return found(a, err, "detach module Azure attachment "+id.String())
}

// AzureAttachment reads acct's module Azure attachment id.
func (s *Store) AzureAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error) {
	a, err := scanAzure(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+azureColumns+`
		FROM module_azure_attachments WHERE account_id = $1 AND id = $2`, acct, id))
	return found(a, err, "read module Azure attachment "+id.String())
}

// AzureAttachments lists the module attachments of acct's Azure
// integration, oldest first.
func (s *Store) AzureAttachments(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	return s.azureAttachments(ctx, `SELECT `+azureColumns+` FROM module_azure_attachments
		WHERE account_id = $1 AND integration_id = $2 ORDER BY created_at, id`, acct, integration)
}

// ModuleAzure lists the Azure attachments of acct's module, oldest first.
func (s *Store) ModuleAzure(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	return s.azureAttachments(ctx, `SELECT `+azureColumns+` FROM module_azure_attachments
		WHERE account_id = $1 AND module_id = $2 ORDER BY created_at, id`, acct, module)
}

func (s *Store) azureAttachments(ctx context.Context, q string, args ...any) ([]cloudapi.ModuleAzureAttachment, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("registry: read module Azure attachments: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (cloudapi.ModuleAzureAttachment, error) {
		return scanAzure(row)
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read module Azure attachments: %w", sql.Unavailable(err))
	}
	return out, nil
}

// IntegrationDeleted deletes the module attachments of acct's AWS
// integration, or its Azure one when azure is set.
func (s *Store) IntegrationDeleted(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, azure bool) error {
	q := `DELETE FROM module_aws_attachments WHERE account_id = $1 AND integration_id = $2`
	if azure {
		q = `DELETE FROM module_azure_attachments WHERE account_id = $1 AND integration_id = $2`
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, q, acct, integration); err != nil {
		return fmt.Errorf("registry: detach deleted integration %s from its modules: %w", integration, sql.Unavailable(err))
	}
	return nil
}

// CloudAttached lists acct's module AWS attachments, or its Azure ones
// when azure is set, as module and integration, by module.
func (s *Store) CloudAttached(ctx context.Context, acct kernel.AccountID, azure bool) ([]port.Pair, error) {
	q := `SELECT module_id, integration_id FROM module_aws_attachments
		WHERE account_id = $1 ORDER BY module_id, integration_id`
	if azure {
		q = `SELECT module_id, integration_id FROM module_azure_attachments
		WHERE account_id = $1 ORDER BY module_id, integration_id`
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, acct)
	if err != nil {
		return nil, fmt.Errorf("registry: read cloud attachments: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Pair, error) {
		var p port.Pair
		err := row.Scan(&p.Module, &p.Entity)
		return p, err //nolint:wrapcheck // the collection names the read
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read cloud attachments: %w", sql.Unavailable(err))
	}
	return out, nil
}

// found is a single row's read as a value, whether a row was there, and
// the failure of what names, when it failed.
func found[T any](v T, err error, what string) (T, bool, error) {
	var zero T
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return zero, false, nil
	case err != nil:
		return zero, false, fmt.Errorf("registry: %s: %w", what, sql.Unavailable(err))
	}
	return v, true, nil
}
