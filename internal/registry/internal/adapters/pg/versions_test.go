package pg_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// newVersion is a PENDING version of f's module numbered n at commit.
func newVersion(t *testing.T, f fixture, n, commit string) version.Version {
	t.Helper()
	num, err := version.Parse(n)
	if err != nil {
		t.Fatal(err)
	}
	return version.Version{
		Account: f.acct, Module: f.module, ID: kernel.NewULID(), Number: num,
		State: version.StatePending, Commit: registryapi.Commit{Hash: commit},
		TriggeredBy: "alice", CreatedAt: time.Now(),
	}
}

// TestAccModuleVersionNumberIsFreeOnlyAfterFailure checks the partial
// unique index on a module's numbers: a PENDING or ACTIVE version holds
// its number, under concurrent writers too, a FAILED one frees it for a
// new record, and several versions may share a commit.
//
// ref: Spacelift as observed, 2026-12-19: a failed number is reusable and
// each attempt is a new record; several versions may share one commit
func TestAccModuleVersionNumberIsFreeOnlyAfterFailure(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	s := pg.New(f.db, keys{})

	first := newVersion(t, f, "0.1.0", "c1")
	if err := s.CreateVersion(ctx, first); err != nil {
		t.Fatalf("CreateVersion(0.1.0) = %v", err)
	}
	err := s.CreateVersion(ctx, newVersion(t, f, "0.1.0", "c2"))
	inUse, ok := errors.AsType[*version.InUseError](err)
	if !ok || inUse.Held.ID != first.ID {
		t.Fatalf("second CreateVersion(0.1.0) = %v, want *InUseError naming %s", err, first.ID)
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { errs[i] = s.CreateVersion(ctx, newVersion(t, f, "0.2.0", "c1")) })
	}
	wg.Wait()
	refused := 0
	for _, err := range errs {
		if _, ok := errors.AsType[*version.InUseError](err); ok {
			refused++
		} else if err != nil {
			t.Errorf("concurrent CreateVersion(0.2.0) = %v", err)
		}
	}
	all, err := s.Versions(ctx, f.acct, f.module, version.Page{IncludeFailed: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, v := range all {
		if v.Number.String() == "0.2.0" {
			rows++
		}
	}
	if refused != 1 || rows != 1 {
		t.Errorf("two concurrent CreateVersion(0.2.0): %d refused, %d rows; want 1 and 1", refused, rows)
	}

	if _, err := s.SetVersionState(ctx, f.acct, f.module, first.ID, version.StateFailed); err != nil {
		t.Fatal(err)
	}
	again := newVersion(t, f, "0.1.0", "c1")
	if err := s.CreateVersion(ctx, again); err != nil {
		t.Fatalf("CreateVersion(0.1.0) after its failure = %v", err)
	}
	if again.ID == first.ID {
		t.Fatal("the new 0.1.0 has the failed record's ID")
	}
	all, err = s.Versions(ctx, f.acct, f.module, version.Page{IncludeFailed: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[kernel.ULID]bool{}
	for _, v := range all {
		if v.Number.String() == "0.1.0" {
			ids[v.ID] = true
		}
	}
	if !ids[first.ID] || !ids[again.ID] || len(ids) != 2 {
		t.Errorf("0.1.0 records listed with failed versions = %v, want %s and %s", ids, first.ID, again.ID)
	}

	for _, n := range []string{"0.3.0", "0.3.1"} {
		v := newVersion(t, f, n, "shared")
		if err := s.CreateVersion(ctx, v); err != nil {
			t.Fatalf("CreateVersion(%s) at a shared commit = %v", n, err)
		}
		if _, err := s.SetVersionState(ctx, f.acct, f.module, v.ID, version.StateActive); err != nil {
			t.Fatal(err)
		}
	}
}
