package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/iac/version"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/stacks/adapters/postgres"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/dependency"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// spaces are an account's spaces by slug, recording each hold.
type spaces struct {
	mu    sync.Mutex
	ids   map[string]kernel.ULID
	holds []kernel.ULID
	// parents names a space's parent by slug; acme when it names none.
	parents map[string]string
	// treeErr fails Tree, and slugsErr Slugs.
	treeErr, slugsErr error
}

func (s *spaces) Hold(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.ids {
		if v == id {
			s.holds = append(s.holds, id)
			return nil
		}
	}
	return accessapi.ErrNoSpace
}

func (s *spaces) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if id, ok := s.ids[slug]; ok {
		return id, nil
	}
	return kernel.ULID{}, accessapi.ErrNoSpace
}

func (s *spaces) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	if s.slugsErr != nil {
		return nil, s.slugsErr
	}
	out := map[kernel.ULID]string{}
	for slug, id := range s.ids {
		out[id] = slug
	}
	return out, nil
}

// Tree is every space, acme first as the top space and the rest by slug,
// each below its parent.
func (s *spaces) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	if s.treeErr != nil {
		return nil, s.treeErr
	}
	out := []accessapi.SpaceNode{{ID: s.ids["acme"], Slug: "acme", Name: "ACME"}}
	for _, slug := range slices.Sorted(maps.Keys(s.ids)) {
		if slug == "acme" {
			continue
		}
		parent := s.parents[slug]
		if parent == "" {
			parent = "acme"
		}
		out = append(out, accessapi.SpaceNode{
			ID: s.ids[slug], Slug: slug, Name: strings.ToUpper(slug), Parent: s.ids[parent],
		})
	}
	return out, nil
}

// authz allows each caller the actions it lists in each space, and those
// they cover.
type authz map[string]map[kernel.ULID][]accessapi.Action

func (a authz) Authorize(_ context.Context, p kernel.Principal, action accessapi.Action, space kernel.ULID) (bool, error) {
	return slices.Contains(accessapi.WithCovered(a[p.Caller()][space]), action), nil
}

func (a authz) Reachable(_ context.Context, p kernel.Principal, action accessapi.Action) ([]kernel.ULID, error) {
	var out []kernel.ULID
	for space, as := range a[p.Caller()] {
		if slices.Contains(accessapi.WithCovered(as), action) {
			out = append(out, space)
		}
	}
	return out, nil
}

func (a authz) Holds(context.Context, kernel.Principal, accessapi.Action) (bool, error) {
	return false, nil
}

func (a authz) Actions(_ context.Context, p kernel.Principal, space kernel.ULID) ([]accessapi.Action, error) {
	return accessapi.WithCovered(a[p.Caller()][space]), nil
}

// fixture is a service over a fresh account with a top space, a team
// space and a hidden one, an admin who may do everything in the first
// two, a writer who may write in the team space, and a reader of it.
type fixture struct {
	db                    *pgxpool.Pool
	svc                   *stack.Service
	graph                 *dependency.Service
	spaces                *spaces
	authz                 authz
	ledger                *ledger
	pools                 *pools
	catalog               *catalog
	acct                  kernel.AccountID
	team, hidden          kernel.ULID
	admin, writer, reader kernel.Principal
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	db := pool(t)
	kinds := outbox.NewKinds()
	if err := kinds.Register(stacksapi.ChangedKind, stacksapi.ChangedVersion,
		stacksapi.ChangedSchema); err != nil {
		t.Fatal(err)
	}
	acct := kernel.NewAccountID()
	team, hidden := kernel.NewULID(), kernel.NewULID()
	sp := &spaces{ids: map[string]kernel.ULID{"acme": acct.ULID, "team": team, "hidden": hidden}}
	principal := func(login string) kernel.Principal {
		return kernel.Principal{
			Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID(), AccountID: acct, Login: login, Source: "oidc", Identity: login,
		}
	}
	admin, writer, reader := principal("admin"), principal("writer"), principal("reader")
	all := []accessapi.Action{
		accessapi.ActionSpaceRead, accessapi.ActionSpaceWrite, accessapi.ActionStackCreate,
		accessapi.ActionStackUnlockForce,
	}
	write := []accessapi.Action{accessapi.ActionSpaceRead, accessapi.ActionSpaceWrite}
	read := []accessapi.Action{accessapi.ActionSpaceRead}
	az := authz{
		admin.Caller():  {acct.ULID: all, team: all},
		writer.Caller(): {team: write},
		reader.Caller(): {team: read},
	}
	l := &ledger{spaces: sp, authz: az, rows: map[kernel.ULID]accessapi.RoleBinding{}}
	wp := &pools{reach: map[kernel.ULID]kernel.ULID{}}
	store, deps := postgres.New(db), postgres.NewDependencies(db)
	svc := stack.New(stack.Deps{
		Store: store, DB: db, Spaces: sp, Authz: az, Bindings: l, Grants: l, Pools: wp, Users: store,
		Dependants: deps, Events: outbox.New(db, queue.New(db), kinds),
		Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
	})
	graph := dependency.New(dependency.Deps{Store: deps, DB: db, Stacks: svc, Authz: az})
	registry, err := expr.NewRegistry(expr.Defaults(), graph.Surface())
	if err != nil {
		t.Fatal(err)
	}
	graph.BindExpressions(registry)
	cat := &catalog{listed: map[vendorsapi.Vendor][]string{
		vendorsapi.Terragrunt: {"0.93.3", "0.93.2", "0.92.1"},
		vendorsapi.OpenTofu:   {"1.11.2", "1.10.7"},
		vendorsapi.Terraform:  {"1.14.0", "1.13.4"},
	}}
	return fixture{
		db: db, svc: svc, graph: graph, spaces: sp, authz: az, ledger: l, pools: wp, catalog: cat, acct: acct,
		team: team, hidden: hidden, admin: admin, writer: writer, reader: reader,
	}
}

