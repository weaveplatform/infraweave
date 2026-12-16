package reap_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

const repositoryKind = "github:repository"

var errSweeper = errors.New("the sweeper's API did not answer")

// sweeperFake is a Sweeper over a list of repositories.
type sweeperFake struct {
	mu         sync.Mutex
	leftovers  []reap.Leftover
	present    map[string]bool
	listErr    error
	deleteErr  error
	presentErr error
	keep       bool
	deleted    []string
	// destroyed reads how many stages Terraform had destroyed when Delete
	// ran.
	destroyed func() int
	atDelete  []int
}

func newSweeper(f *fixture, leftovers ...reap.Leftover) *sweeperFake {
	s := &sweeperFake{leftovers: leftovers, present: map[string]bool{}, destroyed: func() int { return len(f.destroys()) }}
	for _, l := range leftovers {
		s.present[l.ID] = true
	}
	f.tools.Sweepers = []reap.Sweeper{s}
	return s
}

func repository(owner string, created time.Time) reap.Leftover {
	return reap.Leftover{Kind: repositoryKind, ID: "org/" + journal.SourcesRepository(owner), Owner: owner, CreatedAt: created}
}

func (s *sweeperFake) Name() string { return "fake-sources" }

func (s *sweeperFake) Leftovers(context.Context) ([]reap.Leftover, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return slices.Clone(s.leftovers), nil
}

func (s *sweeperFake) Delete(_ context.Context, l reap.Leftover) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, l.ID)
	s.atDelete = append(s.atDelete, s.destroyed())
	if s.deleteErr != nil {
		return s.deleteErr
	}
	if !s.keep {
		s.present[l.ID] = false
	}
	return nil
}

func (s *sweeperFake) Present(_ context.Context, l reap.Leftover) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.presentErr != nil {
		return false, s.presentErr
	}
	return s.present[l.ID], nil
}

func maxTTL(t *testing.T) time.Duration {
	t.Helper()
	d, err := reap.MaxTTL()
	if err != nil || d != 12*time.Hour {
		t.Fatalf("MaxTTL = %v, %v, want the largest ttlMinutes of the capability profiles' limits", d, err)
	}
	return d
}

func TestUnitReapDeletesALeakedSourceRepositoryOfAFinishedRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0030"
	s := newSweeper(f, repository(owner, now.Add(-maxTTL(t)-time.Minute)))
	r := f.reap(t)
	o := reaped(t, f, r, owner)
	want := []reap.Resource{{Cloud: "fake-sources", Kind: repositoryKind, ID: s.leftovers[0].ID}}
	if !slices.Equal(o.Deleted, want) || !r.Passed || len(r.Sweepers) != 1 || r.Sweepers[0].Leftovers != 1 {
		t.Errorf("deleted %+v, report %+v", o.Deleted, r)
	}
	if len(f.gh.calls()) != 0 {
		t.Errorf("gh was asked about a repository without a workflow run: %q", f.gh.calls())
	}
}

// The repository of a run whose workflow run ended goes at once, as its
// cloud resources do, even inside the TTL.
func TestUnitReapDeletesTheSourceRepositoryOfAnEndedWorkflowRunInsideItsTTL(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "4242", insideTTL)
	s := newSweeper(f, repository(owner, now.Add(-time.Minute)))
	f.gh.set("4242", "completed")
	r := f.reap(t)
	reaped(t, f, r, owner)
	if len(s.deleted) != 1 || !r.Passed {
		t.Errorf("deleted %v, report %+v", s.deleted, r)
	}
}

func TestUnitReapLeavesASourceRepositoryWhoseWorkflowRunIsActive(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "77", pastTTL)
	s := newSweeper(f, repository(owner, now.Add(-24*time.Hour)))
	f.gh.set("77", "in_progress")
	r := f.reap(t)
	if o := ownerOf(t, r, owner); o.Decision != reap.DecisionSkippedRunActive {
		t.Errorf("%+v", o)
	}
	if len(s.deleted) != 0 || !s.present[s.leftovers[0].ID] {
		t.Errorf("the repository was deleted: %v", s.deleted)
	}
	untouched(t, f, owner, 3)
}

func TestUnitReapLeavesAnUnjournalledSourceRepositoryInsideItsTTL(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0031"
	s := newSweeper(f, repository(owner, now.Add(-time.Hour)))
	r := f.reap(t)
	if o := ownerOf(t, r, owner); o.Decision != reap.DecisionSkippedInsideTTL || o.WorkflowRun != "" {
		t.Errorf("%+v", o)
	}
	if len(s.deleted) != 0 || !r.Passed || len(f.gh.calls()) != 0 {
		t.Errorf("deleted %v, report %+v, gh %q", s.deleted, r, f.gh.calls())
	}
}

