package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// AzureStore keeps Azure integrations and their attachments in
// PostgreSQL, sealing their client secrets to their rows. Every method
// joins the transaction ctx carries.
type AzureStore struct {
	db   DB
	seal Sealer
}

// NewAzure returns the Azure store on db, sealing secrets under seal.
func NewAzure(db DB, seal Sealer) *AzureStore { return &AzureStore{db: db, seal: seal} }

// Sealer seals and opens a column's values; crypt.Keyring is one.
type Sealer interface {
	SealColumn(ctx context.Context, c crypt.Column, pk []string, plaintext []byte) ([]byte, error)
	OpenColumn(ctx context.Context, c crypt.Column, pk []string, sealed []byte) (crypt.Value, error)
}

// The sealed columns of an Azure integration's client secrets, each
// sealed to the integration's row.
//
// ref: decision 0013 § "Sealed columns"
var (
	clientSecret = crypt.Column{
		Table: "azure_integrations", Name: "client_secret_sealed", Key: []string{"account_id", "id"},
	}
	previousSecret = crypt.Column{
		Table: "azure_integrations", Name: "previous_client_secret_sealed", Key: []string{"account_id", "id"},
	}
)

// SealedColumns are the cloud stream's sealed columns.
func SealedColumns() []crypt.Column { return []crypt.Column{clientSecret, previousSecret} }

// key is the primary key of acct's integration id as its sealed columns'
// associated data names it.
func key(acct kernel.AccountID, id kernel.ULID) []string { return []string{acct.UUID(), id.UUID()} }

var _ integration.AzureStore = (*AzureStore)(nil)

// azureColumns are an Azure integration's columns as scanAzure reads
// them.
const azureColumns = `account_id, id, space_id, name, tenant_id, application_id, object_id,
	display_name, service_principal_object_id, default_subscription_id, labels, autoattach_enabled,
	admin_consent_provided, consent_actor, consent_at, created_at, updated_at, version,
	credential_type, coalesce(client_secret_key_id, ''), client_secret_created_at,
	coalesce(previous_client_secret_key_id, ''), previous_client_secret_replaced_at,
	rotation_failing_since`

func scanAzure(row pgx.Row) (integration.AzureIntegration, error) {
	var i integration.AzureIntegration
	err := row.Scan(&i.Account, &i.ID, &i.Space, &i.Name, &i.TenantID, &i.ApplicationID,
		&i.ObjectID, &i.DisplayName, &i.ServicePrincipal, &i.DefaultSubscription, &i.Labels,
		&i.Autoattach, &i.ConsentProvided, &i.ConsentActor, &i.ConsentAt, &i.CreatedAt,
		&i.UpdatedAt, &i.Version, &i.Credential, &i.SecretKeyID, &i.SecretAt, &i.PreviousKeyID,
		&i.PreviousReplacedAt, &i.RotationFailing)
	return i, err //nolint:wrapcheck // callers name the read
}

// The Azure constraints whose violation is a refusal rather than a
// failure.
const (
	azureUniqueName       = "azure_integrations_name"
	azureUniqueAttachment = "azure_integration_attachments_pair"
	azureUniqueRead       = "azure_integration_attachments_read"
	azureUniqueWrite      = "azure_integration_attachments_write"
)

// azureWritten answers a write of i's error: a *integration.NameTaken for its
// name.
func azureWritten(err error, i integration.AzureIntegration) error {
	switch {
	case violated(err) == azureUniqueName:
		return &integration.NameTaken{Kind: "Azure integration", Name: i.Name}
	case err != nil:
		return fmt.Errorf("cloud: write Azure integration %s: %w", i.ID, sql.Unavailable(err))
	}
	return nil
}

