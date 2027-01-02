package module_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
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

// store keeps modules in memory by slug. Each method named in fail fails
// with errDown; byID counts the reads by ID; scope is the last scope a
// search or a suggestion was asked in.
type store struct {
	port.Store

	rows  map[string]port.Module
	pairs []port.Pair
	fail  map[string]bool
	byID  int
	scope port.Scope
}

func newStore() *store { return &store{rows: map[string]port.Module{}, fail: map[string]bool{}} }

func (s *store) err(method string) error {
	if s.fail[method] {
		return errDown
	}
	return nil
}

func (s *store) Create(_ context.Context, m port.Module) error {
	if err := s.err("Create"); err != nil {
		return err
	}
	s.rows[m.Slug] = m
	return nil
}

func (s *store) BySlug(_ context.Context, _ kernel.AccountID, slug string, _ port.Lock) (port.Module, error) {
	if err := s.err("BySlug"); err != nil {
		return port.Module{}, err
	}
	m, ok := s.rows[slug]
	if !ok {
		return port.Module{}, port.ErrNotFound
	}
	return m, nil
}

func (s *store) ByID(_ context.Context, _ kernel.AccountID, id kernel.ULID) (port.Module, error) {
	s.byID++
	if err := s.err("ByID"); err != nil {
		return port.Module{}, err
	}
	for _, m := range s.rows {
		if m.ID == id {
			return m, nil
		}
	}
	return port.Module{}, port.ErrNotFound
}

func (s *store) Write(_ context.Context, m port.Module) error {
	if err := s.err("Write"); err != nil {
		return err
	}
	s.rows[m.Slug] = m
	return nil
}

func (s *store) Delete(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	if err := s.err("Delete"); err != nil {
		return err
	}
	maps.DeleteFunc(s.rows, func(_ string, m port.Module) bool { return m.ID == id })
	return nil
}

// inSpaces is every module in spaces, in map order, which the callers
// must not rely on.
func (s *store) inSpaces(spaces []kernel.ULID, pooled bool) []port.Module {
	var out []port.Module
	for _, m := range s.rows {
		if slices.Contains(spaces, m.Space) && (!pooled || m.WorkerPool != nil) {
			out = append(out, m)
		}
	}
	return out
}

func (s *store) InSpace(_ context.Context, _ kernel.AccountID, space kernel.ULID) (bool, error) {
	return len(s.inSpaces([]kernel.ULID{space}, false)) > 0, s.err("InSpace")
}

func (s *store) Pooled(_ context.Context, _ kernel.AccountID, spaces []kernel.ULID) ([]port.Module, error) {
	if err := s.err("Pooled"); err != nil {
		return nil, err
	}
	return s.inSpaces(spaces, true), nil
}

func (s *store) InSpaces(_ context.Context, _ kernel.AccountID, spaces []kernel.ULID) ([]port.Module, error) {
	if err := s.err("InSpaces"); err != nil {
		return nil, err
	}
	return s.inSpaces(spaces, false), nil
}

func (s *store) ByPool(_ context.Context, _ kernel.AccountID, id kernel.ULID) ([]port.Module, error) {
	if err := s.err("ByPool"); err != nil {
		return nil, err
	}
	var out []port.Module
	for _, m := range s.rows {
		if m.WorkerPool != nil && *m.WorkerPool == id {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *store) PoolIDs(context.Context, kernel.AccountID) ([]kernel.ULID, error) {
	if err := s.err("PoolIDs"); err != nil {
		return nil, err
	}
	var out []kernel.ULID
	for _, m := range s.rows {
		if m.WorkerPool != nil && !slices.Contains(out, *m.WorkerPool) {
			out = append(out, *m.WorkerPool)
		}
	}
	return out, nil
}

// Purge deletes up to batch modules, in map order.
func (s *store) Purge(_ context.Context, _ kernel.AccountID, batch int) (bool, error) {
	if err := s.err("Purge"); err != nil {
		return false, err
	}
	n := 0
	for slug := range s.rows {
		if n == batch {
			break
		}
		delete(s.rows, slug)
		n++
	}
	return n == 0, nil
}

func (s *store) Search(_ context.Context, _ kernel.AccountID, _ search.Input, scope port.Scope) (search.Result[port.Module], error) {
	s.scope = scope
	return search.Result[port.Module]{}, s.err("Search")
}

func (s *store) Suggest(_ context.Context, _ kernel.AccountID, _ search.SuggestionsInput, scope port.Scope) (search.Suggestions, error) {
	s.scope = scope
	return search.Suggestions{}, s.err("Suggest")
}

func (s *store) HandAttached(context.Context, kernel.AccountID, bool) ([]port.Pair, error) {
	if err := s.err("HandAttached"); err != nil {
		return nil, err
	}
	return s.pairs, nil
}

func (s *store) ModuleContexts(context.Context, kernel.AccountID, kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return nil, s.err("ModuleContexts")
}

func (s *store) Elements(context.Context, kernel.AccountID, kernel.ULID) ([]configapi.Element, error) {
	return nil, s.err("Elements")
}

func (s *store) ModulePolicies(context.Context, kernel.AccountID, kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return nil, s.err("ModulePolicies")
}

// access is an account's space tree, every space of which a principal
// may act in but for the actions in deny. Each method named in fail fails
// with errDown; gone lists the spaces Hold finds deleted.
type access struct {
	accessapi.Spaces
	accessapi.Authorizer

	nodes []accessapi.SpaceNode
	deny  map[accessapi.Action]bool
	fail  map[string]bool
	gone  []kernel.ULID
}

func (a *access) err(method string) error {
	if a.fail[method] {
		return errDown
	}
	return nil
}

func (a *access) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if err := a.err("Find"); err != nil {
		return kernel.ULID{}, err
	}
	for _, n := range a.nodes {
		if n.Slug == slug {
			return n.ID, nil
		}
	}
	return kernel.ULID{}, accessapi.ErrNoSpace
}

func (a *access) Hold(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	if err := a.err("Hold"); err != nil {
		return err
	}
	if slices.Contains(a.gone, id) {
		return accessapi.ErrNoSpace
	}
	return nil
}

func (a *access) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return a.nodes, a.err("Tree")
}

