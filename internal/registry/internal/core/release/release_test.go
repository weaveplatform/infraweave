package release_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/release"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// world is every port of the service over one module on a private pool,
// its version 0.2.0, which has one test run, and 0.1.0 below it; fail
// names the call that fails.
type world struct {
	runsapi.CheckFacts
	fail   string
	m      port.Module
	v      version.Version
	below  error
	events []outbox.Event
}

var errPort = errors.New("a port failed")

func (w *world) err(call string) error {
	if w.fail == call {
		return errPort
	}
	return nil
}

func (w *world) ByID(context.Context, kernel.AccountID, kernel.ULID) (port.Module, error) {
	return w.m, w.err("ByID")
}

func (w *world) Version(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Version, error) {
	return w.v, w.err("Version")
}

func (w *world) TestRuns(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]version.TestRun, error) {
	return []version.TestRun{{Run: kernel.NewULID(), Name: "plain"}}, w.err("TestRuns")
}

func (w *world) HighestActiveVersion(context.Context, kernel.AccountID, kernel.ULID) (version.Version, error) {
	return w.v, w.err("HighestActiveVersion")
}

func (w *world) ActiveVersionBelow(context.Context, kernel.AccountID, kernel.ULID, version.Number) (version.Version, error) {
	return version.Version{}, errors.Join(w.below, w.err("ActiveVersionBelow"))
}

func (w *world) ConsumingStacks(context.Context, kernel.AccountID, version.Version) ([]kernel.ULID, int, error) {
	return nil, 0, w.err("ConsumingStacks")
}

func (w *world) Run(_ context.Context, _ kernel.AccountID, id kernel.ULID) (runsapi.CheckRun, error) {
	return runsapi.CheckRun{ID: id, State: kernel.RunStateFinished, CreatedAt: w.v.CreatedAt, UpdatedAt: w.v.CreatedAt}, w.err("Run")
}

func (w *world) PolicySpace(_ context.Context, _ kernel.AccountID, id kernel.ULID) (accessapi.PolicySpace, error) {
	return accessapi.PolicySpace{ID: id, Slug: "team", Name: "Team"}, w.err("PolicySpace")
}

func (w *world) PoolMetadata(_ context.Context, _ kernel.AccountID, id kernel.ULID) (workersapi.PoolMetadata, error) {
	return workersapi.PoolMetadata{ID: id, Name: "Builders", Labels: []string{"arm"}}, w.err("PoolMetadata")
}

func (w *world) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	w.events = append(w.events, ev)
	return ev, w.err("Append")
}

func (w *world) Enqueue(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) error {
	return w.err("Enqueue")
}

func newWorld(fail string) (*world, *release.Service) {
	acct, pool, root := kernel.NewAccountID(), kernel.NewULID(), "network"
	w := &world{fail: fail, m: port.Module{
		Account: acct, ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc", TerraformProvider: "aws", Branch: "main",
		Space: kernel.NewULID(), WorkerPool: &pool, ProjectRoot: &root, Labels: []string{"network"},
	}}
	w.v = version.Version{
		Account: acct, Module: w.m.ID, ID: kernel.NewULID(), Number: version.Number{Minor: 2}, State: version.StateActive,
		Commit: registryapi.Commit{Hash: "abc"}, CreatedAt: time.Unix(1795130000, 0),
	}
	return w, release.New(release.Deps{Store: w, Runs: w, Spaces: w, Pools: w, Events: w, Triggers: w})
}

// TestUnitAVersionsOutcomeFailsWithEachPort checks that no outcome is told
// of by halves: a port that fails fails it.
func TestUnitAVersionsOutcomeFailsWithEachPort(t *testing.T) {
	t.Parallel()
	for _, call := range []string{"ByID", "PolicySpace", "PoolMetadata", "HighestActiveVersion", "TestRuns", "Run", "Append", "Enqueue"} {
		w, s := newWorld(call)
		if err := s.Settled(t.Context(), w.v); !errors.Is(err, errPort) {
			t.Errorf("Settled while %s fails = %v, want its error", call, err)
		}
	}
	for _, call := range []string{
		"ByID", "Version", "PolicySpace", "PoolMetadata", "HighestActiveVersion", "TestRuns", "Run", "ActiveVersionBelow",
		"ConsumingStacks",
	} {
		w, s := newWorld(call)
		if _, err := s.Release(t.Context(), w.m.Account, w.m.ID, w.v.ID); !errors.Is(err, errPort) {
			t.Errorf("Release while %s fails = %v, want its error", call, err)
		}
	}
}

// TestUnitAnOutcomesDocumentNamesTheWorkerPool checks the parts of the
// document an unconfigured module leaves empty, and that a commit with no
// time has the version's.
func TestUnitAnOutcomesDocumentNamesTheWorkerPool(t *testing.T) {
	t.Parallel()
	w, s := newWorld("")
	if err := s.Settled(t.Context(), w.v); err != nil {
		t.Fatal(err)
	}
	var doc registryapi.VersionUpdated
	if err := json.Unmarshal(w.events[0].Document, &doc); err != nil {
		t.Fatal(err)
	}
	p := doc.Module.WorkerPool
	if p == nil || p.ID != w.m.WorkerPool.String() || p.Name != "Builders" || p.Public || len(p.Labels) != 1 {
		t.Errorf("the document's worker pool is %+v", p)
	}
	if doc.Module.ProjectRoot != "network" || doc.Version.Commit.CreatedAt != w.v.CreatedAt.UnixNano() {
		t.Errorf("the document is %+v", doc)
	}
	w.below = version.ErrNotFound
	if r, err := s.Release(t.Context(), w.m.Account, w.m.ID, w.v.ID); err != nil || r.Consumers != nil {
		t.Errorf("the first release = %+v, %v, want one without consumers", r, err)
	}
}
