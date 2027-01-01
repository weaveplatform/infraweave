package provider_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

var errDown = errors.New("down")

// noTx is a transaction that commits and rolls back nothing, for a store
// that keeps its rows in memory.
type noTx struct{ pgx.Tx }

func (noTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (noTx) Commit(context.Context) error   { return nil }
func (noTx) Rollback(context.Context) error { return nil }

type db struct{}

func (db) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return noTx{}, nil }

// store keeps providers in memory by account and type. Each method named
// in fail fails with errDown.
type store struct {
	rows map[string]port.Provider
	fail map[string]bool
}

func key(acct kernel.AccountID, typ string) string { return acct.String() + "/" + typ }

func (s *store) err(method string) error {
	if s.fail[method] {
		return errDown
	}
	return nil
}

func (s *store) CreateProvider(_ context.Context, p port.Provider) error {
	if err := s.err("CreateProvider"); err != nil {
		return err
	}
	if _, ok := s.rows[key(p.Account, p.Type)]; ok {
		return port.ErrExists
	}
	s.rows[key(p.Account, p.Type)] = p
	return nil
}

func (s *store) PurgeProviders(_ context.Context, acct kernel.AccountID, batch int) (bool, error) {
	if err := s.err("PurgeProviders"); err != nil {
		return false, err
	}
	n := 0
	for k, p := range s.rows {
		if p.Account == acct && n < batch {
			delete(s.rows, k)
			n++
		}
	}
	return n == 0, nil
}

func (s *store) Provider(_ context.Context, acct kernel.AccountID, typ string, _ port.Lock) (port.Provider, error) {
	if err := s.err("Provider"); err != nil {
		return port.Provider{}, err
	}
	p, ok := s.rows[key(acct, typ)]
	if !ok {
		return port.Provider{}, port.ErrNotFound
	}
	return p, nil
}

func (s *store) WriteProvider(_ context.Context, p port.Provider, prior int64) error {
	if err := s.err("WriteProvider"); err != nil {
		return err
	}
	if s.rows[key(p.Account, p.Type)].Version != prior {
		return kernel.ErrStale
	}
	s.rows[key(p.Account, p.Type)] = p
	return nil
}

func (s *store) DeleteProvider(_ context.Context, acct kernel.AccountID, typ string, prior int64) error {
	if err := s.err("DeleteProvider"); err != nil {
		return err
	}
	if s.rows[key(acct, typ)].Version != prior {
		return kernel.ErrStale
	}
	delete(s.rows, key(acct, typ))
	return nil
}

func (s *store) ListProviders(_ context.Context, acct kernel.AccountID) ([]port.Provider, error) {
	if err := s.err("ListProviders"); err != nil {
		return nil, err
	}
	var out []port.Provider
	for _, p := range s.rows {
		if p.Account == acct {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b port.Provider) int { return strings.Compare(a.Type, b.Type) })
	return out, nil
}

// access names spaces by slug and grants the actions in grants per
// space; held lists the spaces held, and fail fails the named method.
type access struct {
	accessapi.Spaces
	accessapi.Authorizer
	slugs  map[string]kernel.ULID
	grants map[kernel.ULID][]accessapi.Action
	held   []kernel.ULID
	gone   map[kernel.ULID]bool
	fail   map[string]bool
}

func (a *access) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if a.fail["Find"] {
		return kernel.ULID{}, errDown
	}
	id, ok := a.slugs[slug]
	if !ok {
		return kernel.ULID{}, accessapi.ErrNoSpace
	}
	return id, nil
}

func (a *access) Hold(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	switch {
	case a.fail["Hold"]:
		return errDown
	case a.gone[id]:
		return accessapi.ErrNoSpace
	}
	a.held = append(a.held, id)
	return nil
}

func (a *access) Authorize(_ context.Context, _ kernel.Principal, action accessapi.Action, space kernel.ULID) (bool, error) {
	if a.fail["Authorize"] {
		return false, errDown
	}
	return slices.Contains(a.grants[space], action), nil
}

// fixture is a service over an empty store and the spaces legacy and
// team, a principal of its account and its pieces.
type fixture struct {
	svc    *provider.Service
	store  *store
	access *access
	p      kernel.Principal
	legacy kernel.ULID
	team   kernel.ULID
	now    time.Time
}

func newFixture() *fixture {
	f := &fixture{
		store:  &store{rows: map[string]port.Provider{}, fail: map[string]bool{}},
		p:      kernel.Principal{AccountID: kernel.NewAccountID(), Login: "admin", Source: "okta", Identity: "admin"},
		legacy: kernel.NewULID(), team: kernel.NewULID(),
		now: time.Unix(1797875740, 0),
	}
	f.access = &access{
		slugs:  map[string]kernel.ULID{"legacy": f.legacy, "team": f.team},
		grants: map[kernel.ULID][]accessapi.Action{},
		gone:   map[kernel.ULID]bool{},
		fail:   map[string]bool{},
	}
	f.svc = provider.New(provider.Deps{
		Store: f.store, DB: db{}, Spaces: f.access, Authz: f.access,
		Now: func() time.Time { return f.now },
	})
	return f
}