// catalog lists each vendor's releases newest first and resolves a
// constraint to the newest it allows, as the vendors domain does,
// counting its reads; err fails every read.
type catalog struct {
	listed map[vendorsapi.Vendor][]string
	reads  int
	err    error
}

func (c *catalog) Versions(_ context.Context, v vendorsapi.Vendor) ([]string, error) {
	c.reads++
	return c.listed[v], c.err
}

func (c *catalog) Effective(_ context.Context, v vendorsapi.Vendor, constraints string) (string, error) {
	c.reads++
	if c.err != nil {
		return "", c.err
	}
	cs, err := version.ParseConstraints(constraints)
	if err != nil {
		return "", &kernel.Invalid{Detail: err.Error()}
	}
	for _, listed := range c.listed[v] {
		if r, _ := version.Parse(listed); cs.Allows(r) {
			return listed, nil
		}
	}
	return "", &kernel.Invalid{Detail: "none"}
}

// changes are the Changed events of the account's stack slug's ID, in
// order.
func (f fixture) changes(t *testing.T, id kernel.ULID) []string {
	t.Helper()
	rows, err := f.db.Query(t.Context(), `SELECT document->>'change' FROM events
		WHERE account_id = $1 AND kind = $2 AND subject_id = $3 ORDER BY sequence`,
		f.acct, stacksapi.ChangedKind, id.String())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func input(name string) stack.Input {
	return stack.Input{Space: "team", Name: name, Repository: "infra", Branch: "main", Provider: new("GIT")}
}

// pointers are the refused fields' pointers of err, a *kernel.Invalid.
func pointers(t *testing.T, err error) []string {
	t.Helper()
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok {
		t.Fatalf("err = %v, want *kernel.Invalid", err)
	}
	out := make([]string, 0, len(inv.Errors))
	for _, e := range inv.Errors {
		out = append(out, e.Pointer)
	}
	return out
}

// TestAccServiceCreate creates stacks with derived and given slugs, their
// settings, hooks and labels, and refuses what a stack cannot hold.
func TestAccServiceCreate(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	in := input("Prod / EU")
	in.Labels = []string{"b", "a"}
	in.Hooks = map[string][]string{stacksapi.BeforePlan: {"echo 1", "echo 2"}}
	in.VendorConfig = json.RawMessage(`{"opentofu":{"version":"~> 1.8.0"},"terraform":null}`)
	st, err := f.svc.Create(ctx, f.admin, "", true, "", in)
	if err != nil {
		t.Fatal(err)
	}
	if st.Slug != "prod-eu" || st.Space != f.team || !st.ManagesState || st.Version != 1 {
		t.Errorf("created %+v", st)
	}
	got, err := f.svc.Stack(ctx, f.acct, "prod-eu")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Labels, []string{"a", "b"}) ||
		!reflect.DeepEqual(
			got.Hooks,
			map[string][]string{stacksapi.BeforePlan: {"echo 1", "echo 2"}},
		) ||
		got.Vendor != "opentofu" || string(got.VendorConfig) != `{"version": "~> 1.8.0"}` ||
		got.Provider != "GIT" || !got.GithubActionDeploy {
		t.Errorf("read back %+v", got)
	}
	if !slices.Contains(f.spaces.holds, f.team) {
		t.Error("the create held no space")
	}
	if c := f.changes(t, st.ID); !reflect.DeepEqual(c, []string{stacksapi.ChangeCreated}) {
		t.Errorf("events %v", c)
	}
	plain, err := f.svc.Create(ctx, f.admin, "custom-1", false, "", stack.Input{
		Name: "Plain", Repository: "r", Branch: "b", Provider: new("GIT"),
	})
	if err != nil || plain.Slug != "custom-1" || plain.Space != f.acct.ULID ||
		plain.Vendor != "terraform" {
		t.Errorf("Create in the top space = %+v, %v", plain, err)
	}
	// A Terragrunt stack's useStateManagement decides over manageState
	// when it is set, and an update leaves the decision as it was made.
	for slug, c := range map[string]struct {
		config string
		manage bool
		want   bool
	}{
		"tg-off": {`{"terragrunt":{"useStateManagement":false}}`, true, false},
		"tg-on":  {`{"terragrunt":{"useStateManagement":true}}`, false, true},
		"tg-nil": {`{"terragrunt":{"useStateManagement":null}}`, true, true},
	} {
		in := input("Terragrunt " + slug)
		in.VendorConfig = json.RawMessage(c.config)
		st, err := f.svc.Create(ctx, f.admin, slug, c.manage, "", in)
		if err != nil || st.Vendor != "terragrunt" || st.ManagesState != c.want {
			t.Errorf("%s: created %+v, %v; want ManagesState %t", slug, st.Settings, err, c.want)
			continue
		}
		in.VendorConfig = json.RawMessage(`{"terragrunt":{"useStateManagement":` +
			strconv.FormatBool(!c.want) + `}}`)
		updated, err := f.svc.Update(ctx, f.admin, slug, kernel.Expect{}, in)
		if err != nil || updated.ManagesState != c.want {
			t.Errorf("%s: updated %+v, %v; want ManagesState %t", slug, updated.Settings, err, c.want)
		}
	}
	if _, err := f.svc.Create(
		ctx,
		f.admin,
		"",
		false,
		"",
		input("prod eu"),
	); !isSlugTaken(
		err,
		"prod-eu",
	) {
		t.Errorf("Create of a taken slug = %v", err)
	}
	if got := pointers(t, func() error {
		_, err := f.svc.Create(ctx, f.admin, "Not A Slug", false, "", input("x"))
		return err
	}()); !reflect.DeepEqual(got, []string{"/slug"}) {
		t.Errorf("a bad slug's pointers = %v", got)
	}
	bad := stack.Input{
		Name: "!!!", WorkerPool: new("wp"), VCSIntegration: new("vcs"),
		VendorConfig:     json.RawMessage(`{"terraform":{"version":"1.x"},"opentofu":{}}`),
		TerraformVersion: new("latest"),
	}
	want := []string{
		"/input/name", "/input/repository", "/input/branch",
		"/input/terraformVersion", "/input/vendorConfig",
		"/input/vendorConfig/terraform/version",
	}
	if got := pointers(t, func() error {
		_, err := f.svc.Create(ctx, f.admin, "", false, "", bad)
		return err
	}()); !reflect.DeepEqual(got, want) {
		t.Errorf("a bad input's pointers = %v, want %v", got, want)
	}
	for _, space := range []string{"hidden", "nowhere"} {
		in := input("Elsewhere")
		in.Space = space
		if _, err := f.svc.Create(ctx, f.admin, "", false, "", in); !isNoSpace(err, space) {
			t.Errorf("Create in %s = %v", space, err)
		}
	}
}

