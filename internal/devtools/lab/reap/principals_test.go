package reap_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// sweeping is a fake cloud that also sweeps integration principals: it
// lists principals, keeping those its filter keeps, and deletes each one
// the reap asks for unless refuse names it.
type sweeping struct {
	*fake.Provider
	principals []provider.Principal
	listErr    error
	refuse     map[string]error

	mu      sync.Mutex
	cutoffs []time.Time
	deleted []string
}

func (s *sweeping) Principals(_ context.Context, _ provider.Identifiers, cutoff time.Time) ([]provider.Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cutoffs = append(s.cutoffs, cutoff)
	return s.principals, s.listErr
}

func (s *sweeping) DeletePrincipal(_ context.Context, _ provider.Identifiers, p provider.Principal, cutoff time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cutoffs = append(s.cutoffs, cutoff)
	if err := s.refuse[p.ID]; err != nil {
		return err
	}
	s.deleted = append(s.deleted, p.ID)
	return nil
}

// leftPrincipals are a cloud's principals: one a dead run left and two its
// filter keeps.
func leftPrincipals() []provider.Principal {
	created := now.Add(-13 * time.Hour)
	return []provider.Principal{
		{Kind: "graph:application", ID: "app-left", Name: "infraweave-lab-01", CreatedAt: created, Deletion: "soft-deleted"},
		{Kind: "graph:application", ID: "app-foreign", Name: "infraweave-lab-02", CreatedAt: created, Keep: provider.KeepOwner},
		{Kind: "graph:application", ID: "app-recent", Name: "infraweave-lab-03", CreatedAt: now.Add(-time.Hour), Keep: provider.KeepRecent},
	}
}

func (f *fixture) sweeping(principals []provider.Principal) *sweeping {
	s := &sweeping{Provider: f.providers["azure"], principals: principals, refuse: map[string]error{}}
	f.registry.Register(s)
	return s
}

// The sweep deletes what the filter admits, records it under its cloud in
// reap.json beside what is kept, and asks the cloud with a cutoff the
// longest run before the reap started.
func TestUnitReapRecordsEachPrincipalSweepUnderItsCloud(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	s := f.sweeping(leftPrincipals())
	r := f.reap(t)
	if !r.Passed {
		t.Fatalf("the reap did not pass: %+v", r)
	}
	ttl, err := reap.MaxTTL()
	if err != nil {
		t.Fatal(err)
	}
	cutoff := now.Add(-ttl)
	if r.Clouds[0].Principals != nil {
		t.Errorf("aws, which sweeps none, records %+v", r.Clouds[0].Principals)
	}
	got := r.Clouds[1].Principals
	if got == nil || !got.Cutoff.Equal(cutoff) {
		t.Fatalf("azure's sweep is %+v, want one at %s", got, cutoff)
	}
	if len(got.Deleted) != 1 || got.Deleted[0].ID != "app-left" || got.Deleted[0].Name != "infraweave-lab-01" || got.Deleted[0].Reason != "" ||
		got.Deleted[0].Deletion != "soft-deleted" {
		t.Errorf("deleted %+v", got.Deleted)
	}
	kept := map[string]string{}
	for _, k := range got.Kept {
		kept[k.ID] = k.Reason
	}
	if len(kept) != 2 || kept["app-foreign"] != provider.KeepOwner || kept["app-recent"] != provider.KeepRecent {
		t.Errorf("kept %+v", got.Kept)
	}
	if len(got.Remaining) != 0 || got.Error != "" {
		t.Errorf("remaining %+v, error %q", got.Remaining, got.Error)
	}
	if !slices.Equal(s.deleted, []string{"app-left"}) {
		t.Errorf("the cloud deleted %v", s.deleted)
	}
	for _, c := range s.cutoffs {
		if !c.Equal(cutoff) {
			t.Errorf("the cloud was asked with the cutoff %s, want %s", c, cutoff)
		}
	}
	var written reap.Report
	f.read(t, reap.ReportFile, &written)
	if p := written.Clouds[1].Principals; p == nil || len(p.Deleted) != 1 || p.Deleted[0].Deletion != "soft-deleted" || len(p.Kept) != 2 {
		t.Errorf("reap.json records azure's sweep as %+v", p)
	}
}

func TestUnitReapDryRunDeletesNoPrincipal(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	s := f.sweeping(leftPrincipals())
	f.settings.DryRun = true
	r := f.reap(t)
	got := r.Clouds[1].Principals
	if !r.Passed || len(s.deleted) != 0 || len(got.Deleted) != 0 || len(got.Remaining) != 1 || got.Remaining[0].ID != "app-left" {
		t.Errorf("a dry run passed=%t, deleted %v, recorded %+v", r.Passed, s.deleted, got)
	}
}

func TestUnitReapFailsAPrincipalSweepThatCannotListOrDelete(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	s := f.sweeping(nil)
	s.listErr = provider.ErrUnavailable
	r := f.reap(t)
	if got := r.Clouds[1].Principals; r.Passed || got == nil || !strings.Contains(got.Error, provider.ErrUnavailable.Error()) {
		t.Errorf("a refused listing: passed=%t, recorded %+v", r.Passed, got)
	}

	f = newFixture(t)
	s = f.sweeping(leftPrincipals())
	s.refuse["app-left"] = errors.New("graph answered 403")
	r = f.reap(t)
	got := r.Clouds[1].Principals
	if r.Passed || len(got.Deleted) != 0 || len(got.Remaining) != 1 || got.Remaining[0].Reason != "graph answered 403" ||
		!strings.Contains(got.Error, "graph answered 403") {
		t.Errorf("a refused delete: passed=%t, recorded %+v", r.Passed, got)
	}
	out, err := execute(t, f, reap.Settings{
		CloudIdentifiers: f.settings.CloudIdentifiers, RunState: f.settings.RunState, Directory: filepath.Join(t.TempDir(), "again"),
		Terraform: "terraform", Bound: reap.DefaultBound,
	})
	if !errors.Is(err, reap.ErrRemaining) || !strings.Contains(out, "azure integration principals 0 deleted 2 kept 1 remaining\n") {
		t.Errorf("the command returned %v and printed:\n%s", err, out)
	}
}