// Create writes a new integration with secret as its current client
// secret, sealed to its row, none when secret is nil.
func (s *AzureStore) Create(ctx context.Context, i integration.AzureIntegration, secret *integration.ClientSecret) error {
	sealed, keyID, at, err := s.sealed(ctx, clientSecret, i, secret)
	if err != nil {
		return err
	}
	_, err = tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO azure_integrations (account_id, id, space_id,
			name, tenant_id, application_id, object_id, display_name, service_principal_object_id,
			default_subscription_id, labels, autoattach_enabled, admin_consent_provided, consent_actor,
			consent_at, created_at, updated_at, version, credential_type, client_secret_sealed,
			client_secret_key_id, client_secret_created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19,
			$20, $21, $22)`,
		i.Account, i.ID, i.Space, i.Name, i.TenantID, i.ApplicationID, i.ObjectID, i.DisplayName,
		i.ServicePrincipal, i.DefaultSubscription, i.Labels, i.Autoattach, i.ConsentProvided,
		i.ConsentActor, i.ConsentAt, i.CreatedAt, i.UpdatedAt, i.Version, i.Credential, sealed, keyID, at)
	return azureWritten(err, i)
}

// sealed is secret sealed into column c of i's row, with its key ID and
// time; all three nil without a secret.
func (s *AzureStore) sealed(ctx context.Context, c crypt.Column, i integration.AzureIntegration, secret *integration.ClientSecret) ([]byte, *string, *time.Time, error) {
	if secret == nil {
		return nil, nil, nil, nil
	}
	b, err := s.seal.SealColumn(ctx, c, key(i.Account, i.ID), []byte(secret.Value))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("cloud: seal Azure integration %s's client secret: %w", i.ID, err)
	}
	return b, &secret.KeyID, &secret.At, nil
}

// SetCredential sets the integration's credential type and its current
// client secret, none when secret is nil, and clears its previous secret
// and its failing maintenance.
func (s *AzureStore) SetCredential(ctx context.Context, i integration.AzureIntegration, secret *integration.ClientSecret) error {
	sealed, keyID, at, err := s.sealed(ctx, clientSecret, i, secret)
	if err != nil {
		return err
	}
	return s.update(ctx, i.Account, i.ID, `credential_type = $3, client_secret_sealed = $4,
		client_secret_key_id = $5, client_secret_created_at = $6, previous_client_secret_sealed = NULL,
		previous_client_secret_key_id = NULL, previous_client_secret_replaced_at = NULL,
		rotation_failing_since = NULL`, i.Credential, sealed, keyID, at)
}

// update sets the columns set names of acct's integration id, with args
// after the key's two.
func (s *AzureStore) update(ctx context.Context, acct kernel.AccountID, id kernel.ULID, set string, args ...any) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE azure_integrations SET `+set+`
		WHERE account_id = $1 AND id = $2`, append([]any{acct, id}, args...)...)
	if err != nil {
		return fmt.Errorf("cloud: write Azure integration %s: %w", id, sql.Unavailable(err))
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: Azure integration %s", integration.ErrNotFound, id)
	}
	return nil
}

// Secret opens acct's integration id's current client secret.
func (s *AzureStore) Secret(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (integration.Secret, error) {
	var sealed []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT client_secret_sealed FROM azure_integrations
		WHERE account_id = $1 AND id = $2`, acct, id).Scan(&sealed)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && sealed == nil):
		return "", fmt.Errorf("%w: Azure integration %s's client secret", integration.ErrNotFound, id)
	case err != nil:
		return "", fmt.Errorf("cloud: read Azure integration %s's client secret: %w", id, sql.Unavailable(err))
	}
	v, err := s.seal.OpenColumn(ctx, clientSecret, key(acct, id), sealed)
	if err != nil {
		return "", fmt.Errorf("cloud: open Azure integration %s's client secret: %w", id, err)
	}
	return integration.Secret(v.Reveal()), nil
}

// Rotate makes next the integration's current client secret and its
// current one, opened and resealed into the previous column, since a
// column's name is part of the associated data, its previous one,
// replaced at next.At.
func (s *AzureStore) Rotate(ctx context.Context, i integration.AzureIntegration, next integration.ClientSecret) error {
	var current []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT client_secret_sealed FROM azure_integrations
		WHERE account_id = $1 AND id = $2`, i.Account, i.ID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: Azure integration %s", integration.ErrNotFound, i.ID)
	} else if err != nil {
		return fmt.Errorf("cloud: read Azure integration %s's client secret: %w", i.ID, sql.Unavailable(err))
	}
	var previous []byte
	var previousKey *string
	var replaced *time.Time
	if current != nil {
		plain, err := s.seal.OpenColumn(ctx, clientSecret, key(i.Account, i.ID), current)
		if err != nil {
			return fmt.Errorf("cloud: open Azure integration %s's client secret: %w", i.ID, err)
		}
		if previous, err = s.seal.SealColumn(ctx, previousSecret, key(i.Account, i.ID), plain.Reveal()); err != nil {
			return fmt.Errorf("cloud: seal Azure integration %s's previous client secret: %w", i.ID, err)
		}
		previousKey, replaced = &i.SecretKeyID, &next.At
	}
	sealed, keyID, at, err := s.sealed(ctx, clientSecret, i, &next)
	if err != nil {
		return err
	}
	return s.update(ctx, i.Account, i.ID, `client_secret_sealed = $3, client_secret_key_id = $4,
		client_secret_created_at = $5, previous_client_secret_sealed = $6,
		previous_client_secret_key_id = $7, previous_client_secret_replaced_at = $8`,
		sealed, keyID, at, previous, previousKey, replaced)
}

