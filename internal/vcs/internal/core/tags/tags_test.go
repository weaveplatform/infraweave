package tags

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

var errDown = errors.New("down")

type (
	database    struct{}
	transaction struct{ pgx.Tx }
)

func (database) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return transaction{}, nil }
func (transaction) Commit(context.Context) error                        { return nil }
func (transaction) Rollback(context.Context) error                      { return nil }

type row struct {
	tags     []string
	revision int64
	listed   bool
	due      time.Time
}

// memory is a Store over a map; fail is the operation that fails.
type memory struct {
	rows     map[Key]*row
	refs     []IntegrationRef
	fail     string
	bindings []Binding
}

func (m *memory) err(op string) error {
	if m.fail == op {
		return errDown
	}
	return nil
}

func (m *memory) UseTags(_ context.Context, k Key, due time.Time) (bool, error) {
	if m.rows[k] == nil {
		m.rows[k] = &row{}
	}
	if !m.rows[k].listed {
		m.rows[k].due = due
	}
	return !m.rows[k].listed, m.err("use")
}

func (m *memory) HeldTags(_ context.Context, k Key) ([]string, int64, bool, error) {
	r := m.rows[k]
	if r == nil {
		return nil, 0, false, m.err("held")
	}
	return r.tags, r.revision, true, m.err("held")
}

func (m *memory) PutTags(_ context.Context, k Key, revision int64, tags []string, _, due time.Time) (bool, error) {
	r := m.rows[k]
	if r == nil || r.revision != revision || m.fail == "put" {
		return false, m.err("put")
	}
	r.tags, r.listed, r.due = tags, true, due
	return true, nil
}

func (m *memory) PushTag(_ context.Context, k Key, tag string, deleted bool, bound int) (int, bool, error) {
	r := m.rows[k]
	if r == nil {
		return 0, false, m.err("push")
	}
	r.revision++
	r.tags = slices.DeleteFunc(slices.Clone(r.tags), func(s string) bool { return s == tag })
	if !deleted {
		r.tags = append([]string{tag}, r.tags...)
	}
	r.tags = r.tags[:min(len(r.tags), bound)]
	return len(r.tags), true, m.err("push")
}

func (m *memory) CopyTags(_ context.Context, k Key, to stacksapi.VCSRepository) (bool, error) {
	r := m.rows[k]
	if r == nil {
		return false, m.err("copy")
	}
	copied := *r
	m.rows[Key{Account: k.Account, Integration: k.Integration, Namespace: to.Namespace, Name: to.Name}] = &copied
	return !r.listed, m.err("copy")
}

func (m *memory) TagRepositories(_ context.Context, acct kernel.AccountID, id kernel.ULID) ([]Repository, error) {
	var out []Repository
	for k, r := range m.rows {
		if k.Account == acct && k.Integration == id {
			out = append(out, Repository{Namespace: k.Namespace, Name: k.Name, Listed: r.listed, DueAt: r.due})
		}
	}
	return out, m.err("repositories")
}

func (m *memory) DueTags(_ context.Context, k Key, due time.Time) error {
	m.rows[k].due = due
	return m.err("due")
}

func (m *memory) DropTags(_ context.Context, k Key) error {
	delete(m.rows, k)
	return m.err("drop")
}

func (m *memory) TagIntegrations(_ context.Context, _ kernel.ULID, limit int) ([]IntegrationRef, error) {
	return m.refs[:min(limit, len(m.refs))], m.err("integrations")
}

func (m *memory) TagsOf(_ context.Context, _ kernel.AccountID, bindings []Binding) (map[kernel.ULID][]string, error) {
	m.bindings = bindings
	return map[kernel.ULID][]string{bindings[0].ID: {"v1"}}, m.err("of")
}

type jobs struct {
	kinds     []queue.Kind
	payloads  []any
	completed int
	fail      bool
}

func (j *jobs) EnqueueTx(_ context.Context, k queue.Kind, payload any, _ ...queue.Option) (int64, error) {
	if j.fail {
		return 0, errDown
	}
	j.kinds, j.payloads = append(j.kinds, k), append(j.payloads, payload)
	return 1, nil
}

func (j *jobs) CompleteTx(context.Context, queue.Job) error { j.completed++; return nil }

// listed are the repositories whose listings were queued, in order.
func (j *jobs) listed() []string {
	var out []string
	for _, p := range j.payloads {
		if k, ok := p.(Key); ok {
			out = append(out, k.Name)
		}
	}
	return out
}

type integrations struct {
	provider      string
	gone, closed  bool
	useErr, evErr error
}

