package version

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// TestRunDeps are what a version's test runs are created through: the
// runs domain's creation port and its check of a runtime configuration,
// and Elements, which resolves a module's configuration elements, its
// own and its attached contexts'.
type TestRunDeps struct {
	Creator  runsapi.Creator
	Runtime  runsapi.RuntimeConfigs
	Elements func(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]runsapi.ConfigElement, error)
}

// BindTestRuns binds what a version's test runs are created through.
func (s *Service) BindTestRuns(d TestRunDeps) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.testRuns = d
}

func (s *Service) testRunDeps() (TestRunDeps, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.testRuns.Creator == nil || s.testRuns.Runtime == nil || s.testRuns.Elements == nil {
		return TestRunDeps{}, fmt.Errorf("%w: no runs domain creates a module's test runs", kernel.ErrUnavailable)
	}
	return s.testRuns, nil
}

// moduleVendor is the vendor a module's runtime configuration is checked
// for: a module is a Terraform module.
const moduleVendor = "terraform"

// testTriggeredBy names who started a test run of a version that records
// no releaser.
const testTriggeredBy = "registry"

// checkCase checks c's settings as a run would, answering the runtime
// configuration a run of c carries.
func checkCase(rc runsapi.RuntimeConfigs, c testcase.Case) (runsapi.CheckedRuntimeConfig, error) {
	// Settings decoded from YAML always encode.
	text, _ := yaml.Marshal(c.Settings)
	raw, _ := json.Marshal(map[string]string{"yaml": string(text)})
	return rc.Check(raw, moduleVendor) //nolint:wrapcheck // a *kernel.Invalid naming the key
}

// checkCases checks every case's settings, a refusal answered in the
// file's words.
func checkCases(rc runsapi.RuntimeConfigs, cases []testcase.Case) error {
	for i, c := range cases {
		if _, err := checkCase(rc, c); err != nil {
			if inv, ok := errors.AsType[*kernel.Invalid](err); ok {
				return &kernel.Invalid{Detail: fmt.Sprintf("tests[%d]: %s", i, inv.Detail)}
			}
			return err
		}
	}
	return nil
}

// suite is what a set of test runs tests: v, a version, or, with
// workspace set, a proposed local workspace of v's module, whose runs
// carry v's commit and releaser and test the upload in place of the
// commit's tree, or, with change set, a proposed change of it, whose runs
// are on branch and name no releaser. A workspace's v and a change's have
// no ID. tracked is the head of the module's tracked branch, set by
// tracking.
type suite struct {
	v         Version
	workspace kernel.ULID
	change    kernel.ULID
	branch    string
	tracked   runsapi.Commit
}

// key is the uploads store's key of s's local workspace; empty for a
// version and a change.
func (s suite) key() string {
	if s.workspace.IsZero() {
		return ""
	}
	return workspaceKey(s.v.Account, s.v.Module, s.workspace)
}

// cases opens s's test cases.
func (s suite) cases(ctx context.Context, st Store) ([]testcase.Case, error) {
	if !s.change.IsZero() {
		c, err := st.Change(ctx, s.v.Account, s.v.Module, s.change)
		return c.Tests, err //nolint:wrapcheck // the store names the read
	}
	if s.workspace.IsZero() {
		return st.TestCases(ctx, s.v.Account, s.v.Module, s.v.ID) //nolint:wrapcheck // the store names the read
	}
	w, err := st.Workspace(ctx, s.v.Account, s.v.Module, s.workspace)
	return w.Tests, err //nolint:wrapcheck // as above
}

// runs reads s's test runs, oldest first.
func (s suite) runs(ctx context.Context, st Store) ([]TestRun, error) {
	if !s.change.IsZero() {
		return st.ChangeTestRuns(ctx, s.v.Account, s.v.Module, s.change) //nolint:wrapcheck // the store names the read
	}
	if s.workspace.IsZero() {
		return st.TestRuns(ctx, s.v.Account, s.v.Module, s.v.ID) //nolint:wrapcheck // the store names the read
	}
	return st.WorkspaceTestRuns(ctx, s.v.Account, s.v.Module, s.workspace) //nolint:wrapcheck // as above
}

// newTestRun is the creation request of the run of c, a test case of u,
// a suite of m, carrying elements, m's configuration elements, with
// c's variables over those of the same name: a module's run carries its
// environment as elements alone.
//
// ref: plan § "P17: Module registry", task 5
// ref: Spacelift as observed, 2026-12-19: one TESTING run per test case, titled by its name
func newTestRun(rc runsapi.RuntimeConfigs, m port.Module, u suite, c testcase.Case, elements []runsapi.ConfigElement) (runsapi.CreateRequest, error) {
	checked, err := checkCase(rc, c)
	if err != nil {
		return runsapi.CreateRequest{}, err
	}
	own := map[string]bool{}
	for _, e := range checked.Environment {
		own[e.Name] = true
	}
	out := make([]runsapi.ConfigElement, 0, len(elements)+len(checked.Environment))
	for _, e := range elements {
		if e.FileMount || !own[e.Name] {
			out = append(out, e)
		}
	}
	for _, e := range checked.Environment {
		sum := sha256.Sum256([]byte(e.Value))
		out = append(out, runsapi.ConfigElement{Name: e.Name, Checksum: hex.EncodeToString(sum[:]), Value: []byte(e.Value)})
	}
	mod := runModule(m)
	negative := c.Negative
	return runsapi.CreateRequest{
		Account: u.v.Account, Type: kernel.RunTypeTesting, Mode: runsapi.None, TriggeredBy: u.triggeredBy(),
		Commit: u.commit(m),
		Module: &mod, ConfigElements: out, Title: c.Name, ExpectFailure: &negative, RuntimeConfig: checked.Stored,
	}, nil
}

