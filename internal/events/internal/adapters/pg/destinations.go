package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/destinations"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// ref: decision 0013
var destinationHeaders = crypt.Column{Table: "audit_trail_destinations", Name: "headers_sealed", Key: []string{"account_id", "id"}}

const destinationColumns = `account_id, id, endpoint, header_names, batch_size, coalesce(pause_reason, ''),
pause_error_status, pause_error_message, pause_error_at, rejections, created_at, state_changed_at, last_delivered_at, version, headers_sealed`

func scanDestination(row pgx.Row) (d destinations.Destination, sealed []byte, err error) {
	var status *int
	var message *string
	var at *time.Time
	if err := row.Scan(&d.Account, &d.ID, &d.Endpoint, &d.HeaderNames, &d.BatchSize, &d.Paused,
		&status, &message, &at, &d.Rejections, &d.CreatedAt, &d.StateChangedAt, &d.DeliveredAt, &d.Version, &sealed); err != nil {
		return d, nil, err //nolint:wrapcheck // the caller names the read
	}
	if message != nil {
		d.PauseError = &destinations.Failure{Message: *message, At: *at}
		if status != nil {
			d.PauseError.Status = *status
		}
	}
	return d, sealed, nil
}

// Destinations reads account's audit trail destinations, oldest first.
func (s *Store) Destinations(ctx context.Context, account kernel.AccountID) ([]destinations.Destination, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+destinationColumns+` FROM audit_trail_destinations WHERE account_id = $1 ORDER BY created_at, id`, account)
	if err != nil {
		return nil, fmt.Errorf("list the audit trail destinations: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (destinations.Destination, error) {
		d, _, err := scanDestination(row)
		return d, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the audit trail destinations: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Destination reads one with the values of its headers.
func (s *Store) Destination(ctx context.Context, account kernel.AccountID, id kernel.ULID, lock webhooks.Lock) (destinations.Destination, error) {
	query := `SELECT ` + destinationColumns + ` FROM audit_trail_destinations WHERE account_id = $1 AND id = $2`
	if lock == webhooks.Update {
		if !tx.In(ctx) {
			return destinations.Destination{}, queue.ErrNoTransaction
		}
		query += ` FOR UPDATE`
	}
	d, sealed, err := scanDestination(tx.Q(ctx, s.db).QueryRow(ctx, query, account, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return destinations.Destination{}, destinations.ErrNotFound
	}
	if err != nil {
		return destinations.Destination{}, fmt.Errorf("read an audit trail destination: %w", sql.Unavailable(err))
	}
	if sealed == nil {
		return d, nil
	}
	opened, err := s.seal.OpenColumn(ctx, destinationHeaders, []string{account.UUID(), id.UUID()}, sealed)
	if err != nil {
		return destinations.Destination{}, fmt.Errorf("open an audit trail destination's headers: %w", err)
	}
	var values map[string][]byte
	if err := json.Unmarshal(opened.Reveal(), &values); err != nil {
		return destinations.Destination{}, fmt.Errorf("read an audit trail destination's headers: %w", err)
	}
	for _, name := range d.HeaderNames {
		d.Headers = append(d.Headers, webhooks.Header{Name: name, Value: crypt.NewValue(values[name])})
	}
	return d, nil
}

func (s *Store) sealHeaders(ctx context.Context, d destinations.Destination) ([]byte, error) {
	if len(d.Headers) == 0 {
		return nil, nil
	}
	values := make(map[string][]byte, len(d.Headers))
	for _, h := range d.Headers {
		values[h.Name] = h.Value.Reveal()
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode an audit trail destination's headers: %w", err)
	}
	sealed, err := s.seal.SealColumn(ctx, destinationHeaders, []string{d.Account.UUID(), d.ID.UUID()}, raw)
	if err != nil {
		return nil, fmt.Errorf("seal an audit trail destination's headers: %w", err)
	}
	return sealed, nil
}

// CreateDestination inserts d.
func (s *Store) CreateDestination(ctx context.Context, d destinations.Destination) error {
	sealed, err := s.sealHeaders(ctx, d)
	if err != nil {
		return err
	}
	return s.write(ctx, "create an audit trail destination", `INSERT INTO audit_trail_destinations
(account_id, id, endpoint, header_names, headers_sealed, batch_size, created_at, state_changed_at, version) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		d.Account, d.ID, d.Endpoint, d.HeaderNames, sealed, d.BatchSize, d.CreatedAt, d.StateChangedAt, d.Version)
}

// WriteDestination updates d's settings and state.
func (s *Store) WriteDestination(ctx context.Context, d destinations.Destination) error {
	sealed, err := s.sealHeaders(ctx, d)
	if err != nil {
		return err
	}
	var status *int
	var message *string
	var at *time.Time
	if e := d.PauseError; e != nil {
		message, at = &e.Message, &e.At
		if e.Status != 0 {
			status = &e.Status
		}
	}
	return s.write(ctx, "write an audit trail destination", `UPDATE audit_trail_destinations SET endpoint = $3, header_names = $4, headers_sealed = $5,
batch_size = $6, pause_reason = nullif($7, ''), pause_error_status = $8, pause_error_message = $9, pause_error_at = $10, rejections = $11,
state_changed_at = $12, version = $13 WHERE account_id = $1 AND id = $2`,
		d.Account, d.ID, d.Endpoint, d.HeaderNames, sealed, d.BatchSize, string(d.Paused), status, message, at, d.Rejections, d.StateChangedAt, d.Version)
}

// DeleteDestination deletes the destination id and its cursor.
func (s *Store) DeleteDestination(ctx context.Context, account kernel.AccountID, id kernel.ULID) error {
	if err := s.write(ctx, "end an audit trail's cursor", `DELETE FROM audit_ship_cursors WHERE account_id = $1 AND receiver_id = $2`, account, id); err != nil {
		return err
	}
	return s.write(ctx, "delete an audit trail destination", `DELETE FROM audit_trail_destinations WHERE account_id = $1 AND id = $2`, account, id)
}

// Delivered records the last delivery the destination id accepted.
func (s *Store) Delivered(ctx context.Context, account kernel.AccountID, id kernel.ULID, at time.Time) error {
	return s.write(ctx, "record a delivery to an audit trail destination",
		`UPDATE audit_trail_destinations SET last_delivered_at = $3, rejections = 0 WHERE account_id = $1 AND id = $2`, account, id, at)
}

var _ destinations.Store = (*Store)(nil)
