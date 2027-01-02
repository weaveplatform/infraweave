package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// noTx is a transaction that commits and rolls back nothing, for a store
// that keeps its rows in memory.
type noTx struct{ pgx.Tx }

func (noTx) Commit(context.Context) error   { return nil }
func (noTx) Rollback(context.Context) error { return nil }

type db struct{}

func (db) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return noTx{}, nil }

// memory is a Store over a map, failing every call with err when set and
// recording each audit entry and stack deletion.
type memory struct {
	mu         sync.Mutex
	rows       map[kernel.ULID]Schedule
	audits     []kernel.AuditEntry
	kept       []bool
	err        error
	auditOK    bool
	advanceErr error
	firingErr  error
	firedErr   error
	dets       map[kernel.ULID]Detection
	detErr     error
}

func newMemory() *memory {
	return &memory{rows: map[kernel.ULID]Schedule{}, dets: map[kernel.ULID]Detection{}, auditOK: true}
}

func (m *memory) Create(_ context.Context, s Schedule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.rows[s.ID] = s
	return nil
}

func (m *memory) Write(_ context.Context, s Schedule, keep bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	if keep {
		s.Environment = m.rows[s.ID].Environment
	}
	m.rows[s.ID] = s
	m.kept = append(m.kept, keep)
	return nil
}

func (m *memory) Get(_ context.Context, acct kernel.AccountID, id kernel.ULID, _ bool) (Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return Schedule{}, m.err
	}
	s, ok := m.rows[id]
	if !ok || s.Account != acct {
		return Schedule{}, ErrNotFound
	}
	s.Environment = nil
	return s, nil
}

func (m *memory) Delete(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	delete(m.rows, id)
	return nil
}

func (m *memory) ByStacks(_ context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	out := map[kernel.ULID][]Schedule{}
	for _, id := range slices.SortedFunc(maps.Keys(m.rows), func(a, b kernel.ULID) int {
		return strings.Compare(a.String(), b.String())
	}) {
		s := m.rows[id]
		if s.Account == acct && slices.Contains(stacks, s.Stack) {
			s.Environment = nil
			out[s.Stack] = append(out[s.Stack], s)
		}
	}
	return out, nil
}

func (m *memory) DeleteStack(_ context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	maps.DeleteFunc(m.rows, func(_ kernel.ULID, s Schedule) bool {
		return s.Account == acct && s.Stack == stack
	})
	return nil
}

var errAudit = errors.New("the trail is down")

func (m *memory) Audit(_ context.Context, e kernel.AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.auditOK {
		return errAudit
	}
	m.audits = append(m.audits, e)
	return nil
}

// stacks is an account's stacks by slug, each with its vendor, the pool
// it selects, the commits it tracks and its branch.
type stacks struct {
	stacksapi.Stacks
	all     map[string]stacksapi.Stack
	vendor  string
	err     error
	holdErr error
	lockErr error
	holds   []kernel.ULID
	pool    *kernel.ULID
	tracked *stacksapi.Commit
	head    *stacksapi.Commit
	branch  string
}