func isSlugTaken(err error, slug string) bool {
	t, ok := errors.AsType[*stack.SlugTaken](err)
	return ok && t.Slug == slug
}

func isNoSpace(err error, slug string) bool {
	s, ok := errors.AsType[*stack.SpaceError](err)
	return ok && s.Slug == slug
}

// TestAccServiceReads reads a stack for other domains and for the
// access domain's middleware.
func TestAccServiceReads(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	st, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Get(ctx, f.acct, st.ID); err != nil || got != st.Stack {
		t.Errorf("Get = %+v, %v", got, err)
	}
	if got, err := f.svc.Settings(ctx, f.acct, st.ID); err != nil || got.Name != "Infra" {
		t.Errorf("Settings = %+v, %v", got, err)
	}
	if got, err := f.svc.BySlug(ctx, f.acct, "infra"); err != nil || got != st.Stack {
		t.Errorf("BySlug = %+v, %v", got, err)
	}
	if _, err := f.svc.BySlug(ctx, f.acct, "nope"); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("BySlug a missing stack = %v", err)
	}
	if got, err := f.svc.ByIDs(ctx, f.acct, []kernel.ULID{st.ID}); err != nil ||
		got[st.ID] != st.Stack {
		t.Errorf("ByIDs = %+v, %v", got, err)
	}
	if got, err := f.svc.ByIDs(ctx, f.acct, nil); err != nil || len(got) != 0 {
		t.Errorf("ByIDs of none = %+v, %v", got, err)
	}
	if got, err := f.svc.SpaceOf(ctx, f.acct, "infra"); err != nil || got != f.team {
		t.Errorf("SpaceOf = %v, %v", got, err)
	}
	if _, err := f.svc.SpaceOf(ctx, f.acct, "nope"); !errors.Is(err, accessapi.ErrNoSubject) {
		t.Errorf("SpaceOf a missing stack = %v", err)
	}
	got, err := f.svc.ByRepository(ctx, f.acct, nil, "infra", "main")
	if err != nil || !reflect.DeepEqual(got, []stacksapi.Stack{st.Stack}) {
		t.Errorf("ByRepository = %+v, %v", got, err)
	}
	if got, err := f.svc.ByRepository(
		ctx,
		f.acct,
		&f.team,
		"infra",
		"main",
	); err != nil ||
		len(got) != 0 {
		t.Errorf("ByRepository through an integration = %+v, %v", got, err)
	}
	err = tx.Do(ctx, f.db, tx.Options{}, func(ctx context.Context) error {
		s, err := f.svc.LockForRun(ctx, f.acct, st.ID)
		if err == nil && s.Slug != "infra" {
			t.Errorf("LockForRun = %+v", s)
		}
		return err
	})
	if err != nil {
		t.Errorf("LockForRun = %v", err)
	}
	if _, err := f.svc.Settings(
		ctx,
		f.acct,
		kernel.NewULID(),
	); !errors.Is(
		err,
		stacksapi.ErrNotFound,
	) {
		t.Errorf("Settings of a missing stack = %v", err)
	}
	if used, err := f.svc.SpaceInUse(ctx, f.acct, f.team); err != nil || !used {
		t.Errorf("SpaceInUse = %v, %v", used, err)
	}
	if lost, err := f.svc.LostOnMove(ctx, accessapi.SpaceMove{}); err != nil || lost != nil {
		t.Errorf("LostOnMove = %v, %v", lost, err)
	}
	other := f.writer
	other.AccountID = kernel.NewAccountID()
	for name, c := range map[string]struct {
		p    kernel.Principal
		want int
	}{
		"the admin":                  {f.admin, 1},
		"the reader of its space":    {f.reader, 1},
		"another account's caller":   {other, 0},
		"a caller who may read none": {kernel.Principal{AccountID: f.acct}, 0},
	} {
		res, err := f.svc.Search(ctx, c.p, search.Input{})
		if err != nil || len(res.Edges) != c.want {
			t.Errorf("Search as %s = %d stacks, %v; want %d", name, len(res.Edges), err, c.want)
		}
	}
}