func (i *integrations) EventUse(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Use, bool, error) {
	return stacksapi.Use{Integration: id, Provider: i.provider, Default: true, Aliases: []string{"ALIAS"}}, !i.gone, i.evErr
}

func (i *integrations) Use(_ context.Context, _ kernel.AccountID, provider string, id *kernel.ULID) (port.Integration, bool, error) {
	return port.Integration{ID: *id, Provider: provider}, !i.closed, i.useErr
}

type tagger struct {
	tags   []port.Tag
	err    error
	during func()
	calls  int
}

func (g *tagger) Tags(_ context.Context, _ port.Repository, limit int) ([]port.Tag, error) {
	g.calls++
	if g.during != nil {
		g.during()
	}
	return g.tags[:min(limit, len(g.tags))], g.err
}

type stacks struct {
	stacksapi.Stacks
	repos []stacksapi.VCSRepository
	err   error
}

func (s *stacks) VCSRepositories(context.Context, kernel.AccountID, stacksapi.Use) ([]stacksapi.VCSRepository, error) {
	return s.repos, s.err
}

type modules struct {
	registryapi.Modules
	users    []registryapi.IntegrationUser
	defaults []string
	err      error
}

func (m *modules) UsersOfIntegration(_ context.Context, _ kernel.AccountID, _ kernel.ULID, defaults []string) ([]registryapi.IntegrationUser, error) {
	m.defaults = defaults
	return m.users, m.err
}

type world struct {
	s       *Service
	store   *memory
	jobs    *jobs
	in      *integrations
	tagger  *tagger
	stacks  *stacks
	modules *modules
	now     time.Time
	k       Key
}

func newWorld() *world {
	w := &world{
		store: &memory{rows: map[Key]*row{}}, jobs: &jobs{}, in: &integrations{provider: "GITLAB"}, tagger: &tagger{},
		stacks: &stacks{}, modules: &modules{}, now: time.Unix(1800000000, 0),
		k: Key{Account: kernel.NewAccountID(), Integration: kernel.NewULID(), Namespace: "acme", Name: "infra"},
	}
	w.s = New(Deps{
		DB: database{}, Store: w.store, Jobs: w.jobs, Integrations: w.in, Stacks: w.stacks, Modules: w.modules,
		Providers: map[string]port.Tagger{"GITLAB": w.tagger}, Now: func() time.Time { return w.now },
	})
	return w
}

func (w *world) repo(provider string) port.Repository {
	return port.Repository{Namespace: w.k.Namespace, Name: w.k.Name, Integration: &port.Integration{ID: w.k.Integration, Provider: provider}}
}

func (w *world) list(t *testing.T) error {
	t.Helper()
	payload, err := json.Marshal(w.k)
	if err != nil {
		t.Fatal(err)
	}
	return w.s.Listed(t.Context(), queue.Job{Payload: payload})
}

func (w *world) held() []string { return w.store.rows[w.k].tags }

func isSnoozed(err error) bool   { return err != nil && strings.HasPrefix(err.Error(), "snoozed for") }
func isPermanent(err error) bool { return fmt.Sprintf("%T", err) == "queue.permanent" }

func TestUnitUseQueuesOneListingWithoutAProviderCall(t *testing.T) {
	w := newWorld()
	for _, repo := range []port.Repository{{URL: "https://git.example/infra.git"}, w.repo("GIT")} {
		if err := w.s.Use(t.Context(), w.k.Account, repo); err != nil || len(w.store.rows) != 0 {
			t.Fatalf("a repository with no tags kept = %v, %v", err, w.store.rows)
		}
	}
	if err := w.s.Use(t.Context(), w.k.Account, w.repo("GITLAB")); err != nil || !slices.Equal(w.jobs.listed(), []string{"infra"}) || w.tagger.calls != 0 {
		t.Fatalf("first use = %v, queued %v, %d provider calls", err, w.jobs.listed(), w.tagger.calls)
	}
	w.tagger.tags = []port.Tag{{Name: "a", Commit: "1"}, {Name: "b", Commit: "1"}}
	if err := w.list(t); err != nil || !slices.Equal(w.held(), []string{"b", "a"}) {
		t.Fatalf("listed = %v, %v", w.held(), err)
	}
	if err := w.s.Use(t.Context(), w.k.Account, w.repo("GITLAB")); err != nil || len(w.jobs.listed()) != 1 {
		t.Errorf("a later use of a listed repository = %v, queued %v", err, w.jobs.listed())
	}
	w.store.fail = "use"
	if err := w.s.Use(t.Context(), w.k.Account, w.repo("GITLAB")); !errors.Is(err, errDown) {
		t.Errorf("a failing store = %v", err)
	}
}