// ForgetPrevious drops acct's integration id's previous client secret.
func (s *AzureStore) ForgetPrevious(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	return s.update(ctx, acct, id, `previous_client_secret_sealed = NULL,
		previous_client_secret_key_id = NULL, previous_client_secret_replaced_at = NULL`)
}

// SetRotationFailing records since as the start of acct's integration
// id's failing maintenance, or clears it when nil.
func (s *AzureStore) SetRotationFailing(ctx context.Context, acct kernel.AccountID, id kernel.ULID, since *time.Time) error {
	return s.update(ctx, acct, id, `rotation_failing_since = $3`, since)
}

// SetServicePrincipal records objectID as acct's integration id's service
// principal, unless one is recorded already.
func (s *AzureStore) SetServicePrincipal(ctx context.Context, acct kernel.AccountID, id kernel.ULID, objectID string) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE azure_integrations
		SET service_principal_object_id = $3
		WHERE account_id = $1 AND id = $2 AND service_principal_object_id IS NULL`, acct, id, objectID)
	if err != nil {
		return fmt.Errorf("cloud: write Azure integration %s's service principal: %w", id, sql.Unavailable(err))
	}
	return nil
}

// Maintainable reads up to n integrations of every account after after,
// by key: the federated credential and worker identity ones, and the
// client secret ones whose secret is missing or was stored at or before
// rotate, or whose previous one was replaced at or before remove.
func (s *AzureStore) Maintainable(ctx context.Context, rotate, remove time.Time, after integration.AzureKey, n int) ([]integration.AzureIntegration, error) {
	return s.many(ctx, `SELECT `+azureColumns+` FROM azure_integrations
		WHERE (account_id, id) > ($1, $2) AND (credential_type <> 'CLIENT_SECRET'
			OR client_secret_created_at IS NULL OR client_secret_created_at <= $3
			OR previous_client_secret_replaced_at <= $4)
		ORDER BY account_id, id LIMIT $5`, after.Account.UUID(), after.ID.UUID(), rotate, remove, n)
}

// Write replaces the integration's fields but its tenant and its
// application, and sets its version.
func (s *AzureStore) Write(ctx context.Context, i integration.AzureIntegration) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE azure_integrations SET space_id = $3, name = $4,
			service_principal_object_id = $5, default_subscription_id = $6, labels = $7,
			autoattach_enabled = $8, admin_consent_provided = $9, consent_actor = $10,
			consent_at = $11, updated_at = $12, version = $13
		WHERE account_id = $1 AND id = $2`,
		i.Account, i.ID, i.Space, i.Name, i.ServicePrincipal, i.DefaultSubscription, i.Labels,
		i.Autoattach, i.ConsentProvided, i.ConsentActor, i.ConsentAt, i.UpdatedAt, i.Version)
	if err := azureWritten(err, i); err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: Azure integration %s", integration.ErrNotFound, i.ID)
	}
	return nil
}

// Get reads acct's integration id.
func (s *AzureStore) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock integration.Lock) (integration.AzureIntegration, error) {
	return s.one(ctx, `SELECT `+azureColumns+` FROM azure_integrations
		WHERE account_id = $1 AND id = $2`+locks[lock], id.String(), acct, id)
}

// ByName reads acct's integration name.
func (s *AzureStore) ByName(ctx context.Context, acct kernel.AccountID, name string) (integration.AzureIntegration, error) {
	return s.one(ctx, `SELECT `+azureColumns+` FROM azure_integrations
		WHERE account_id = $1 AND name = $2`, name, acct, name)
}

func (s *AzureStore) one(ctx context.Context, q, what string, args ...any) (integration.AzureIntegration, error) {
	i, err := scanAzure(tx.Q(ctx, s.db).QueryRow(ctx, q, args...))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return integration.AzureIntegration{}, fmt.Errorf("%w: Azure integration %s", integration.ErrNotFound, what)
	case err != nil:
		return integration.AzureIntegration{}, fmt.Errorf("cloud: read Azure integration %s: %w", what,
			sql.Unavailable(err))
	}
	return i, nil
}

