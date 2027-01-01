package version_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// errBoom is the failure a fake answers where a test sets one.
var errBoom = errors.New("boom")

// noTx is a transaction that commits and rolls back nothing.
type noTx struct{ pgx.Tx }

func (noTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (noTx) Commit(context.Context) error   { return nil }
func (noTx) Rollback(context.Context) error { return nil }

type db struct{}

func (db) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return noTx{}, nil }

// store keeps one version, its test cases and its test runs, and fails
// each method named in errs with its error.
type store struct {
	errs     map[string]error
	v        version.Version
	held     []version.Held
	cases    []testcase.Case
	runs     []version.TestRun
	run      version.TestRun
	recorded bool
	keys     []string

	created  []version.Version
	states   []version.State
	archive  string
	metadata *modulemetadata.Metadata
	foundID  *kernel.ULID
	page     version.Page
	page2    []version.Version
}

func (s *store) err(method string) error { return s.errs[method] }

func (s *store) SearchVersions(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, search.Input) (search.Result[version.Version], error) {
	return search.Result[version.Version]{}, s.err("SearchVersions")
}

func (s *store) SuggestVersions(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, search.SuggestionsInput) (search.Suggestions, error) {
	return search.Suggestions{}, s.err("SuggestVersions")
}

func (s *store) CreateVersion(_ context.Context, v version.Version) error {
	if err := s.err("CreateVersion"); err != nil {
		return err
	}
	s.created = append(s.created, v)
	return nil
}

func (s *store) Version(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Version, error) {
	return s.v, s.err("Version")
}

func (s *store) FindVersion(_ context.Context, _ kernel.AccountID, _ kernel.ULID, id *kernel.ULID, _ string) (version.Version, error) {
	s.foundID = id
	return s.v, s.err("FindVersion")
}

func (s *store) CountVersions(_ context.Context, _ kernel.AccountID, _ kernel.ULID, st version.State) (int, error) {
	s.states = append(s.states, st)
	return 1, s.err("CountVersions")
}

func (s *store) Versions(_ context.Context, _ kernel.AccountID, _ kernel.ULID, p version.Page) ([]version.Version, error) {
	s.page = p
	return s.page2, s.err("Versions")
}

func (s *store) HeldVersions(context.Context, kernel.AccountID, kernel.ULID) ([]version.Held, error) {
	return s.held, s.err("HeldVersions")
}

func (s *store) SetVersionState(_ context.Context, _ kernel.AccountID, _, _ kernel.ULID, st version.State) (bool, error) {
	if err := s.err("SetVersionState"); err != nil {
		return false, err
	}
	s.states = append(s.states, st)
	return true, nil
}

// Settled is the outcome a version leaves PENDING for.
func (s *store) Settled(context.Context, version.Version) error { return s.err("Settled") }

func (s *store) SetArchive(_ context.Context, _ kernel.AccountID, _, _ kernel.ULID, key, _ string, _ int64) error {
	if err := s.err("SetArchive"); err != nil {
		return err
	}
	s.archive = key
	return nil
}

func (s *store) AnnotateVersion(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, *string) (version.Version, error) {
	return s.v, s.err("AnnotateVersion")
}

func (s *store) YankVersion(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, time.Time, string, *string) (version.Version, error) {
	return s.v, s.err("YankVersion")
}

func (s *store) DeleteVersion(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Version, error) {
	return s.v, s.err("DeleteVersion")
}

func (s *store) NewestVersion(context.Context, kernel.AccountID, kernel.ULID) (version.Version, error) {
	return s.v, s.err("NewestVersion")
}

func (s *store) HighestActiveVersion(context.Context, kernel.AccountID, kernel.ULID) (version.Version, error) {
	return s.v, s.err("HighestActiveVersion")
}

func (s *store) ArchiveKeys(context.Context, kernel.AccountID, kernel.ULID) ([]string, error) {
	return s.keys, s.err("ArchiveKeys")
}

func (s *store) SetMetadata(_ context.Context, _ kernel.AccountID, _, _ kernel.ULID, md modulemetadata.Metadata) error {
	if err := s.err("SetMetadata"); err != nil {
		return err
	}
	s.metadata = &md
	return nil
}

func (s *store) TestCases(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]testcase.Case, error) {
	return s.cases, s.err("TestCases")
}

func (s *store) AddTestRun(_ context.Context, r version.TestRun) error {
	if err := s.err("AddTestRun"); err != nil {
		return err
	}
	s.runs = append(s.runs, r)
	return nil
}

func (s *store) TestRuns(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]version.TestRun, error) {
	return s.runs, s.err("TestRuns")
}