// With no journal the owner expires MaxTTL after its newest repository
// was created.
func TestUnitReapDatesAnUnjournalledRepositoryFromItsCreation(t *testing.T) {
	t.Parallel()
	ttl := maxTTL(t)
	for name, tc := range map[string]struct {
		created  time.Duration
		decision string
	}{
		"a minute short": {-ttl + time.Minute, reap.DecisionSkippedInsideTTL},
		"a minute past":  {-ttl - time.Minute, reap.DecisionReaped},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			owner := "iw-lab-0032"
			newSweeper(f, repository(owner, now.Add(-3*ttl)), repository(owner, now.Add(tc.created)))
			s := f.tools.Sweepers[0].(*sweeperFake)
			s.leftovers[0].ID += "-older"
			s.present[s.leftovers[0].ID] = true
			r := f.reap(t)
			o := ownerOf(t, r, owner)
			if o.Decision != tc.decision || o.ExpiresAt != now.Add(tc.created).Add(ttl).Format(time.RFC3339) {
				t.Errorf("%+v", o)
			}
		})
	}
}

func TestUnitReapDeletesTheRepositoryAfterTheStateBasedTeardown(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	s := newSweeper(f, repository(owner, now.Add(-time.Hour)))
	r := f.reap(t)
	reaped(t, f, r, owner)
	if len(s.atDelete) != 1 || s.atDelete[0] != 3 {
		t.Errorf("the repository was deleted after %v stages were destroyed, want 3", s.atDelete)
	}
}

func TestUnitReapKeepsTheRunStateWhileTheRepositoryRemains(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	s := newSweeper(f, repository(owner, now.Add(-time.Hour)))
	s.keep = true
	f.settings.Bound = 2 * time.Minute
	var r reap.Report
	synctest.Test(t, func(t *testing.T) { r = f.reap(t) })
	o := ownerOf(t, r, owner)
	want := reap.Resource{Cloud: "fake-sources", Kind: repositoryKind, ID: s.leftovers[0].ID, Outcome: managedcloudplatform.Present}
	if o.Decision != reap.DecisionFailed || !slices.Contains(o.Remaining, want) || r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	if !slices.Contains(f.stored(t), owner) {
		t.Error("the run state went while the repository remains")
	}
	s.deleteErr = errSweeper
	g := newFixture(t)
	owner = g.provision(t, "", pastTTL)
	s = newSweeper(g, repository(owner, now.Add(-time.Hour)))
	s.deleteErr = errSweeper
	g.settings.Bound = 2 * time.Minute
	synctest.Test(t, func(t *testing.T) { r = g.reap(t) })
	if o := ownerOf(t, r, owner); o.Decision != reap.DecisionFailed || !strings.Contains(o.Error, errSweeper.Error()) {
		t.Errorf("a delete that failed: %+v", o)
	}
}

func TestUnitReapFailsWhenASweeperCannotList(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.put(t, "aws", "cluster", "clusters/left", labels("iw-lab-0033", "local", pastTTL.Format(time.RFC3339)))
	s := newSweeper(f)
	s.listErr = errSweeper
	r := f.reap(t)
	if r.Passed || len(r.Sweepers) != 1 || r.Sweepers[0].Name != "fake-sources" || !strings.Contains(r.Sweepers[0].Error, errSweeper.Error()) {
		t.Errorf("the report %+v", r)
	}
	reaped(t, f, r, "iw-lab-0033")
	var written reap.Report
	f.read(t, reap.ReportFile, &written)
	if written.Passed || len(written.Sweepers) != 1 || written.Sweepers[0].Error == "" {
		t.Errorf("reap.json %+v", written)
	}
}

func TestUnitReapNeverReadsASweepersErrorAsAbsent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	s := newSweeper(f, repository(owner, now.Add(-time.Hour)))
	s.presentErr = fmt.Errorf("read it: %w", errSweeper)
	r := f.reap(t)
	o := ownerOf(t, r, owner)
	want := reap.Resource{Cloud: "fake-sources", Kind: repositoryKind, ID: s.leftovers[0].ID, Outcome: managedcloudplatform.Unknown}
	if o.Decision != reap.DecisionFailed || !slices.Contains(o.Remaining, want) || r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	if !slices.Contains(f.stored(t), owner) {
		t.Error("the run state went while the repository could not be read")
	}
}

func TestUnitReapDryRunListsRepositoriesAndDeletesNone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0034"
	s := newSweeper(f, repository(owner, now.Add(-24*time.Hour)))
	f.settings.DryRun = true
	r := f.reap(t)
	o := ownerOf(t, r, owner)
	want := reap.Resource{Cloud: "fake-sources", Kind: repositoryKind, ID: s.leftovers[0].ID, Outcome: managedcloudplatform.Present}
	if o.Decision != reap.DecisionReap || !slices.Equal(o.Remaining, []reap.Resource{want}) || len(s.deleted) != 0 {
		t.Errorf("%+v, deleted %v", o, s.deleted)
	}
}