func TestUnitPushesAndDeletionsKeepTheList(t *testing.T) {
	w := newWorld()
	if err := w.s.Pushed(t.Context(), w.k, "v1", false); err != nil || len(w.store.rows) != 0 {
		t.Fatalf("a tag of a repository nothing uses = %v, %v", err, w.store.rows)
	}
	w.store.rows[w.k] = &row{listed: true, tags: []string{"v1"}}
	for _, step := range []struct {
		tag     string
		deleted bool
		want    []string
	}{{"v2", false, []string{"v2", "v1"}}, {"v2", false, []string{"v2", "v1"}}, {"v1", true, []string{"v2"}}, {"v0", true, []string{"v2"}}} {
		if err := w.s.Pushed(t.Context(), w.k, step.tag, step.deleted); err != nil || !slices.Equal(w.held(), step.want) {
			t.Errorf("after %+v = %v, %v", step, w.held(), err)
		}
	}
	if len(w.jobs.listed()) != 0 {
		t.Errorf("a short list listed again: %v", w.jobs.listed())
	}
	for i := range Bound {
		if err := w.s.Pushed(t.Context(), w.k, fmt.Sprintf("w%d", i), false); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.held()) != Bound || slices.Contains(w.held(), "v2") {
		t.Errorf("the list grew to %d", len(w.held()))
	}
	if err := w.s.Pushed(t.Context(), w.k, "w5", true); err != nil || !slices.Equal(w.jobs.listed(), []string{"infra"}) {
		t.Errorf("a deletion from a full list = %v, queued %v", err, w.jobs.listed())
	}
	w.store.fail = "push"
	if err := w.s.Pushed(t.Context(), w.k, "x", false); !errors.Is(err, errDown) {
		t.Errorf("a failing store = %v", err)
	}
}