func (s *store) CommitTestRuns(context.Context, kernel.AccountID, []kernel.ULID, string) ([]version.TestRun, error) {
	return s.runs, s.err("CommitTestRuns")
}

func (s *store) AddWorkspace(context.Context, version.Workspace) error { return s.err("AddWorkspace") }

func (s *store) Workspace(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Workspace, error) {
	return version.Workspace{}, s.err("Workspace")
}

func (s *store) LockWorkspace(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Workspace, error) {
	return version.Workspace{Account: s.v.Account, Module: s.v.Module, ID: s.run.Workspace}, s.err("LockWorkspace")
}

func (s *store) WorkspaceTestRuns(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]version.TestRun, error) {
	return nil, s.err("WorkspaceTestRuns")
}

func (s *store) AddChange(context.Context, version.Change) (bool, error) {
	return true, s.err("AddChange")
}

func (s *store) Change(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Change, error) {
	return version.Change{Tests: s.cases}, s.err("Change")
}

func (s *store) LockChange(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Change, error) {
	return version.Change{Account: s.v.Account, Module: s.v.Module, ID: s.run.Change}, s.err("LockChange")
}

func (s *store) ChangeTestRuns(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]version.TestRun, error) {
	return nil, s.err("ChangeTestRuns")
}

func (s *store) TestRunOf(context.Context, kernel.AccountID, kernel.ULID) (version.TestRun, error) {
	return s.run, s.err("TestRunOf")
}

func (s *store) LockVersion(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Version, error) {
	return s.v, s.err("LockVersion")
}

func (s *store) LockParsedVersion(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Version, error) {
	return s.v, s.err("LockParsedVersion")
}

func (s *store) SetParseFailed(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) error {
	return s.err("SetParseFailed")
}

func (s *store) SetTestPassed(_ context.Context, _ kernel.AccountID, run kernel.ULID, passed bool) (bool, error) {
	if err := s.err("SetTestPassed"); err != nil {
		return false, err
	}
	for i := range s.runs {
		if s.runs[i].Run == run {
			s.runs[i].Passed = &passed
		}
	}
	return s.recorded, nil
}

// modules answers one module, failing every read after the first ok
// ones with err when it is set.
type modules struct {
	port.Store
	m          port.Module
	err        error
	trackedErr error
	ok         int
	calls      int
}

func (m *modules) SetTrackedCommit(context.Context, kernel.AccountID, kernel.ULID, string) error {
	return m.trackedErr
}

func (m *modules) ByID(context.Context, kernel.AccountID, kernel.ULID) (port.Module, error) {
	m.calls++
	if m.err != nil && m.calls > m.ok {
		return port.Module{}, m.err
	}
	return m.m, nil
}

// tree is a fetched tree held in memory.
type tree struct{ fstest.MapFS }

func (tree) Close() error { return nil }

// sources answers one commit, one configuration file and one tree.
type sources struct {
	registryapi.ModuleSources
	commit     registryapi.Commit
	resolveErr error
	file       string
	hasFile    bool
	fileErr    error
	tree       fstest.MapFS
	treeErr    error
}

func (s *sources) Resolve(context.Context, kernel.AccountID, kernel.ULID, string) (registryapi.Commit, error) {
	return s.commit, s.resolveErr
}

func (s *sources) File(context.Context, kernel.AccountID, kernel.ULID, string, string) ([]byte, bool, error) {
	return []byte(s.file), s.hasFile, s.fileErr
}

func (s *sources) Tree(context.Context, kernel.AccountID, kernel.ULID, string, string, int64) (registryapi.Tree, error) {
	if s.treeErr != nil {
		return nil, s.treeErr
	}
	return tree{s.tree}, nil
}

// objects records what is put, committed and deleted.
type objects struct {
	errs      map[string]error
	put       []byte
	committed []string
	deleted   []string
}

func (o *objects) Put(_ context.Context, _ objectstore.Name, _ string, r io.Reader, _ int64) (objectstore.Object, error) {
	if err := o.errs["Put"]; err != nil {
		return objectstore.Object{}, err
	}
	data, err := io.ReadAll(r)
	o.put = data
	return objectstore.Object{Size: int64(len(data))}, err
}

func (o *objects) Commit(_ context.Context, _ objectstore.Name, key string) error {
	if err := o.errs["Commit"]; err != nil {
		return err
	}
	o.committed = append(o.committed, key)
	return nil
}

func (o *objects) Delete(_ context.Context, _ objectstore.Name, key string) error {
	if err := o.errs["Delete"]; err != nil {
		return err
	}
	o.deleted = append(o.deleted, key)
	return nil
}

