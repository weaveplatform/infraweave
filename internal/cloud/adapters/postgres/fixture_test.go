package postgres_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// TestMain migrates the platform stream and the cloud stream alone: no
// cloud table references another domain's.
func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream(), postgres.Stream())) }

func pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	p, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// errBroken is the failure a broken fake answers.
var errBroken = errors.New("broken")

// space is a node of the fake tree: its parent's slug, the top space when
// empty, and whether it inherits its parent's entities.
type space struct {
	parent  string
	inherit bool
}

// spaces are an account's spaces by slug, recording each hold.
type spaces struct {
	mu    sync.Mutex
	top   kernel.ULID
	ids   map[string]kernel.ULID
	nodes map[string]space
	holds []kernel.ULID
	err   error
}

func (s *spaces) Hold(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if !slices.Contains(slices.Collect(maps.Values(s.ids)), id) {
		return accessapi.ErrNoSpace
	}
	s.holds = append(s.holds, id)
	return nil
}

func (s *spaces) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if s.err != nil {
		return kernel.ULID{}, s.err
	}
	if id, ok := s.ids[slug]; ok {
		return id, nil
	}
	return kernel.ULID{}, accessapi.ErrNoSpace
}

func (s *spaces) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := map[kernel.ULID]string{}
	for slug, id := range s.ids {
		out[id] = slug
	}
	return out, nil
}

func (s *spaces) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	if s.err != nil {
		return nil, s.err
	}
	var out []accessapi.SpaceNode
	for _, slug := range slices.Sorted(maps.Keys(s.ids)) {
		n := accessapi.SpaceNode{ID: s.ids[slug], Slug: slug, Name: strings.ToUpper(slug)}
		if s.ids[slug] != s.top {
			parent := s.nodes[slug].parent
			if parent == "" {
				parent = "acme"
			}
			n.Parent, n.Inherit = s.ids[parent], s.nodes[slug].inherit
		}
		out = append(out, n)
	}
	return out, nil
}

// stacks are an account's stacks by slug, with their labels by slug,
// recording each hold. The methods the cloud domain never calls are the
// embedded interface's, nil.
type stacks struct {
	stacksapi.Stacks
	mu     sync.Mutex
	all    map[string]stacksapi.Stack
	labels map[string][]string
	// pools are the worker pools the stacks run on by slug; a stack
	// without one runs on the public pool.
	pools map[string]kernel.ULID
	holds []kernel.ULID
	err   error
}

func (s *stacks) Settings(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return stacksapi.Settings{}, s.err
	}
	st, ok := s.byID(id)
	if !ok {
		return stacksapi.Settings{}, stacksapi.ErrNotFound
	}
	out := stacksapi.Settings{Stack: st}
	if p, ok := s.pools[st.Slug]; ok {
		out.WorkerPool = &p
	}
	return out, nil
}

// runOn makes stack slug run on pool, the public pool when zero.
func (s *stacks) runOn(slug string, pool kernel.ULID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pool.IsZero() {
		delete(s.pools, slug)
		return
	}
	s.pools[slug] = pool
}

// pools are an account's worker pools and the identities they declare,
// failing with err when set.
type pools struct {
	mu  sync.Mutex
	all map[kernel.ULID]workersapi.PoolIdentity
	err error
}

func (p *pools) PoolIdentities(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]workersapi.PoolIdentity, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return nil, p.err
	}
	out := map[kernel.ULID]workersapi.PoolIdentity{}
	for _, id := range ids {
		if pi, ok := p.all[id]; ok {
			out[id] = pi
		}
	}
	return out, nil
}

// declare adds or replaces pool name, declaring id when not nil, and
// answers its ID.
func (p *pools) declare(name string, id *workersapi.WorkerIdentity) kernel.ULID {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, pi := range p.all {
		if pi.Name == name {
			p.all[k] = workersapi.PoolIdentity{ID: k, Name: name, Identity: id}
			return k
		}
	}
	k := kernel.NewULID()
	p.all[k] = workersapi.PoolIdentity{ID: k, Name: name, Identity: id}
	return k
}

