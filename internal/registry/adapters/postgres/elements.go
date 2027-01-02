package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// elementValue is a module config element's value, sealed to the
// element's row.
//
// ref: decision 0013
var elementValue = crypt.Column{
	Table: "module_config_elements",
	Name:  "value_sealed",
	Key:   []string{"account_id", "module_id", "name"},
}

// elementColumns are a module config element's columns as scanElement
// reads them.
const elementColumns = `account_id, module_id, name, file_mount, value_sealed, checksum,
	write_only, file_mode, description, created_at`

// pk is the primary key of module's element name, as its seal is bound to.
func pk(acct kernel.AccountID, module kernel.ULID, name string) []string {
	return []string{acct.UUID(), module.UUID(), name}
}

func (s *Store) scanElement(ctx context.Context, row pgx.Row) (configapi.Element, error) {
	var (
		e      configapi.Element
		acct   kernel.AccountID
		module kernel.ULID
		sealed []byte
	)
	err := row.Scan(&acct, &module, &e.Name, &e.FileMount, &sealed, &e.Checksum, &e.WriteOnly,
		&e.FileMode, &e.Description, &e.CreatedAt)
	if err != nil {
		return configapi.Element{}, err //nolint:wrapcheck // callers name the read
	}
	v, err := s.seal.OpenColumn(ctx, elementValue, pk(acct, module, e.Name), sealed)
	if err != nil {
		return configapi.Element{}, fmt.Errorf("registry: open module element %s: %w", e.Name, err)
	}
	e.Value = v
	return e, nil
}

// SetElement writes e as acct's module's element e.Name, keeping the
// value it has when e.Value is nil.
func (s *Store) SetElement(ctx context.Context, acct kernel.AccountID, module kernel.ULID, e configapi.Element) error {
	if e.Value == nil {
		// An INSERT checks NOT NULL before it finds the conflict, so keeping a
		// value is an UPDATE of the row the caller has already read.
		_, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_config_elements SET file_mount = $4,
				checksum = $5, write_only = $6, file_mode = $7, description = $8, created_at = $9,
				updated_at = now()
			WHERE account_id = $1 AND module_id = $2 AND name = $3`,
			acct, module, e.Name, e.FileMount, e.Checksum, e.WriteOnly, e.FileMode, e.Description,
			e.CreatedAt)
		if err != nil {
			return fmt.Errorf("registry: write module element %s: %w", e.Name, sql.Unavailable(err))
		}
		return nil
	}
	sealed, err := s.seal.SealColumn(ctx, elementValue, pk(acct, module, e.Name), e.Value.Reveal())
	if err != nil {
		return fmt.Errorf("registry: seal module element %s: %w", e.Name, err)
	}
	_, err = tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_config_elements (`+elementColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (account_id, module_id, name) DO UPDATE SET file_mount = EXCLUDED.file_mount,
			value_sealed = EXCLUDED.value_sealed, checksum = EXCLUDED.checksum,
			write_only = EXCLUDED.write_only, file_mode = EXCLUDED.file_mode,
			description = EXCLUDED.description, created_at = EXCLUDED.created_at,
			updated_at = now()`,
		acct, module, e.Name, e.FileMount, sealed, e.Checksum, e.WriteOnly, e.FileMode,
		e.Description, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("registry: write module element %s: %w", e.Name, sql.Unavailable(err))
	}
	return nil
}

// DeleteElement deletes acct's module's element name.
func (s *Store) DeleteElement(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM module_config_elements
		WHERE account_id = $1 AND module_id = $2 AND name = $3`, acct, module, name)
	if err != nil {
		return false, fmt.Errorf("registry: delete module element %s: %w", name, sql.Unavailable(err))
	}
	return tag.RowsAffected() > 0, nil
}

// Element reads acct's module's element name, its value opened.
func (s *Store) Element(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string) (configapi.Element, bool, error) {
	e, err := s.scanElement(ctx, tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+elementColumns+`
		FROM module_config_elements WHERE account_id = $1 AND module_id = $2 AND name = $3`,
		acct, module, name))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return configapi.Element{}, false, nil
	case err != nil:
		return configapi.Element{}, false, fmt.Errorf("registry: read module element %s: %w", name,
			sql.Unavailable(err))
	}
	return e, true, nil
}

// Elements reads acct's module's elements, their values opened, by name.
func (s *Store) Elements(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]configapi.Element, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+elementColumns+` FROM module_config_elements
		WHERE account_id = $1 AND module_id = $2 ORDER BY name COLLATE "C"`, acct, module)
	if err != nil {
		return nil, fmt.Errorf("registry: read module elements: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	var out []configapi.Element
	for rows.Next() {
		e, err := s.scanElement(ctx, rows)
		if err != nil {
			return nil, fmt.Errorf("registry: read module elements: %w", sql.Unavailable(err))
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("registry: read module elements: %w", sql.Unavailable(err))
	}
	return out, nil
}

// ModuleContexts lists the context attachments of acct's module, by
// priority, then context.
func (s *Store) ModuleContexts(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return s.contextAttachments(ctx, `SELECT `+contextColumns+` FROM module_context_attachments
		WHERE account_id = $1 AND module_id = $2 ORDER BY priority, context_id`, acct, module)
}