func (s *AzureStore) many(ctx context.Context, q string, args ...any) ([]integration.AzureIntegration, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("cloud: read Azure integrations: %w", sql.Unavailable(err))
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (integration.AzureIntegration, error) {
		return scanAzure(row)
	})
	if err != nil {
		return nil, fmt.Errorf("cloud: read Azure integrations: %w", sql.Unavailable(err))
	}
	return all, nil
}

// ByIDs reads those of acct's integrations ids that it has, keyed by ID.
func (s *AzureStore) ByIDs(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]integration.AzureIntegration, error) {
	all, err := s.many(ctx, `SELECT `+azureColumns+` FROM azure_integrations
		WHERE account_id = $1 AND id = ANY($2)`, acct, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[kernel.ULID]integration.AzureIntegration, len(all))
	for _, i := range all {
		out[i.ID] = i
	}
	return out, nil
}

// List reads a page of acct's integrations in spaces, by name in byte
// order, which the names' unique key keeps total.
func (s *AzureStore) List(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID, page integration.Page) ([]integration.AzureIntegration, bool, error) {
	all, err := s.many(ctx, `SELECT `+azureColumns+` FROM azure_integrations
		WHERE account_id = $1 AND space_id = ANY($2) AND name COLLATE "C" > $3
		ORDER BY name COLLATE "C" LIMIT $4`, acct, spaces, page.After, page.Limit+1)
	if err != nil {
		return nil, false, err
	}
	if len(all) > page.Limit {
		return all[:page.Limit], true, nil
	}
	return all, false, nil
}

// Labelled reads acct's integrations in spaces with auto-attachment
// enabled and a default subscription that carry any of labels, through
// the labels' GIN index.
func (s *AzureStore) Labelled(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID, labels []string) ([]integration.AzureIntegration, error) {
	return s.many(ctx, `SELECT `+azureColumns+` FROM azure_integrations
		WHERE account_id = $1 AND space_id = ANY($2) AND autoattach_enabled
			AND default_subscription_id IS NOT NULL AND labels && $3::text[]
		ORDER BY name COLLATE "C"`, acct, spaces, labels)
}

// InSpace reports whether an integration of acct lives in space.
func (s *AzureStore) InSpace(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error) {
	var in bool
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM azure_integrations
		WHERE account_id = $1 AND space_id = $2)`, acct, space).Scan(&in)
	if err != nil {
		return false, fmt.Errorf("cloud: read the Azure integrations of space %s: %w", space,
			sql.Unavailable(err))
	}
	return in, nil
}

// Count is how many integrations acct has.
func (s *AzureStore) Count(ctx context.Context, acct kernel.AccountID) (int, error) {
	return count(ctx, s.db, `SELECT count(*) FROM azure_integrations WHERE account_id = $1`, acct)
}

// count answers the count q reads of acct.
func count(ctx context.Context, db DB, q string, acct kernel.AccountID) (int, error) {
	var n int
	if err := tx.Q(ctx, db).QueryRow(ctx, q, acct).Scan(&n); err != nil {
		return 0, fmt.Errorf("cloud: count account %s's integrations: %w", acct, sql.Unavailable(err))
	}
	return n, nil
}

// Oldest reads up to n of acct's integrations, oldest first.
func (s *AzureStore) Oldest(ctx context.Context, acct kernel.AccountID, n int) ([]integration.AzureIntegration, error) {
	return s.many(ctx, `SELECT `+azureColumns+` FROM azure_integrations
		WHERE account_id = $1 ORDER BY created_at, id LIMIT $2`, acct, n)
}

// Delete deletes acct's integration id; its attachments cascade.
func (s *AzureStore) Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx,
		`DELETE FROM azure_integrations WHERE account_id = $1 AND id = $2`, acct, id)
	if err != nil {
		return fmt.Errorf("cloud: delete Azure integration %s: %w", id, sql.Unavailable(err))
	}
	return health.Delete(ctx, s.db, acct, internalerror.AzureIntegration, id) //nolint:wrapcheck // names the write
}

// azureAttachmentColumns are an Azure attachment's columns as
// scanAzureAttachment reads them.
const azureAttachmentColumns = `account_id, id, integration_id, stack_id, read, write,
	subscription_id, created_at`

func scanAzureAttachment(row pgx.Row) (integration.Attachment, error) {
	var a integration.Attachment
	err := row.Scan(&a.Account, &a.ID, &a.Integration, &a.Stack, &a.Read, &a.Write,
		&a.Subscription, &a.CreatedAt)
	return a, err //nolint:wrapcheck // callers name the read
}

// azureConflict answers a write of an attachment of stack's error: a
// *integration.Conflict for each unique key it breaks.
func azureConflict(err error, stack kernel.ULID) error {
	switch violated(err) {
	case "":
	case azureUniqueRead:
		return &integration.Conflict{Detail: "the stack has a read Azure attachment already; " +
			"a stack has one read and one write Azure attachment"}
	case azureUniqueWrite:
		return &integration.Conflict{Detail: "the stack has a write Azure attachment already; " +
			"a stack has one read and one write Azure attachment"}
	case azureUniqueAttachment:
		return &integration.Conflict{Detail: "the Azure integration is attached to the stack already"}
	}
	if err != nil {
		return fmt.Errorf("cloud: attach an Azure integration to stack %s: %w", stack, sql.Unavailable(err))
	}
	return nil
}

// Attach writes a.
func (s *AzureStore) Attach(ctx context.Context, a integration.Attachment) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO azure_integration_attachments (`+
		azureAttachmentColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		a.Account, a.ID, a.Integration, a.Stack, a.Read, a.Write, a.Subscription, a.CreatedAt)
	return azureConflict(err, a.Stack)
}