func (s *stacks) byID(id kernel.ULID) (stacksapi.Stack, bool) {
	for _, st := range s.all {
		if st.ID == id {
			return st, true
		}
	}
	return stacksapi.Stack{}, false
}

func (s *stacks) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	if s.err != nil {
		return stacksapi.Stack{}, s.err
	}
	if st, ok := s.byID(id); ok {
		return st, nil
	}
	return stacksapi.Stack{}, stacksapi.ErrNotFound
}

func (s *stacks) BySlug(_ context.Context, _ kernel.AccountID, slug string) (stacksapi.Stack, error) {
	if s.err != nil {
		return stacksapi.Stack{}, s.err
	}
	if st, ok := s.all[slug]; ok {
		return st, nil
	}
	return stacksapi.Stack{}, stacksapi.ErrNotFound
}

func (s *stacks) ByIDs(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := map[kernel.ULID]stacksapi.Stack{}
	for _, id := range ids {
		if st, ok := s.byID(id); ok {
			out[id] = st
		}
	}
	return out, nil
}

func (s *stacks) Hold(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byID(id); !ok {
		return stacksapi.ErrNotFound
	}
	s.holds = append(s.holds, id)
	return nil
}

func (s *stacks) Find(_ context.Context, _ kernel.AccountID, spaces []kernel.ULID, labels []string) ([]stacksapi.Stack, error) {
	return s.matching(spaces, func(slug string) bool {
		return slices.ContainsFunc(s.labels[slug],
			func(l string) bool { return slices.Contains(labels, l) })
	})
}

func (s *stacks) InSpaces(_ context.Context, _ kernel.AccountID, spaces []kernel.ULID) ([]stacksapi.Stack, error) {
	return s.matching(spaces, func(string) bool { return true })
}

// matching lists the stacks in spaces whose slug keep keeps, by slug.
func (s *stacks) matching(spaces []kernel.ULID, keep func(slug string) bool) ([]stacksapi.Stack, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	var out []stacksapi.Stack
	for _, slug := range slices.Sorted(maps.Keys(s.all)) {
		if st := s.all[slug]; slices.Contains(spaces, st.Space) && keep(slug) {
			out = append(out, st)
		}
	}
	return out, nil
}

func (s *stacks) Labels(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	out := map[kernel.ULID][]string{}
	for slug, st := range s.all {
		if slices.Contains(ids, st.ID) {
			out[st.ID] = slices.Sorted(slices.Values(s.labels[slug]))
		}
	}
	return out, nil
}

// authz allows each caller the actions it lists in each space.
type authz map[string]map[kernel.ULID][]accessapi.Action

func (a authz) Authorize(_ context.Context, p kernel.Principal, action accessapi.Action, space kernel.ULID) (bool, error) {
	return slices.Contains(a[p.Caller()][space], action), nil
}

func (a authz) Reachable(_ context.Context, p kernel.Principal, action accessapi.Action) ([]kernel.ULID, error) {
	var out []kernel.ULID
	for sp, as := range a[p.Caller()] {
		if slices.Contains(as, action) {
			out = append(out, sp)
		}
	}
	return out, nil
}

func (authz) Holds(context.Context, kernel.Principal, accessapi.Action) (bool, error) {
	return false, nil
}

func (a authz) Actions(_ context.Context, p kernel.Principal, sp kernel.ULID) ([]accessapi.Action, error) {
	return a[p.Caller()][sp], nil
}

// accounts name every account acme.
type accounts struct{ err error }

func (a accounts) Slug(context.Context, kernel.AccountID) (string, error) { return "acme", a.err }

// roles is the installation's AWS identity, account 111111111111: it
// records each assumption, and refuses one of a role refused lists with
// an external ID it does not trust.
type roles struct {
	mu      sync.Mutex
	none    bool
	err     error
	trusted map[string][]string
	assumed []integration.Assumption
}

func (r *roles) CallerAccount(context.Context) (string, error) {
	switch {
	case r.none:
		return "", integration.ErrUnsupported
	case r.err != nil:
		return "", r.err
	}
	return "111111111111", nil
}