// TestAccServiceUpdate replaces a stack's settings, moves it only where
// the caller may create stacks, and reslugs it from its name.
func TestAccServiceUpdate(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	st, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, f.admin, "", false, "", input("Renamed")); err != nil {
		t.Fatal(err)
	}
	in := input("Renamed")
	in.Labels = []string{"x"}
	in.Autodeploy = new(true)
	got, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in)
	if err != nil || got.Name != "Renamed" || got.Slug != "infra" || !got.Autodeploy ||
		!reflect.DeepEqual(got.Labels, []string{"x"}) || got.Version != 2 {
		t.Errorf("Update = %+v, %v", got, err)
	}
	if _, err := f.svc.Update(
		ctx, f.admin, "infra", kernel.ExpectVersions(st.Version), in,
	); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("an Update of a stale version = %v", err)
	}
	if again, err := f.svc.Update(
		ctx, f.admin, "infra", kernel.ExpectVersions(got.Version), in,
	); err != nil || again.Version != got.Version+1 {
		t.Errorf("an Update of the version read = %+v, %v", again, err)
	}
	labels := in
	labels.Labels = []string{"Prod", "prod", " edge", "Prod"}
	if got := pointers(t, func() error {
		_, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, labels)
		return err
	}()); !reflect.DeepEqual(got, []string{"/labels/2", "/labels/3"}) {
		t.Errorf("refused labels name %v", got)
	}
	if _, err := f.svc.Reslug(ctx, f.admin, "infra"); !isSlugTaken(err, "renamed") {
		t.Errorf("Reslug to a taken slug = %v", err)
	}
	in.Name = "Infra Two"
	if _, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Reslug(ctx, f.admin, "infra"); err != nil || got.Slug != "infra-two" {
		t.Errorf("Reslug = %+v, %v", got, err)
	}
	if _, err := f.svc.Stack(ctx, f.acct, "infra"); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("the old slug reads %v", err)
	}
	moved := input("Infra Two")
	moved.Space = ""
	var denied *stack.Denied
	if _, err := f.svc.Update(
		ctx,
		f.writer,
		"infra-two",
		kernel.Expect{},
		moved,
	); !isNoSpace(
		err,
		"",
	) {
		t.Errorf("a move to a space the writer cannot read = %v", err)
	}
	f2 := moved
	f2.Space = "team"
	if _, err := f.svc.Update(ctx, f.writer, "infra-two", kernel.Expect{}, f2); err != nil {
		t.Errorf("an update in place by the writer = %v", err)
	}
	if _, err := f.svc.Update(
		ctx,
		f.reader,
		"infra-two",
		kernel.Expect{},
		moved,
	); !isNoSpace(
		err,
		"",
	) {
		t.Errorf("a move by the reader = %v", err)
	}
	f.authzGrant(f.writer, f.acct.ULID, accessapi.ActionSpaceRead)
	if _, err := f.svc.Update(
		ctx,
		f.writer,
		"infra-two",
		kernel.Expect{},
		moved,
	); !errors.As(
		err,
		&denied,
	) ||
		denied.Action != accessapi.ActionStackCreate {
		t.Errorf("a move without STACK_CREATE there = %v", err)
	}
	if got, err := f.svc.Update(
		ctx,
		f.admin,
		"infra-two",
		kernel.Expect{},
		moved,
	); err != nil ||
		got.Space != f.acct.ULID {
		t.Errorf("a move by the admin = %+v, %v", got, err)
	}
	if _, err := f.svc.Update(
		ctx,
		f.admin,
		"infra-two",
		kernel.Expect{},
		stack.Input{},
	); err == nil {
		t.Error("an empty input was accepted")
	}
	if _, err := f.svc.Update(
		ctx,
		f.admin,
		"gone",
		kernel.Expect{},
		input("x"),
	); !errors.Is(
		err,
		stacksapi.ErrNotFound,
	) {
		t.Errorf("Update of a missing stack = %v", err)
	}
	want := []string{
		stacksapi.ChangeCreated, stacksapi.ChangeUpdated, stacksapi.ChangeUpdated,
		stacksapi.ChangeUpdated, stacksapi.ChangeReslugged, stacksapi.ChangeUpdated,
		stacksapi.ChangeUpdated,
	}
	if c := f.changes(t, st.ID); !reflect.DeepEqual(c, want) {
		t.Errorf("events %v, want %v", c, want)
	}
}