// jobs records the archive jobs enqueued and completed.
type jobs struct {
	errs      map[string]error
	enqueued  []json.RawMessage
	completed int
}

func (j *jobs) EnqueueTx(_ context.Context, _ queue.Kind, payload any, _ ...queue.Option) (int64, error) {
	if err := j.errs["EnqueueTx"]; err != nil {
		return 0, err
	}
	raw, err := json.Marshal(payload)
	j.enqueued = append(j.enqueued, raw)
	return 1, err
}

func (j *jobs) HoldTx(context.Context, queue.Job) error { return j.errs["HoldTx"] }

func (j *jobs) CompleteTx(context.Context, queue.Job) error {
	if err := j.errs["CompleteTx"]; err != nil {
		return err
	}
	j.completed++
	return nil
}

// creator records the runs it creates.
type creator struct {
	err  error
	reqs []runsapi.CreateRequest
	ids  []kernel.ULID
}

func (c *creator) Create(_ context.Context, r runsapi.CreateRequest) (runsapi.CreatedRun, error) {
	if c.err != nil {
		return runsapi.CreatedRun{}, c.err
	}
	id := kernel.NewULID()
	c.reqs = append(c.reqs, r)
	c.ids = append(c.ids, id)
	return runsapi.CreatedRun{ID: id, Created: true}, nil
}

// runtime accepts every runtime configuration as env, or fails with err.
type runtime struct {
	err error
	env []runsapi.Variable
}

func (r *runtime) Check(json.RawMessage, string) (runsapi.CheckedRuntimeConfig, error) {
	return runsapi.CheckedRuntimeConfig{Stored: json.RawMessage(`{}`), Environment: r.env}, r.err
}

func (*runtime) Public(stored json.RawMessage) (json.RawMessage, error) { return stored, nil }

// fixture is a service over fakes, with its module's sources and test
// runs bound.
type fixture struct {
	store       *store
	modules     *modules
	sources     *sources
	objects     *objects
	jobs        *jobs
	creator     *creator
	runtime     *runtime
	elements    []runsapi.ConfigElement
	elementsErr error
	svc         *version.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	acct := kernel.NewAccountID()
	m := port.Module{Account: acct, ID: kernel.NewULID(), Slug: "vpc", Name: "vpc", Branch: "main"}
	f := &fixture{
		store:   &store{errs: map[string]error{}, recorded: true},
		modules: &modules{m: m},
		sources: &sources{
			commit: registryapi.Commit{Hash: "0123456789abcdef"},
			tree:   fstest.MapFS{"main.tf": {Data: []byte("variable \"cidr\" {}\n")}},
		},
		objects: &objects{errs: map[string]error{}},
		jobs:    &jobs{errs: map[string]error{}},
		creator: &creator{},
		runtime: &runtime{},
	}
	f.store.v = version.Version{
		Account: acct, Module: m.ID, ID: kernel.NewULID(), Number: version.Number{Minor: 1},
		State: version.StatePending, Commit: f.sources.commit,
	}
	f.svc = f.service(true, true, true)
	return f
}

// service builds the fixture's service, binding its object store and
// jobs, its sources and its test runs as asked.
func (f *fixture) service(objects, sources, runs bool) *version.Service {
	d := version.Deps{Store: f.store, Outcomes: f.store, Modules: f.modules, DB: db{}, MaxArchive: 1 << 20}
	if objects {
		d.Objects, d.Jobs = f.objects, f.jobs
	}
	svc := version.New(d)
	if sources {
		svc.BindSources(f.sources)
	}
	if runs {
		svc.BindTestRuns(version.TestRunDeps{
			Creator: f.creator, Runtime: f.runtime,
			Elements: func(context.Context, kernel.AccountID, kernel.ULID) ([]runsapi.ConfigElement, error) {
				return f.elements, f.elementsErr
			},
		})
	}
	return svc
}

// job is the archive job of the fixture's version, on attempt of 3.
func (f *fixture) job(t *testing.T, attempt int) queue.Job {
	t.Helper()
	raw, err := json.Marshal(map[string]kernel.ULID{"module": f.store.v.Module, "version": f.store.v.ID})
	if err != nil {
		t.Fatal(err)
	}
	return queue.Job{Payload: raw, Account: f.store.v.Account.ULID, Attempt: attempt, MaxAttempts: 3}
}

// by is the member login of acct, as a request names them.
func by(acct kernel.AccountID, login string) kernel.Principal {
	return kernel.Principal{AccountID: acct, Login: login, Source: "okta", Identity: "alice"}
}