// Assume issues a session whose access key ID names the assumption's
// order, ASIA1 first.
func (r *roles) Assume(_ context.Context, a integration.Assumption) (integration.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.none:
		return integration.Session{}, integration.ErrUnsupported
	case r.err != nil:
		return integration.Session{}, r.err
	}
	r.assumed = append(r.assumed, a)
	if ids, ok := r.trusted[a.RoleARN]; ok && !slices.Contains(ids, a.ExternalID) {
		return integration.Session{}, &integration.Refused{Message: "not authorized to perform sts:AssumeRole"}
	}
	n := strconv.Itoa(len(r.assumed))
	return integration.Session{AccessKeyID: "ASIA" + n, SecretAccessKey: "secret" + n, SessionToken: "token" + n}, nil
}

// externalIDs are the external IDs of each assumption, in order.
func (r *roles) externalIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.assumed))
	for n, a := range r.assumed {
		out[n] = a.ExternalID
	}
	return out
}

// fixture is a service over a fresh account whose top space acme holds
// team, which inherits, and hidden, which does not; team holds app, which
// inherits. Stack web lives in app and stack db in hidden. The admin may
// do everything everywhere, the writer may read team and app, and attach
// there, and the reader may read team.
type fixture struct {
	raised                *raised
	db                    *pgxpool.Pool
	store                 *postgres.Store
	svc                   *integration.Service
	spaces                *spaces
	stacks                *stacks
	roles                 *roles
	apps                  *apps
	acct                  kernel.AccountID
	sp                    map[string]kernel.ULID
	web, data             stacksapi.Stack
	admin, writer, reader kernel.Principal
	now                   time.Time
	keys                  *crypt.Keyring
	trusts                *trusts
	pools                 *pools
}

// trusts renders a run's federation trust from its request, as the access
// domain's default subject template does, failing with err when set, and
// records each request it renders.
type trusts struct {
	mu    sync.Mutex
	err   error
	asked []accessapi.FederationTrustRequest
}

func (t *trusts) FederationTrust(_ context.Context, r accessapi.FederationTrustRequest) (accessapi.FederationTrust, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return accessapi.FederationTrust{}, t.err
	}
	t.asked = append(t.asked, r)
	return accessapi.FederationTrust{
		Issuer: "https://infraweave.example", Audience: "infraweave.example/acme",
		Subject: "space:" + r.Space.String() + ":" + r.CallerType + ":" + r.Caller +
			":run_type:" + string(r.RunType) + ":scope:" + r.Scope,
	}, nil
}

// fail makes every rendering fail with err, nil to succeed again.
func (t *trusts) fail(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.err = err
}