func TestUnitListingYieldsToAWebhook(t *testing.T) {
	w := newWorld()
	w.store.rows[w.k] = &row{}
	w.tagger.tags = []port.Tag{{Name: "v1", Commit: "1"}}
	w.tagger.during = func() {
		w.tagger.during = nil
		if err := w.s.Pushed(t.Context(), w.k, "v2", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.list(t); !isSnoozed(err) || !slices.Equal(w.held(), []string{"v2"}) {
		t.Fatalf("a listing a push overtook = %v, %v", w.held(), err)
	}
	w.tagger.tags = []port.Tag{{Name: "v1", Commit: "2"}, {Name: "v2", Commit: "1"}, {Name: "v0", Commit: "0"}}
	if err := w.list(t); err != nil || !slices.Equal(w.held(), []string{"v1", "v2", "v0"}) {
		t.Errorf("the next listing = %v, %v", w.held(), err)
	}
}

func TestUnitListingFailures(t *testing.T) {
	limited := &port.RateLimited{Reset: time.Unix(1800000060, 0)}
	for name, tc := range map[string]struct {
		set  func(*world)
		want func(error) bool
	}{
		"unavailable":    {func(w *world) { w.tagger.err = errDown }, func(err error) bool { return errors.Is(err, errDown) && strings.Contains(err.Error(), "acme/infra") }},
		"rate limited":   {func(w *world) { w.tagger.err = limited }, func(err error) bool { return isSnoozed(err) && strings.Contains(err.Error(), "1m0s") }},
		"missing":        {func(w *world) { w.tagger.err = port.ErrNotFound }, isPermanent},
		"refused":        {func(w *world) { w.tagger.err = port.ErrCredential }, isPermanent},
		"no integration": {func(w *world) { w.in.gone = true }, func(err error) bool { return err == nil }},
		"closed":         {func(w *world) { w.in.closed = true }, func(err error) bool { return err == nil }},
		"provider":       {func(w *world) { w.in.provider = "GIT" }, func(err error) bool { return err == nil }},
		"binding":        {func(w *world) { w.in.evErr = errDown }, func(err error) bool { return errors.Is(err, errDown) }},
		"credential":     {func(w *world) { w.in.useErr = errDown }, func(err error) bool { return errors.Is(err, errDown) }},
		"held":           {func(w *world) { w.store.fail = "held" }, func(err error) bool { return errors.Is(err, errDown) }},
		"put":            {func(w *world) { w.store.fail = "put" }, func(err error) bool { return errors.Is(err, errDown) }},
	} {
		w := newWorld()
		w.store.rows[w.k] = &row{tags: []string{"v1"}}
		tc.set(w)
		if err := w.list(t); !tc.want(err) || !slices.Equal(w.held(), []string{"v1"}) {
			t.Errorf("%s: %v, held %v", name, err, w.held())
		}
	}
	w := newWorld()
	if err := w.list(t); err != nil || w.tagger.calls != 0 {
		t.Errorf("a repository no longer kept = %v, %d calls", err, w.tagger.calls)
	}
	if err := w.s.Listed(t.Context(), queue.Job{Payload: []byte("{")}); !isPermanent(err) {
		t.Errorf("an undecodable job = %v", err)
	}
}

func TestUnitMovedFollowsARename(t *testing.T) {
	w := newWorld()
	from, to := stacksapi.VCSRepository{Namespace: "acme", Name: "infra"}, stacksapi.VCSRepository{Namespace: "acme", Name: "renamed"}
	moved := Key{Account: w.k.Account, Integration: w.k.Integration, Namespace: "acme", Name: "renamed"}
	w.store.rows[w.k] = &row{listed: true, tags: []string{"v1"}}
	if err := w.s.Moved(t.Context(), w.k.Account, w.k.Integration, from, to); err != nil || !slices.Equal(w.store.rows[moved].tags, []string{"v1"}) || len(w.jobs.listed()) != 0 {
		t.Errorf("a listed repository's rename = %v, %v", err, w.store.rows[moved])
	}
	w.store.rows[w.k].listed = false
	if err := w.s.Moved(t.Context(), w.k.Account, w.k.Integration, from, to); err != nil || !slices.Equal(w.jobs.listed(), []string{"renamed"}) {
		t.Errorf("an unlisted repository's rename = %v, queued %v", err, w.jobs.listed())
	}
}

func TestUnitSweepListsWhatIsUsedAndDropsTheRest(t *testing.T) {
	w := newWorld()
	w.store.refs = []IntegrationRef{{Account: w.k.Account, ID: w.k.Integration}}
	w.stacks.repos = []stacksapi.VCSRepository{{Namespace: "acme", Name: "new"}, {Namespace: "acme", Name: "stale"}, {Namespace: "acme", Name: "fresh"}}
	w.modules.users = []registryapi.IntegrationUser{{Namespace: "acme", Repository: "module"}}
	key := func(name string) Key {
		return Key{Account: w.k.Account, Integration: w.k.Integration, Namespace: "acme", Name: name}
	}
	w.store.rows[key("stale")] = &row{listed: true, due: w.now.Add(-time.Minute)}
	w.store.rows[key("fresh")] = &row{listed: true, due: w.now.Add(time.Hour)}
	w.store.rows[key("unused")] = &row{listed: true, due: w.now.Add(time.Hour)}
	w.store.rows[key("writing")] = &row{due: w.now.Add(refresh)}
	if err := w.s.Swept(t.Context(), queue.Job{}); err != nil {
		t.Fatal(err)
	}
	if got := w.jobs.listed(); !slices.Equal(got, []string{"module", "new", "stale"}) {
		t.Errorf("queued %v, want the unlisted ones first and then the stale one", got)
	}
	if w.store.rows[key("unused")] != nil || w.store.rows[key("writing")] == nil {
		t.Error("the sweep kept an unused list, or dropped one whose module is being written")
	}
	if !slices.Equal(w.modules.defaults, []string{"GITLAB", "ALIAS"}) || w.jobs.completed != 1 {
		t.Errorf("defaults %v, completed %d", w.modules.defaults, w.jobs.completed)
	}
	if err := w.s.Swept(t.Context(), queue.Job{}); err != nil || len(w.jobs.listed()) != 3 {
		t.Errorf("a second sweep = %v, queued %v", err, w.jobs.listed())
	}
}

func TestUnitSweepIsBounded(t *testing.T) {
	w := newWorld()
	for range SweepIntegrations {
		w.store.refs = append(w.store.refs, IntegrationRef{Account: w.k.Account, ID: kernel.NewULID()})
	}
	for i := range SweepListings + 1 {
		w.stacks.repos = append(w.stacks.repos, stacksapi.VCSRepository{Namespace: "acme", Name: fmt.Sprintf("r%04d", i)})
	}
	if err := w.s.Swept(t.Context(), queue.Job{Payload: []byte(`{"after":"` + kernel.NewULID().String() + `"}`)}); err != nil {
		t.Fatal(err)
	}
	if got := len(w.jobs.listed()); got != SweepIntegrations*SweepListings {
		t.Errorf("queued %d listings", got)
	}
	if last := w.jobs.payloads[len(w.jobs.payloads)-1]; last != (cursor{After: w.store.refs[SweepIntegrations-1].ID}) {
		t.Errorf("the next page's job = %+v", last)
	}
}

func TestUnitSweepFailures(t *testing.T) {
	for name, set := range map[string]func(*world){
		"integrations": func(w *world) { w.store.fail = "integrations" }, "binding": func(w *world) { w.in.evErr = errDown },
		"repositories": func(w *world) { w.store.fail = "repositories" }, "stacks": func(w *world) { w.stacks.err = errDown },
		"modules": func(w *world) { w.modules.err = errDown }, "drop": func(w *world) { w.store.fail = "drop" },
		"use": func(w *world) { w.store.fail = "use" }, "due": func(w *world) { w.store.fail = "due" },
		"queue": func(w *world) { w.jobs.fail = true },
	} {
		w := newWorld()
		w.store.refs = []IntegrationRef{{Account: w.k.Account, ID: w.k.Integration}}
		w.stacks.repos = []stacksapi.VCSRepository{{Namespace: "acme", Name: "new"}}
		w.store.rows[w.k] = &row{listed: true, due: w.now}
		set(w)
		if err := w.s.Swept(t.Context(), queue.Job{}); !errors.Is(err, errDown) || w.jobs.completed != 0 {
			t.Errorf("%s = %v, completed %d", name, err, w.jobs.completed)
		}
	}
	w := newWorld()
	if err := w.s.Swept(t.Context(), queue.Job{Payload: []byte("{")}); !isPermanent(err) {
		t.Errorf("an undecodable job = %v", err)
	}
	w.store.refs, w.in.gone = []IntegrationRef{{ID: w.k.Integration}}, true
	if err := w.s.Swept(t.Context(), queue.Job{}); err != nil {
		t.Errorf("an integration deleted meanwhile = %v", err)
	}
}

func TestUnitMergeKeepsThePushOrder(t *testing.T) {
	for _, tc := range []struct{ held, listed, want []string }{
		{nil, []string{"b", "a"}, []string{"b", "a"}},
		{[]string{"a", "b"}, []string{"b", "a"}, []string{"a", "b"}},
		{[]string{"a", "b"}, []string{"c", "b", "z", "a"}, []string{"z", "a", "c", "b"}},
		{[]string{"gone", "a"}, []string{"a", "old"}, []string{"a", "old"}},
		{[]string{"a"}, nil, []string{}},
	} {
		if got := merge(tc.held, tc.listed); !slices.Equal(got, tc.want) {
			t.Errorf("merge(%v, %v) = %v, want %v", tc.held, tc.listed, got, tc.want)
		}
	}
	if got := Newest(
		[]port.Tag{{Name: "x"}, {Name: "x"}, {Name: "v1", Commit: "1"}, {Name: "v10", Commit: "1"}, {Name: "v2", Commit: "1"}},
	); !slices.Equal(
		got,
		[]string{"x", "v10", "v2", "v1"},
	) {
		t.Errorf("Newest = %v", got)
	}
}

func TestUnitViewsAskOnceForWhatIsBound(t *testing.T) {
	w := newWorld()
	a, b, id := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	got, err := w.s.RepositoryTags(t.Context(), w.k.Account, []stacksapi.Settings{
		{Stack: stacksapi.Stack{ID: a}, Provider: "GITHUB", Namespace: "acme", Repository: "infra"},
		{Stack: stacksapi.Stack{ID: b}, Provider: "GITLAB", VCSDetached: true},
	})
	want := Binding{ID: a, Provider: "GITHUB_ENTERPRISE", Namespace: "acme", Name: "infra"}
	if err != nil || !slices.Equal(got[a], []string{"v1"}) || !slices.Equal(w.store.bindings, []Binding{want}) {
		t.Errorf("stacks' tags = %v, %v for %+v", got, err, w.store.bindings)
	}
	got, err = Modules{w.s}.RepositoryTags(t.Context(), w.k.Account, map[kernel.ULID]registryapi.ModuleSource{
		a: {Provider: "GITLAB", Namespace: "acme", Repository: "module", Integration: &id}, b: {Detached: true},
	})
	want = Binding{ID: a, Provider: "GITLAB", Integration: &id, Namespace: "acme", Name: "module"}
	if err != nil || !slices.Equal(got[a], []string{"v1"}) || !slices.Equal(w.store.bindings, []Binding{want}) {
		t.Errorf("modules' tags = %v, %v for %+v", got, err, w.store.bindings)
	}
	w.store.bindings = nil
	if got, err := (Modules{w.s}).RepositoryTags(t.Context(), w.k.Account, nil); err != nil || len(got) != 0 || w.store.bindings != nil {
		t.Errorf("no modules = %v, %v", got, err)
	}
}
