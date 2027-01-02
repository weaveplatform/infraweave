package pullrequest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// moduleSources answers the source of every module it holds.
type moduleSources struct {
	registryapi.Modules
	sources map[kernel.ULID]registryapi.ModuleSource
	err     error
}

func (m moduleSources) Source(_ context.Context, _ kernel.AccountID, id kernel.ULID) (registryapi.ModuleSource, error) {
	src, ok := m.sources[id]
	if !ok {
		return src, registryapi.ErrNotFound
	}
	return src, m.err
}

// TestUnitModuleRequests checks that a module lists the requests one of
// its test runs is on, whatever a stack's runs are on, and that a detached
// module and one that is gone list none.
func TestUnitModuleRequests(t *testing.T) {
	now := time.Now().UTC()
	tested := Request{ID: kernel.NewULID(), Number: "17", Title: "changes", HeadBranch: "feature", HeadSHA: requestHash("tested"), UpdatedAt: now}
	untested := Request{ID: kernel.NewULID(), Number: "18", HeadSHA: requestHash("untested"), UpdatedAt: now}
	store := &memoryStore{
		rows:  []Request{tested, untested},
		heads: map[kernel.ULID][]string{tested.ID: {tested.HeadSHA}, untested.ID: {untested.HeadSHA}},
	}
	run := runsapi.CommitRun{ID: kernel.NewULID(), CommitSHA: tested.HeadSHA, CreatedAt: now}
	runs := &commitRuns{tests: []runsapi.CommitRun{run}, rows: []runsapi.CommitRun{{ID: kernel.NewULID(), CommitSHA: untested.HeadSHA}}}
	acct, module, detached, gone := kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	binding := &bindings{found: true}
	s := New(Deps{Store: store, Integrations: binding, Runs: runs, Modules: moduleSources{sources: map[kernel.ULID]registryapi.ModuleSource{
		module: {Provider: "GITLAB", Branch: "main", Integration: &module}, detached: {Detached: true},
	}}})
	got, err := s.Modules().PullRequests(t.Context(), acct, []registryapi.Module{{ID: module}, {ID: detached}, {ID: gone}})
	if err != nil {
		t.Fatal(err)
	}
	if rs := got[module]; len(rs) != 1 || rs[0].ID != "17" || rs[0].Title != "changes" || rs[0].HeadBranch != "feature" || !slices.Equal(rs[0].Runs, []kernel.ULID{run.ID}) {
		t.Errorf("the module lists %+v, want request 17 with run %s", got[module], run.ID)
	}
	if got[detached] == nil || len(got[detached]) != 0 || got[gone] == nil || len(got[gone]) != 0 {
		t.Errorf("a detached and a gone module list %v and %v, want empty lists", got[detached], got[gone])
	}
	if runs.account != acct || runs.module != module || binding.provider != "GITLAB" || binding.named != &module {
		t.Errorf("the runs of %s in %s were read through %s %v", runs.module, runs.account, binding.provider, binding.named)
	}
}

// TestUnitModuleRequestFailures checks that each boundary's failure fails
// the read rather than answering no request.
func TestUnitModuleRequestFailures(t *testing.T) {
	cause := errors.New("unavailable")
	id := kernel.NewULID()
	sources := map[kernel.ULID]registryapi.ModuleSource{id: {}}
	row := Request{ID: kernel.NewULID(), HeadSHA: requestHash("sha")}
	store := &memoryStore{rows: []Request{row}, heads: map[kernel.ULID][]string{row.ID: {row.HeadSHA}}}
	for name, tc := range map[string]struct {
		deps Deps
		want error
	}{
		"no registry": {Deps{}, kernel.ErrUnavailable},
		"the source":  {Deps{Modules: moduleSources{sources: sources, err: cause}}, cause},
		"the binding": {Deps{Modules: moduleSources{sources: sources}, Integrations: &bindings{err: cause}}, cause},
		"no runs":     {Deps{Modules: moduleSources{sources: sources}, Integrations: &bindings{found: true}, Store: store}, kernel.ErrUnavailable},
		"the runs": {
			Deps{Modules: moduleSources{sources: sources}, Integrations: &bindings{found: true}, Store: store, Runs: &commitRuns{err: cause}}, cause,
		},
	} {
		if _, err := New(tc.deps).Modules().PullRequests(t.Context(), kernel.NewAccountID(), []registryapi.Module{{ID: id}}); !errors.Is(err, tc.want) {
			t.Errorf("a read failing %s = %v, want %v", name, err, tc.want)
		}
	}
}