// TestAccServiceOIDCAudiences keeps a stack's OIDC audiences in the order
// it names them, clears them on an update that omits them, and refuses
// an empty, too long, non-ASCII, whitespace or repeated audience and
// each one past five, naming the entry.
func TestAccServiceOIDCAudiences(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	if _, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra")); err != nil {
		t.Fatal(err)
	}
	audiences := input("Infra")
	audiences.OIDCAudiences = []string{"vault", "sts.amazonaws.com"}
	if got, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, audiences); err != nil ||
		!reflect.DeepEqual(got.OIDCAudiences, []string{"vault", "sts.amazonaws.com"}) {
		t.Errorf("Update with audiences = %+v, %v", got, err)
	}
	if got, err := f.svc.Stack(ctx, f.acct, "infra"); err != nil ||
		!reflect.DeepEqual(got.OIDCAudiences, []string{"vault", "sts.amazonaws.com"}) {
		t.Errorf("audiences read back %v, %v", got.OIDCAudiences, err)
	}
	if got, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, input("Infra")); err != nil ||
		got.OIDCAudiences == nil || len(got.OIDCAudiences) != 0 {
		t.Errorf("an Update that omits audiences = %v, %v", got.OIDCAudiences, err)
	}
	audiences.OIDCAudiences = []string{
		"a", "", "with space", strings.Repeat("x", 256), "a", "té", "b", "c",
	}
	if got := pointers(t, func() error {
		_, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, audiences)
		return err
	}()); !reflect.DeepEqual(got, []string{
		"/oidcAudiences/1", "/oidcAudiences/2", "/oidcAudiences/3", "/oidcAudiences/4",
		"/oidcAudiences/5", "/oidcAudiences/6", "/oidcAudiences/7",
	}) {
		t.Errorf("refused audiences name %v", got)
	}
}

// authzGrant lets p perform action in space too.
func (f fixture) authzGrant(p kernel.Principal, space kernel.ULID, action accessapi.Action) {
	az := f.authz
	if az[p.Caller()] == nil {
		az[p.Caller()] = map[kernel.ULID][]accessapi.Action{}
	}
	az[p.Caller()][space] = append(az[p.Caller()][space], action)
}

// TestAccServiceLocks checks that a lock is its holder's: another
// caller's lock is refused, the holder unlocks without force and anyone
// else needs STACK_UNLOCK_FORCE.
func TestAccServiceLocks(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	if _, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra")); err != nil {
		t.Fatal(err)
	}
	st, err := f.svc.Lock(ctx, f.writer, "infra", "deploying")
	if err != nil || st.Lock == nil || st.Lock.By != "writer" || st.Lock.Note != "deploying" ||
		!st.Lock.At.Equal(time.Unix(1_800_000_000, 0)) {
		t.Fatalf("Lock = %+v, %v", st.Lock, err)
	}
	var locked *stack.Locked
	if _, err := f.svc.Lock(
		ctx,
		f.admin,
		"infra",
		"",
	); !errors.As(err, &locked) ||
		locked.By != "writer" {
		t.Errorf("a second caller's lock = %v", err)
	}
	if st, err := f.svc.Lock(
		ctx,
		f.writer,
		"infra",
		"still",
	); err != nil ||
		st.Lock.Note != "still" {
		t.Errorf("the holder's relock = %+v, %v", st.Lock, err)
	}
	var denied *stack.Denied
	if _, err := f.svc.Unlock(ctx, f.reader, "infra"); !errors.As(err, &denied) ||
		denied.Action != accessapi.ActionStackUnlockForce {
		t.Errorf("another caller's unlock without force = %v", err)
	}
	if st, err := f.svc.Unlock(ctx, f.writer, "infra"); err != nil || st.Lock != nil {
		t.Errorf("the holder's unlock = %+v, %v", st.Lock, err)
	}
	if st, err := f.svc.Unlock(
		ctx,
		f.writer,
		"infra",
	); err != nil || st.Lock != nil ||
		st.Version != 4 {
		t.Errorf("unlocking an unlocked stack = %+v, %v", st, err)
	}
	if _, err := f.svc.Lock(ctx, f.writer, "infra", ""); err != nil {
		t.Fatal(err)
	}
	if st, err := f.svc.Unlock(ctx, f.admin, "infra"); err != nil || st.Lock != nil {
		t.Errorf("a forced unlock = %+v, %v", st.Lock, err)
	}
	var none kernel.Principal
	none.AccountID, none.ActorID = f.acct, kernel.NewULID()
	none.Source, none.Identity = "api", none.ActorID.String()
	if _, err := f.svc.Lock(ctx, none, "infra", ""); err != nil {
		t.Fatal(err)
	}
	if st, err := f.svc.Stack(
		ctx,
		f.acct,
		"infra",
	); err != nil ||
		st.Lock.By != none.ActorID.String() {
		t.Errorf("a lock by a caller with no login shows %+v, %v", st.Lock, err)
	}
}

