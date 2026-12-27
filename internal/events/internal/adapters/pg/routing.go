package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Route inserts event's row. Its primary key makes a second worker wait
// for the first one's transaction and then find the event routed.
func (s *Store) Route(ctx context.Context, event outbox.Event, at time.Time) (bool, error) {
	if !tx.In(ctx) {
		return false, queue.ErrNoTransaction
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO routed_events (account_id, event_id, created_at)
VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, event.Account, event.ID, at)
	if err != nil {
		return false, fmt.Errorf("record a routed event: %w", sql.Unavailable(err))
	}
	return tag.RowsAffected() != 0, nil
}

// kept is the sealed column's document.
type kept struct {
	Event outbox.Event    `json:"event"`
	Input json.RawMessage `json:"input"`
	Rules []keptRule      `json:"rules"`
}

type keptRule struct {
	Sink      string          `json:"sink"`
	Target    string          `json:"target"`
	RuleIndex int             `json:"index"`
	Rule      json.RawMessage `json:"rule"`
}

// Keep seals o and the deliveries' rules on o's routed event.
func (s *Store) Keep(ctx context.Context, o port.Occurrence, deliveries []port.Delivery) error {
	doc := kept{Event: o.Event, Input: o.Input}
	for _, d := range deliveries {
		if d.Rule != nil {
			doc.Rules = append(doc.Rules, keptRule{Sink: d.Sink, Target: d.Target, RuleIndex: d.RuleIndex, Rule: d.Rule})
		}
	}
	plain, err := json.Marshal(doc) //nolint:musttag // only Message reads it back
	if err != nil {
		return fmt.Errorf("encode a routed event: %w", err)
	}
	sealed, err := s.seal.SealColumn(ctx, occurrence, []string{o.Event.Account.UUID(), o.Event.ID.UUID()}, plain)
	if err != nil {
		return fmt.Errorf("seal a routed event: %w", err)
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE routed_events SET occurrence_sealed = $3
WHERE account_id = $1 AND event_id = $2`, o.Event.Account, o.Event.ID, sealed); err != nil {
		return fmt.Errorf("keep a routed event: %w", sql.Unavailable(err))
	}
	return nil
}

// Message reads and opens the delivery key names. A policy's delivery
// carries the policy's rule.
func (s *Store) Message(ctx context.Context, key port.Key) (port.Message, bool, error) {
	out := port.Message{Delivery: port.Delivery{Key: key}}
	var state string
	var policy *kernel.ULID
	var sealed []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT d.state, coalesce(d.reason, ''), d.policy_id, d.created_at, e.occurrence_sealed
FROM event_deliveries d JOIN routed_events e USING (account_id, event_id)
WHERE d.account_id = $1 AND d.event_id = $2 AND d.sink = $3 AND d.target_key = $4 AND d.rule_index = $5
	AND e.occurrence_sealed IS NOT NULL`,
		key.Account, key.EventID, key.Sink, key.Target, key.RuleIndex).Scan(&state, &out.Reason, &policy, &out.CreatedAt, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return port.Message{}, false, nil
	}
	if err != nil {
		return port.Message{}, false, fmt.Errorf("read a delivery: %w", sql.Unavailable(err))
	}
	out.State = port.State(state)
	if policy != nil {
		out.Policy = *policy
	}
	plain, err := s.seal.OpenColumn(ctx, occurrence, []string{key.Account.UUID(), key.EventID.UUID()}, sealed)
	if err != nil {
		return port.Message{}, false, fmt.Errorf("open a routed event: %w", err)
	}
	var doc kept
	if err := json.Unmarshal(plain.Reveal(), &doc); err != nil { //nolint:musttag // as Keep wrote it
		return port.Message{}, false, fmt.Errorf("decode a routed event: %w", err)
	}
	out.Event, out.Input = doc.Event, doc.Input
	for _, r := range doc.Rules {
		if r.Sink == key.Sink && r.Target == key.Target && r.RuleIndex == key.RuleIndex {
			out.Rule = r.Rule
		}
	}
	return out, true, nil
}

// Settle ends an enqueued delivery. Of two workers that settle it at once,
// the second waits for the first and changes nothing.
func (s *Store) Settle(ctx context.Context, key port.Key, state port.State, reason string, at time.Time) (bool, error) {
	if !tx.In(ctx) {
		return false, queue.ErrNoTransaction
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE event_deliveries SET state = $6, reason = nullif($7, ''), settled_at = $8
WHERE account_id = $1 AND event_id = $2 AND sink = $3 AND target_key = $4 AND rule_index = $5 AND state = 'enqueued'`,
		key.Account, key.EventID, key.Sink, key.Target, key.RuleIndex, string(state), reason, at)
	if err != nil {
		return false, fmt.Errorf("settle a delivery: %w", sql.Unavailable(err))
	}
	return tag.RowsAffected() != 0, nil
}

var _ port.Occurrences = (*Store)(nil)

// Hold inserts account's row if it has none, so that two workers that
// assess an account for the first time wait for each other as well.
func (s *Store) Hold(ctx context.Context, account kernel.AccountID) (port.Assessment, error) {
	if !tx.In(ctx) {
		return port.Assessment{}, queue.ErrNoTransaction
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO worker_usage_assessments (account_id) VALUES ($1)
ON CONFLICT DO NOTHING`, account); err != nil {
		return port.Assessment{}, fmt.Errorf("hold a worker usage assessment: %w", sql.Unavailable(err))
	}
	var out port.Assessment
	var day *time.Time
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT assessed_on, concurrency, over FROM worker_usage_assessments
WHERE account_id = $1 FOR UPDATE`, account).Scan(&day, &out.Concurrency, &out.Over); err != nil {
		return port.Assessment{}, fmt.Errorf("read a worker usage assessment: %w", sql.Unavailable(err))
	}
	if day != nil {
		out.Day = *day
	}
	return out, nil
}

// Save replaces account's assessment.
func (s *Store) Save(ctx context.Context, account kernel.AccountID, a port.Assessment) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE worker_usage_assessments SET assessed_on = $2, concurrency = $3, over = $4
WHERE account_id = $1`, account, a.Day, a.Concurrency, a.Over); err != nil {
		return fmt.Errorf("save a worker usage assessment: %w", sql.Unavailable(err))
	}
	return nil
}

var _ port.Assessments = (*Store)(nil)