// keyring is the database's keyring under a local KEK, which seals the
// Azure integrations' client secrets.
func keyring(t *testing.T, db *pgxpool.Pool) *crypt.Keyring {
	t.Helper()
	p, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := crypt.Load(t.Context(), db, p)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// raised keeps the internal errors the service reports, each committed
// apart from the caller's transaction.
type raised struct {
	mu   sync.Mutex
	docs []internalerror.Document
	in   []string
	err  error
}

func (r *raised) Append(ctx context.Context, ev outbox.Event) (outbox.Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !tx.In(ctx) {
		return ev, queue.ErrNoTransaction
	}
	var doc internalerror.Document
	if err := json.Unmarshal(ev.Document, &doc); err != nil {
		return ev, err
	}
	r.docs, r.in = append(r.docs, doc), append(r.in, ev.Space)
	return ev, r.err
}

// take answers the reports since the last take.
func (r *raised) take() ([]internalerror.Document, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	docs, in := r.docs, r.in
	r.docs, r.in = nil, nil
	return docs, in
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := pool(t)
	acct := kernel.NewAccountID()
	sp := map[string]kernel.ULID{
		"acme": acct.ULID, "team": kernel.NewULID(), "hidden": kernel.NewULID(),
		"app": kernel.NewULID(),
	}
	tree := &spaces{top: acct.ULID, ids: sp, nodes: map[string]space{
		"team": {inherit: true}, "hidden": {}, "app": {parent: "team", inherit: true},
	}}
	web := stacksapi.Stack{
		ID: kernel.NewULID(), Account: acct, Slug: "web", Name: "Web",
		Space: sp["app"],
	}
	data := stacksapi.Stack{
		ID: kernel.NewULID(), Account: acct, Slug: "db", Name: "DB",
		Space: sp["hidden"],
	}
	st := &stacks{
		all:    map[string]stacksapi.Stack{"web": web, "db": data},
		labels: map[string][]string{}, pools: map[string]kernel.ULID{},
	}
	principal := func(login string) kernel.Principal {
		return kernel.Principal{
			Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID(), AccountID: acct, Login: login, Source: "oidc", Identity: login,
		}
	}
	admin, writer, reader := principal("admin"), principal("writer"), principal("reader")
	all := []accessapi.Action{
		accessapi.ActionSpaceRead, accessapi.ActionSpaceAdmin,
		accessapi.ActionStackAwsIntegrationAttach,
	}
	write := []accessapi.Action{accessapi.ActionSpaceRead, accessapi.ActionStackAwsIntegrationAttach}
	az := authz{
		admin.Caller():  {},
		writer.Caller(): {sp["team"]: write, sp["app"]: write},
		reader.Caller(): {sp["team"]: {accessapi.ActionSpaceRead}},
	}
	for _, id := range sp {
		az[admin.Caller()][id] = all
	}
	store := postgres.New(db)
	r := &roles{trusted: map[string][]string{}}
	f := &fixture{
		db: db, store: store, spaces: tree, stacks: st, roles: r, apps: &apps{}, acct: acct, sp: sp,
		web: web, data: data, admin: admin, writer: writer, reader: reader,
		now: time.Unix(1_800_000_000, 0), keys: keyring(t, db), trusts: &trusts{},
		pools: &pools{all: map[kernel.ULID]workersapi.PoolIdentity{}}, raised: &raised{},
	}
	f.svc = integration.New(integration.Deps{
		Store: store, Azure: postgres.NewAzure(db, f.keys), Applications: f.apps, DB: db, Spaces: tree,
		Accounts: accounts{}, Stacks: st, Authz: az, Roles: r, Enabled: func(context.Context, kernel.AccountID) (bool, error) { return true, nil },
		Now: func() time.Time { return f.now }, Trusts: f.trusts, Pools: f.pools, Events: f.raised,
	})
	return f
}

// role is an IAM role ARN of account 222222222222.
func role(name string) string { return "arn:aws:iam::222222222222:role/" + name }

// create creates an integration named name in space as the admin, with
// in's other fields, failing the test on a refusal.
func (f *fixture) create(t *testing.T, name, space string, in integration.Input) integration.Integration {
	t.Helper()
	in.Name, in.Space = name, space
	if in.RoleARN == "" {
		in.RoleARN = role(name)
	}
	i, err := f.svc.Create(t.Context(), f.admin, in)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

// attach attaches i to the stack slug as the admin for the sides given,
// failing the test on a refusal.
func (f *fixture) attach(t *testing.T, i integration.Integration, slug string, read, write bool) integration.Attachment {
	t.Helper()
	a, _, err := f.svc.Attach(t.Context(), f.admin, slug, i.ID.String(), read, write)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// pointers are the refused fields' pointers of err, a *kernel.Invalid.
func pointers(t *testing.T, err error) []string {
	t.Helper()
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok {
		t.Fatalf("err = %v, want a *kernel.Invalid", err)
	}
	out := make([]string, len(inv.Errors))
	for n, e := range inv.Errors {
		out[n] = e.Pointer
	}
	return out
}

// audits are the actions of the account's audit entries, in order.
func (f *fixture) audits(t *testing.T) []string {
	t.Helper()
	rows, err := f.db.Query(t.Context(), `SELECT action FROM audit_trail_entries
		WHERE account_id = $1 ORDER BY created_at, id`, f.acct.ULID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func ptr[T any](v T) *T { return &v }