// SetAttachment sets the sides and the subscription of acct's attachment
// id.
func (s *AzureStore) SetAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool, subscription *string) error {
	var stack kernel.ULID
	err := tx.Q(ctx, s.db).QueryRow(ctx, `UPDATE azure_integration_attachments
		SET read = $3, write = $4, subscription_id = $5 WHERE account_id = $1 AND id = $2
		RETURNING stack_id`, acct, id, read, write, subscription).Scan(&stack)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: attachment %s", integration.ErrNotFound, id)
	}
	return azureConflict(err, stack)
}

// Attachment reads acct's attachment id.
func (s *AzureStore) Attachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (integration.Attachment, error) {
	a, err := scanAzureAttachment(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+azureAttachmentColumns+`
		FROM azure_integration_attachments WHERE account_id = $1 AND id = $2`, acct, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return integration.Attachment{}, fmt.Errorf("%w: attachment %s", integration.ErrNotFound, id)
	case err != nil:
		return integration.Attachment{}, fmt.Errorf("cloud: read Azure attachment %s: %w", id,
			sql.Unavailable(err))
	}
	return a, nil
}

// Detach deletes acct's attachment id.
func (s *AzureStore) Detach(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx,
		`DELETE FROM azure_integration_attachments WHERE account_id = $1 AND id = $2`, acct, id)
	if err != nil {
		return fmt.Errorf("cloud: detach Azure attachment %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// Attachments reads the attachments of integrations, or of stacks when
// byStack is set, keyed by that ID, oldest first.
func (s *AzureStore) Attachments(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID, byStack bool) (map[kernel.ULID][]integration.Attachment, error) {
	key := "integration_id"
	if byStack {
		key = "stack_id"
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+azureAttachmentColumns+`
		FROM azure_integration_attachments WHERE account_id = $1 AND `+key+` = ANY($2)
		ORDER BY created_at, id`, acct, ids)
	if err != nil {
		return nil, fmt.Errorf("cloud: read Azure attachments: %w", sql.Unavailable(err))
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (integration.Attachment, error) {
		return scanAzureAttachment(row)
	})
	if err != nil {
		return nil, fmt.Errorf("cloud: read Azure attachments: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID][]integration.Attachment{}
	for _, a := range all {
		k := a.Integration
		if byStack {
			k = a.Stack
		}
		out[k] = append(out[k], a)
	}
	return out, nil
}

// AttachedStacks lists the stacks an attachment of acct names.
func (s *AzureStore) AttachedStacks(ctx context.Context, acct kernel.AccountID) ([]kernel.ULID, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT DISTINCT stack_id
		FROM azure_integration_attachments WHERE account_id = $1`, acct)
	if err != nil {
		return nil, fmt.Errorf("cloud: read Azure attached stacks: %w", sql.Unavailable(err))
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[kernel.ULID])
	if err != nil {
		return nil, fmt.Errorf("cloud: read Azure attached stacks: %w", sql.Unavailable(err))
	}
	return ids, nil
}

// DeleteStack deletes stack's attachments.
func (s *AzureStore) DeleteStack(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx,
		`DELETE FROM azure_integration_attachments WHERE account_id = $1 AND stack_id = $2`, acct, stack)
	if err != nil {
		return fmt.Errorf("cloud: delete stack %s's Azure attachments: %w", stack, sql.Unavailable(err))
	}
	return nil
}