// TestAccServiceStateChanges disables, enables, stars and deletes a
// stack, refusing to delete one protected from deletion.
func TestAccServiceStateChanges(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	in := input("Infra")
	in.ProtectFromDeletion = new(true)
	st, err := f.svc.Create(ctx, f.admin, "", false, "", in)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.SetDisabled(ctx, f.admin, "infra", true); err != nil || !got.Disabled {
		t.Errorf("SetDisabled(true) = %+v, %v", got, err)
	}
	if got, err := f.svc.SetDisabled(ctx, f.admin, "infra", false); err != nil || got.Disabled {
		t.Errorf("SetDisabled(false) = %+v, %v", got, err)
	}
	if _, err := f.svc.SetStar(ctx, f.reader, "infra", true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		p    kernel.Principal
		want bool
	}{{f.reader, true}, {f.admin, false}} {
		if got, err := f.svc.Starred(
			ctx,
			c.p,
			[]stack.Stack{st},
		); err != nil ||
			got[st.ID] != c.want {
			t.Errorf("Starred for %s = %v, %v", c.p.Login, got, err)
		}
	}
	if _, err := f.svc.SetStar(ctx, f.reader, "infra", false); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Starred(ctx, f.reader, []stack.Stack{st}); err != nil || got[st.ID] {
		t.Errorf("Starred after unstarring = %v, %v", got, err)
	}
	if _, err := f.svc.SetStar(
		ctx,
		f.reader,
		"nope",
		true,
	); !errors.Is(
		err,
		stacksapi.ErrNotFound,
	) {
		t.Errorf("SetStar of a missing stack = %v", err)
	}
	if got := pointers(t, func() error {
		_, err := f.svc.Delete(ctx, f.admin, "infra", kernel.Expect{}, false)
		return err
	}()); len(got) != 0 {
		t.Errorf("a protected stack's delete names %v", got)
	}
	in.ProtectFromDeletion = nil
	if _, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Delete(
		ctx, f.admin, "infra", kernel.ExpectVersions(st.Version), false,
	); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a Delete of a stale version = %v", err)
	}
	if got, err := f.svc.Delete(
		ctx,
		f.admin,
		"infra",
		kernel.ExpectAny(),
		false,
	); err != nil ||
		got.ID != st.ID {
		t.Errorf("Delete = %+v, %v", got, err)
	}
	if _, err := f.svc.Delete(
		ctx,
		f.admin,
		"infra",
		kernel.Expect{},
		false,
	); !errors.Is(
		err,
		stacksapi.ErrNotFound,
	) {
		t.Errorf("a second Delete = %v", err)
	}
	if used, err := f.svc.SpaceInUse(ctx, f.acct, f.team); err != nil || used {
		t.Errorf("SpaceInUse after the delete = %v, %v", used, err)
	}
	want := []string{
		stacksapi.ChangeCreated, stacksapi.ChangeDisabled, stacksapi.ChangeEnabled,
		stacksapi.ChangeUpdated, stacksapi.ChangeDeleted,
	}
	if c := f.changes(t, st.ID); !reflect.DeepEqual(c, want) {
		t.Errorf("events %v, want %v", c, want)
	}
}

// sources resolves refs from heads, by ref, and answers err for any other;
// ErrRefNotFound for a ref it lacks.
type sources struct {
	heads map[string]stacksapi.Commit
	err   error
}

func (s sources) Resolve(_ context.Context, _ kernel.AccountID, _ kernel.ULID, ref string) (stacksapi.Commit, error) {
	if s.err != nil {
		return stacksapi.Commit{}, s.err
	}
	c, ok := s.heads[ref]
	if !ok {
		return stacksapi.Commit{}, stacksapi.ErrRefNotFound
	}
	return c, nil
}

