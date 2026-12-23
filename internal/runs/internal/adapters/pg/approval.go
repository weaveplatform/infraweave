package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/evidence"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

var _ evidence.ApprovalStore = (*Store)(nil)

// ApprovalAt reads historical evidence for a report whose response was lost.
func (s *Store) ApprovalAt(ctx context.Context, account kernel.AccountID, id kernel.ULID, version int64) (evidence.Approval, bool, error) {
	var gate evidence.Approval
	var state, outcome string
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT state,state_version,has_policies,outcome,evaluated_at
		FROM run_approval_gates WHERE account_id=$1 AND run_id=$2 AND state_version=$3`, account, id, version).
		Scan(&state, &gate.StateVersion, &gate.HasPolicies, &outcome, &gate.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return gate, false, nil
	}
	if err != nil {
		return gate, false, fmt.Errorf("runs: read historical approval gate: %w", sql.Unavailable(err))
	}
	gate.State, gate.Outcome, gate.At = kernel.RunState(state), policyapi.Outcome(outcome), gate.At.UTC()
	if !gate.Valid() {
		return evidence.Approval{}, false, fmt.Errorf("runs: invalid historical approval gate: %w", kernel.ErrUnavailable)
	}
	return gate, true, nil
}

// RecordApproval replaces the aggregate without rewriting immutable receipts.
func (s *Store) RecordApproval(ctx context.Context, account kernel.AccountID, id kernel.ULID, gate evidence.Approval) error {
	if !tx.In(ctx) {
		return lifecycle.ErrNoTransaction
	}
	if !gate.Valid() {
		return evidence.ErrReceipt
	}
	run, err := s.Lock(ctx, account, id)
	if err != nil {
		return err //nolint:wrapcheck // the owner names the fence
	}
	if run.State != gate.State || run.Version != gate.StateVersion {
		return &lifecycle.Conflict{Run: id, State: run.State, Version: run.Version}
	}
	_, err = tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO run_approval_gates
		(account_id,run_id,state_version,state,has_policies,outcome,evaluated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (account_id,run_id,state_version) DO UPDATE SET
		has_policies=excluded.has_policies,outcome=excluded.outcome,evaluated_at=excluded.evaluated_at`,
		account, id, gate.StateVersion, string(gate.State), gate.HasPolicies, string(gate.Outcome), gate.At)
	if err != nil {
		return fmt.Errorf("runs: record approval gate: %w", sql.Unavailable(err))
	}
	return nil
}

// NeedApproval reads which of acct's stacks have a run whose current gate
// lacks an approval, or a tracked run that a rejection ended: the gates by
// which Approvals finds a run waiting. A rejected run counts only while it
// is the tracked one, so a later run's end clears it.
func (s *Store) NeedApproval(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]bool, error) {
	fail := func(err error) (map[kernel.ULID]bool, error) {
		return nil, fmt.Errorf("runs: read which stacks need an approval: %w", sql.Unavailable(err))
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT r.stack_id
		FROM runs r JOIN run_approval_gates g ON g.account_id=r.account_id AND g.run_id=r.id
			AND g.state_version=r.state_version AND g.state=r.state
		WHERE r.account_id=$1 AND r.stack_id=ANY($2) AND r.state IN ('QUEUED','UNCONFIRMED','PENDING_REVIEW')
			AND g.has_policies AND g.outcome<>'APPROVE'
		UNION SELECT t.stack_id
		FROM stack_run_state t JOIN runs r ON r.account_id=t.account_id AND r.id=t.tracked_run_id
			JOIN run_approval_gates g ON g.account_id=r.account_id AND g.run_id=r.id
				AND g.state_version=r.state_version-1
		WHERE t.account_id=$1 AND t.stack_id=ANY($2) AND r.state='FAILED' AND g.outcome='REJECT'`, acct, stacks)
	if err != nil {
		return fail(err)
	}
	out := map[kernel.ULID]bool{}
	var stack kernel.ULID
	if _, err := pgx.ForEachRow(rows, []any{&stack}, func() error {
		out[stack] = true
		return nil
	}); err != nil {
		return fail(err)
	}
	return out, nil
}

// Approvals excludes historical states and scopes both sides of the join. The
// gate a rejection failed the run at stays its current one, so the run still
// says it lacks an approval.
//
// ref: Spacelift as observed, 2026-12-19: needsApproval stayed true on a rejected run
func (s *Store) Approvals(ctx context.Context, account kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]evidence.Approval, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT g.run_id,g.state,g.state_version,g.has_policies,g.outcome,g.evaluated_at
		FROM run_approval_gates g JOIN runs r ON r.account_id=g.account_id AND r.id=g.run_id
		AND (r.state_version=g.state_version AND r.state=g.state
			OR r.state='FAILED' AND g.outcome='REJECT' AND r.state_version=g.state_version+1)
		WHERE g.account_id=$1 AND g.run_id=ANY($2)`, account, ids)
	if err != nil {
		return nil, fmt.Errorf("runs: read approval gates: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := map[kernel.ULID]evidence.Approval{}
	for rows.Next() {
		var id kernel.ULID
		var gate evidence.Approval
		var state, outcome string
		if err := rows.Scan(&id, &state, &gate.StateVersion, &gate.HasPolicies, &outcome, &gate.At); err != nil {
			return nil, fmt.Errorf("runs: scan approval gate: %w", sql.Unavailable(err))
		}
		gate.State, gate.Outcome, gate.At = kernel.RunState(state), policyapi.Outcome(outcome), gate.At.UTC()
		if !gate.Valid() {
			return nil, fmt.Errorf("runs: invalid stored approval gate: %w", kernel.ErrUnavailable)
		}
		out[id] = gate
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: read approval gate rows: %w", sql.Unavailable(err))
	}
	return out, nil
}