func (s *stacks) BySlug(_ context.Context, _ kernel.AccountID, slug string) (stacksapi.Stack, error) {
	if s.err != nil {
		return stacksapi.Stack{}, s.err
	}
	st, ok := s.all[slug]
	if !ok {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return st, nil
}

func (s *stacks) Hold(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	if s.holdErr != nil {
		return s.holdErr
	}
	s.holds = append(s.holds, id)
	return nil
}

func (s *stacks) Settings(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	for _, st := range s.all {
		if st.ID == id {
			return stacksapi.Settings{
				Stack: st, Vendor: s.vendor, WorkerPool: s.pool, TrackedCommit: s.tracked,
				TrackedBranchHead: s.head, Branch: s.branch,
			}, nil
		}
	}
	return stacksapi.Settings{}, stacksapi.ErrNotFound
}

// authz grants the actions held and fails with err when set.
type authz struct {
	accessapi.Authorizer
	held []accessapi.Action
	err  error
}

func (a *authz) Authorize(_ context.Context, _ kernel.Principal, action accessapi.Action, _ kernel.ULID) (bool, error) {
	return slices.Contains(a.held, action), a.err
}

// runtime accepts any object as a runtime configuration, keeping its
// "environment" member's values apart, and refuses anything else.
type runtime struct{ publicErr error }

func (runtime) Check(raw json.RawMessage, vendor string) (runsapi.CheckedRuntimeConfig, error) {
	var in struct {
		Environment []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"environment"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return runsapi.CheckedRuntimeConfig{}, &kernel.Invalid{
			Detail: "refused", Errors: []kernel.FieldError{{Pointer: "/runtimeConfig", Reason: kernel.ReasonFormat}},
		}
	}
	out := runsapi.CheckedRuntimeConfig{Stored: json.RawMessage(`{"vendor":"` + vendor + `"}`)}
	for _, v := range in.Environment {
		out.Environment = append(out.Environment, runsapi.Variable{Name: v.Key, Value: v.Value})
	}
	return out, nil
}

func (r runtime) Public(stored json.RawMessage) (json.RawMessage, error) {
	if r.publicErr != nil {
		return nil, r.publicErr
	}
	return stored, nil
}

func (m *memory) Due(_ context.Context, now time.Time, limit int) ([]Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	var out []Schedule
	for _, s := range m.rows {
		if s.NextFire != nil && !s.NextFire.After(now) {
			s.Environment = nil
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Schedule) int { return a.NextFire.Compare(*b.NextFire) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memory) Advance(_ context.Context, next []Next) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.advanceErr != nil {
		return m.advanceErr
	}
	for _, n := range next {
		s := m.rows[n.ID]
		s.NextFire = n.At
		m.rows[n.ID] = s
	}
	return nil
}

func (m *memory) Firing(_ context.Context, acct kernel.AccountID, id kernel.ULID) (Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.firingErr != nil {
		return Schedule{}, m.firingErr
	}
	s, ok := m.rows[id]
	if !ok || s.Account != acct {
		return Schedule{}, ErrNotFound
	}
	return s, nil
}

func (m *memory) Fired(_ context.Context, _ kernel.AccountID, id kernel.ULID, at time.Time, next *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.firedErr != nil {
		return m.firedErr
	}
	s, ok := m.rows[id]
	if !ok {
		return nil
	}
	s.FiredAt = &at
	if next != nil {
		s.NextFire = next
	}
	m.rows[id] = s
	return nil
}

// LockForRun answers the stack's settings with the fake's pool, commits
// and branch, failing with lockErr when set.
func (s *stacks) LockForRun(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	if s.lockErr != nil {
		return stacksapi.Settings{}, s.lockErr
	}
	return s.Settings(ctx, acct, id)
}

// enqueued is a job the fake queue took.
type enqueued struct {
	kind    queue.Kind
	payload any
	opts    int
}

// jobs is a queue that records what it is given and completes every job,
// failing with err when set.
type jobs struct {
	enqueued  []enqueued
	completed []int64
	err       error
}

func (q *jobs) EnqueueTx(_ context.Context, k queue.Kind, payload any, opts ...queue.Option) (int64, error) {
	if q.err != nil {
		return 0, q.err
	}
	q.enqueued = append(q.enqueued, enqueued{k, payload, len(opts)})
	return int64(len(q.enqueued)), nil
}

func (q *jobs) CompleteTx(_ context.Context, j queue.Job) error {
	if q.err != nil {
		return q.err
	}
	q.completed = append(q.completed, j.ID)
	return nil
}

// creator records each creation, running its admission check, and fails
// with err when set.
type creator struct {
	requests []runsapi.CreateRequest
	err      error
}

func (c *creator) Create(ctx context.Context, in runsapi.CreateRequest) (runsapi.CreatedRun, error) {
	if c.err != nil {
		return runsapi.CreatedRun{}, c.err
	}
	if in.BeforeCreate != nil {
		if err := in.BeforeCreate(ctx); err != nil {
			return runsapi.CreatedRun{}, err
		}
	}
	c.requests = append(c.requests, in)
	return runsapi.CreatedRun{ID: kernel.NewULID(), Created: true}, nil
}

// deletion is a stack delete the fake took.
type deletion struct {
	stack   kernel.ULID
	destroy bool
	by      string
}

// deletes records each delete and fails with err when set.
type deletes struct {
	done []deletion
	err  error
}

func (d *deletes) DeleteStack(_ context.Context, _ kernel.AccountID, id kernel.ULID, destroy bool, by string) error {
	if d.err != nil {
		return d.err
	}
	d.done = append(d.done, deletion{id, destroy, by})
	return nil
}