// TestAccServiceTracked syncs and sets a stack's tracked commit, which
// changes neither its version nor its events, refuses a branch or commit
// the repository lacks, keeps a provider's unavailability, and marks the
// events of writes that give or change the stack's source.
func TestAccServiceTracked(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	st, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SyncCommit(ctx, f.writer, "infra"); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("SyncCommit with no sources bound = %v", err)
	}
	at := time.Unix(1_700_000_000, 0).UTC()
	head := stacksapi.Commit{Hash: "bbb", Message: "head", AuthorName: "Ada", Timestamp: at}
	old := stacksapi.Commit{Hash: "aaa", Message: "old", AuthorName: "Ada", Timestamp: at}
	f.svc.BindSources(sources{heads: map[string]stacksapi.Commit{"main": head, "aaa": old}})
	got, err := f.svc.SyncCommit(ctx, f.writer, "infra")
	if err != nil || *got.TrackedCommit != head || *got.TrackedBranchHead != head ||
		got.TrackedCommitSetBy != "infraweave" || got.Version != st.Version {
		t.Fatalf("SyncCommit = %+v, %v", got, err)
	}
	got, err = f.svc.SetCurrentCommit(ctx, f.writer, "infra", "aaa")
	if err != nil || *got.TrackedCommit != old || *got.TrackedBranchHead != head ||
		got.TrackedCommitSetBy != "writer" {
		t.Fatalf("SetCurrentCommit = %+v, %v", got, err)
	}
	read, err := f.svc.Settings(ctx, f.acct, st.ID)
	if err != nil || *read.TrackedCommit != old || *read.TrackedBranchHead != head ||
		read.TrackedCommitSetBy != "writer" || read.Version != st.Version {
		t.Errorf("Settings after the set = %+v, %v", read, err)
	}
	if got := pointers(t, func() error {
		_, err := f.svc.SetCurrentCommit(ctx, f.writer, "infra", "ccc")
		return err
	}()); len(got) != 1 || got[0] != "/sha" {
		t.Errorf("an unknown commit's pointers = %v", got)
	}
	in := input("Infra")
	in.Branch = "gone"
	if _, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in); err != nil {
		t.Fatal(err)
	}
	if got := pointers(t, func() error {
		_, err := f.svc.SyncCommit(ctx, f.writer, "infra")
		return err
	}()); len(got) != 0 {
		t.Errorf("an unknown branch's pointers = %v", got)
	}
	if _, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in); err != nil {
		t.Fatal(err)
	}
	f.svc.BindSources(sources{err: kernel.ErrUnavailable})
	for name, call := range map[string]func() error{
		"SyncCommit": func() error { _, err := f.svc.SyncCommit(ctx, f.writer, "infra"); return err },
		"SetCurrentCommit": func() error {
			_, err := f.svc.SetCurrentCommit(ctx, f.writer, "infra", "aaa")
			return err
		},
	} {
		if err := call(); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s with the provider down = %v", name, err)
		}
	}
	f.svc.BindSources(sources{heads: map[string]stacksapi.Commit{"gone": head}})
	if _, err := f.svc.SetCurrentCommit(ctx, f.writer, "infra", "aaa"); err == nil {
		t.Error("SetCurrentCommit of a commit the repository lacks succeeded")
	}
	if _, err := f.svc.SyncCommit(ctx, f.writer, "nope"); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("SyncCommit of a missing stack = %v", err)
	}
	if err := f.svc.SetTracked(ctx, f.acct, kernel.NewULID(), &head, nil, ""); !errors.Is(
		err, stacksapi.ErrNotFound) {
		t.Errorf("SetTracked of a missing stack = %v", err)
	}
	rows, err := f.db.Query(ctx, `SELECT coalesce((document->>'source')::boolean, false)
		FROM events WHERE account_id = $1 AND kind = $2 AND subject_id = $3 ORDER BY sequence`,
		f.acct, stacksapi.ChangedKind, st.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	var marked []bool
	for rows.Next() {
		var b bool
		if err := rows.Scan(&b); err != nil {
			t.Fatal(err)
		}
		marked = append(marked, b)
	}
	if !slices.Equal(marked, []bool{true, true, false}) {
		t.Errorf("the events' source marks = %v, want the create's and the branch change's", marked)
	}
}

// integrations binds only bound, of provider GITLAB, and fails with err
// when it is set.
type integrations struct {
	bound            kernel.ULID
	err              error
	provider         string
	defaultAvailable bool
}

func (i integrations) DefaultAvailable(context.Context, kernel.AccountID, string) (bool, error) {
	return i.defaultAvailable, i.err
}

func (i integrations) Bindable(_ context.Context, _ kernel.AccountID, _ kernel.ULID, provider string, id kernel.ULID) error {
	providerMatches := provider == "GITLAB"
	if i.provider != "" {
		providerMatches = provider == i.provider || i.provider == "GITHUB_ENTERPRISE" && provider == "GITHUB"
	}
	switch {
	case i.err != nil:
		return i.err
	case id != i.bound || !providerMatches:
		return stacksapi.ErrNoIntegration
	}
	return nil
}

