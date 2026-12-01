package core

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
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
	mu      sync.Mutex
	rows    map[kernel.ULID]Schedule
	audits  []kernel.AuditEntry
	kept    []bool
	err     error
	auditOK bool
}

func newMemory() *memory { return &memory{rows: map[kernel.ULID]Schedule{}, auditOK: true} }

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

// stacks is an account's stacks by slug, each with its vendor.
type stacks struct {
	stacksapi.Stacks
	all     map[string]stacksapi.Stack
	vendor  string
	err     error
	holdErr error
	holds   []kernel.ULID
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
			return stacksapi.Settings{Stack: st, Vendor: s.vendor}, nil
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