// runModule is m as a run of it carries it.
func runModule(m port.Module) runsapi.Module {
	mod := runsapi.Module{
		ID: m.ID, Slug: m.Slug, Name: m.Name, TerraformProvider: m.TerraformProvider, Provider: m.Provider,
		Space:  m.Space,
		Labels: slices.Clone(m.Labels), Administrative: m.Administrative, WorkerPool: m.WorkerPool,
		Namespace: m.Namespace, Repository: m.Repository, Branch: m.Branch,
		SparsePaths: slices.Clone(m.SparsePaths), WorkflowTool: m.WorkflowTool,
	}
	if m.ProjectRoot != nil {
		mod.ProjectRoot = *m.ProjectRoot
	}
	if m.RunnerImage != nil {
		mod.RunnerImage = *m.RunnerImage
	}
	return mod
}

// runCommit is v's commit as a run of m works on it, on m's branch.
func runCommit(m port.Module, v Version) runsapi.Commit {
	return runsapi.Commit{
		Hash: v.Commit.Hash, Tag: v.Commit.Tag, URL: v.Commit.URL, Message: v.Commit.Message,
		AuthorName: v.Commit.AuthorName, AuthorLogin: v.Commit.AuthorLogin, Timestamp: v.Commit.Timestamp,
		Branch: m.Branch,
	}
}

// commit is the commit a run of s, a suite of m, works on, on m's branch
// or the change's.
func (s suite) commit(m port.Module) runsapi.Commit {
	c := runCommit(m, s.v)
	if !s.change.IsZero() {
		c.Branch = s.branch
	}
	return c
}

// triggeredBy is who a run of s is triggered by, nobody for a change's.
func (s suite) triggeredBy() string {
	if !s.change.IsZero() {
		return ""
	}
	return runTriggeredBy(s.v)
}

// runTriggeredBy is who a run of v is triggered by: its releaser, or the
// registry for a version that records none.
func runTriggeredBy(v Version) string {
	if v.TriggeredBy == "" {
		return testTriggeredBy
	}
	return v.TriggeredBy
}

// startTests creates, in the context's transaction, the run of each of
// u's cases at indexes and records it.
func (s *Service) startTests(ctx context.Context, u suite, cases []testcase.Case, indexes []int) error {
	if len(indexes) == 0 {
		return nil
	}
	u, err := s.tracking(ctx, u)
	if err != nil {
		return err
	}
	for _, i := range indexes {
		if _, err := s.startTest(ctx, u, cases, i, ""); err != nil {
			return err
		}
	}
	return nil
}

// tracking is u with the head of its module's tracked branch, which its
// runs carry for the policies that judge them. The module's row holds the
// head's hash alone, so the module's repository answers the rest, unless
// u's own commit is the head. A head the repository does not answer is
// none, so neither a rewritten branch nor a provider that is away keeps a
// test from starting or a run's end from being recorded.
//
// ref: capture C384
func (s *Service) tracking(ctx context.Context, u suite) (suite, error) {
	m, err := s.modules.ByID(ctx, u.v.Account, u.v.Module)
	if err != nil {
		return u, err //nolint:wrapcheck // the store names the read
	}
	if m.TrackedCommit == nil {
		return u, nil
	}
	if *m.TrackedCommit == u.v.Commit.Hash {
		u.tracked = runCommit(m, u.v)
		return u, nil
	}
	src, err := s.source()
	if err != nil {
		return u, err
	}
	c, err := src.Resolve(ctx, m.Account, m.ID, *m.TrackedCommit)
	if err != nil {
		return u, ctx.Err() //nolint:wrapcheck // the caller's own cancellation
	}
	u.tracked = runCommit(m, Version{Commit: c})
	return u, nil
}

// startTest creates the run of u's case at index i, and records it,
// SKIPPED with skip as its note when skip is set.
func (s *Service) startTest(ctx context.Context, u suite, cases []testcase.Case, i int, skip string) (kernel.ULID, error) {
	v := u.v
	d, err := s.testRunDeps()
	if err != nil {
		return kernel.ULID{}, err
	}
	m, err := s.modules.ByID(ctx, v.Account, v.Module)
	if err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the store names the read
	}
	elements, err := d.Elements(ctx, v.Account, v.Module)
	if err != nil {
		return kernel.ULID{}, err
	}
	c := cases[i]
	req, err := newTestRun(d.Runtime, m, u, c, elements)
	if err != nil {
		return kernel.ULID{}, err
	}
	req.SkipNote, req.LocalWorkspace, req.Module.TrackedCommit = skip, u.key(), u.tracked
	created, err := d.Creator.Create(ctx, req)
	if err != nil {
		return kernel.ULID{}, fmt.Errorf("registry: create the test run %q of module %s: %w", c.Name, v.Module, err)
	}
	if err := s.store.AddTestRun(ctx, TestRun{
		Account: v.Account, Module: v.Module, Version: v.ID, Workspace: u.workspace, Change: u.change, Run: created.ID, Index: i,
		ID: c.ID, Name: c.Name, Negative: c.Negative, CreatedAt: s.now(),
	}); err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the store names the write
	}
	return created.ID, nil
}

// TestRuns reads the IDs of the runs of acct's module's version id's test
// cases, oldest first.
func (s *Service) TestRuns(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]kernel.ULID, error) {
	rs, err := s.store.TestRuns(ctx, acct, module, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]kernel.ULID, len(rs))
	for i, r := range rs {
		out[i] = r.Run
	}
	return out, nil
}