// TestAccServiceIntegration checks that a stack binds only an integration
// the vcs domain allows, refused at vcsIntegrationId otherwise, and none
// before one is bound; that detaching forgets the integration and
// refuses the commit operations as *stack.Detached without moving the
// version; and that a write giving the stack a source again clears it.
func TestAccServiceIntegration(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	bound := kernel.NewULID()
	in := input("Infra")
	in.Provider, in.VCSIntegration = new("GITLAB"), new(bound.String())
	refused := func(name string, call func() error, pointer string) {
		t.Helper()
		if got := pointers(t, call()); len(got) != 1 || got[0] != pointer {
			t.Errorf("%s's pointers = %v", name, got)
		}
	}
	create := func() error { _, err := f.svc.Create(ctx, f.admin, "", false, "", in); return err }
	refused("a create with none bound", create, "/input/vcsIntegrationId")
	f.svc.BindIntegrations(integrations{bound: bound})
	st, err := f.svc.Create(ctx, f.admin, "", false, "", in)
	if err != nil || st.VCSIntegration == nil || *st.VCSIntegration != bound {
		t.Fatalf("Create = %+v, %v", st, err)
	}
	other := in
	other.VCSIntegration = new("not-a-ulid")
	refused("an update naming a bad ID", func() error {
		_, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, other)
		return err
	}, "/vcsIntegrationId")
	other.VCSIntegration = new(kernel.NewULID().String())
	refused("an update naming another", func() error {
		_, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, other)
		return err
	}, "/vcsIntegrationId")
	f.svc.BindIntegrations(integrations{err: kernel.ErrUnavailable})
	if _, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in); !errors.Is(
		err, kernel.ErrUnavailable) {
		t.Errorf("Update with the vcs domain down = %v", err)
	}
	f.svc.BindIntegrations(integrations{bound: bound})
	if err := f.svc.DetachVCS(ctx, f.acct, bound); err != nil {
		t.Fatal(err)
	}
	read, err := f.svc.Settings(ctx, f.acct, st.ID)
	if err != nil || !read.VCSDetached || read.VCSIntegration != nil || read.Version != st.Version {
		t.Fatalf("Settings after the detach = %+v, %v", read, err)
	}
	f.svc.BindSources(sources{heads: map[string]stacksapi.Commit{"main": {Hash: "aaa"}}})
	if _, err := f.svc.SyncCommit(ctx, f.writer, "infra"); !isDetached(err) {
		t.Errorf("SyncCommit of a detached stack = %v", err)
	}
	if _, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in); err != nil {
		t.Fatal(err)
	}
	if read, err = f.svc.Settings(ctx, f.acct, st.ID); err != nil || read.VCSDetached {
		t.Errorf("Settings after the rebind = %+v, %v", read, err)
	}
}

// pools holds each pool for the one space reach names for it, failing
// every hold when err is set.
type pools struct {
	reach map[kernel.ULID]kernel.ULID
	err   error
}

func (p *pools) Hold(_ context.Context, _ kernel.AccountID, space, id kernel.ULID) error {
	switch {
	case p.err != nil:
		return p.err
	case p.reach[id] != space:
		return workersapi.ErrNoPool
	}
	return nil
}

// TestAccServicePool checks that a stack keeps a worker pool its space
// reaches, refused at workerPool otherwise, and that PoolInUse lists the
// stacks naming a pool.
func TestAccServicePool(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	wp := kernel.NewULID()
	f.pools.reach[wp] = f.team
	in := input("Infra")
	in.Space, in.WorkerPool = "team", new(wp.String())
	st, err := f.svc.Create(ctx, f.admin, "", false, "", in)
	if err != nil || st.WorkerPool == nil || *st.WorkerPool != wp {
		t.Fatalf("Create = %+v, %v", st, err)
	}
	read, err := f.svc.Settings(ctx, f.acct, st.ID)
	if err != nil || read.WorkerPool == nil || *read.WorkerPool != wp {
		t.Errorf("Settings = %+v, %v", read, err)
	}
	uses, err := f.svc.PoolInUse(ctx, f.acct, wp)
	if err != nil || !slices.Equal(uses, []workersapi.PoolUse{{Stack: "infra", Space: f.team}}) {
		t.Errorf("PoolInUse = %v, %v", uses, err)
	}
	for name, id := range map[string]string{
		"a bad ID": "not-a-ulid", "a pool out of reach": kernel.NewULID().String(),
	} {
		other := in
		other.WorkerPool = new(id)
		_, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, other)
		if got := pointers(t, err); len(got) != 1 || got[0] != "/workerPool" {
			t.Errorf("an update naming %s: %v", name, got)
		}
	}
	f.pools.err = kernel.ErrUnavailable
	if _, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in); !errors.Is(
		err, kernel.ErrUnavailable) {
		t.Errorf("Update with the workers domain down = %v", err)
	}
	f.pools.err = nil
	in.WorkerPool = nil
	if _, err := f.svc.Update(ctx, f.admin, "infra", kernel.Expect{}, in); err != nil {
		t.Fatal(err)
	}
	if uses, err := f.svc.PoolInUse(ctx, f.acct, wp); err != nil || len(uses) != 0 {
		t.Errorf("PoolInUse once the stack names none = %v, %v", uses, err)
	}
}

func isDetached(err error) bool {
	_, ok := errors.AsType[*stack.Detached](err)
	return ok
}