func (a *access) Authorize(_ context.Context, _ kernel.Principal, action accessapi.Action, _ kernel.ULID) (bool, error) {
	return !a.deny[action], a.err("Authorize")
}

func (a *access) Reachable(context.Context, kernel.Principal, accessapi.Action) ([]kernel.ULID, error) {
	if err := a.err("Reachable"); err != nil {
		return nil, err
	}
	out := make([]kernel.ULID, len(a.nodes))
	for i, n := range a.nodes {
		out[i] = n.ID
	}
	return out, nil
}

// pools holds the pools in held, the workers domain's metadata of each
// pool in meta, and fails a hold with holdErr or a metadata read with
// metaErr.
type pools struct {
	held    []kernel.ULID
	meta    map[kernel.ULID]workersapi.PoolMetadata
	holdErr error
	metaErr error
}

func (p *pools) Hold(_ context.Context, _ kernel.AccountID, _, id kernel.ULID) error {
	if p.holdErr != nil {
		return p.holdErr
	}
	if !slices.Contains(p.held, id) {
		return workersapi.ErrNoPool
	}
	return nil
}

func (p *pools) PoolMetadata(_ context.Context, _ kernel.AccountID, id kernel.ULID) (workersapi.PoolMetadata, error) {
	if p.metaErr != nil {
		return workersapi.PoolMetadata{}, p.metaErr
	}
	md, ok := p.meta[id]
	if !ok {
		return workersapi.PoolMetadata{}, workersapi.ErrNoPool
	}
	return md, nil
}

// stackIDs is the stacks domain's fence over the IDs in taken, failing
// with err.
type stackIDs struct {
	taken []string
	err   error
}

func (s stackIDs) Reserve(_ context.Context, _ kernel.AccountID, slug string) (bool, error) {
	return slices.Contains(s.taken, slug), s.err
}

// changes hears of module writes, failing with err.
type changes struct{ err error }

func (c changes) ModuleChanged(context.Context, kernel.AccountID, kernel.ULID) error { return c.err }

// guard names lost for every move and fails with err.
type guard struct {
	lost []string
	err  error
}

func (g guard) LostOnMove(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]string, error) {
	return g.lost, g.err
}

// fixture is a service over an account of the top space and team, below
// it and inheriting from it, with a worker pool in team.
type fixture struct {
	svc    *module.Service
	store  *store
	access *access
	pools  *pools
	deps   module.Deps
	p      kernel.Principal
	team   kernel.ULID
	pool   kernel.ULID
}

func newFixture(t *testing.T, edit ...func(*module.Deps)) *fixture {
	t.Helper()
	acct := kernel.NewAccountID()
	f := &fixture{store: newStore(), p: kernel.Principal{AccountID: acct, Source: "okta", Identity: "admin"}, team: kernel.NewULID(), pool: kernel.NewULID()}
	f.access = &access{
		nodes: []accessapi.SpaceNode{
			{ID: acct.ULID, Slug: "root"},
			{ID: f.team, Slug: "team", Parent: acct.ULID, Inherit: true},
		},
		deny: map[accessapi.Action]bool{}, fail: map[string]bool{},
	}
	f.pools = &pools{
		held: []kernel.ULID{f.pool},
		meta: map[kernel.ULID]workersapi.PoolMetadata{f.pool: {ID: f.pool, Space: f.team, Name: "team-pool"}},
	}
	f.deps = module.Deps{
		Store: f.store, DB: db{}, Spaces: f.access, Authz: f.access, Pools: f.pools,
		PoolMetadata: f.pools, StackIDs: stackIDs{},
	}
	for _, e := range edit {
		e(&f.deps)
	}
	f.svc = module.New(f.deps)
	return f
}

// create creates the module of the repository terraform-aws-<name> in
// team, naming the pool when pooled.
func (f *fixture) create(t *testing.T, name string, pooled bool) port.Module {
	t.Helper()
	in := module.CreateInput{
		Provider: "GIT", Repository: "terraform-aws-" + name,
		Settings: module.Settings{Branch: "main", Space: "team"},
	}
	if pooled {
		pool := f.pool.String()
		in.Settings.WorkerPool = &pool
	}
	m, err := f.svc.Create(t.Context(), f.p, in)
	if err != nil {
		t.Fatal(err)
	}
	return m
}
