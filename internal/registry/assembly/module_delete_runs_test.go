package assembly

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// moduleRuns records each module whose runs a deletion deletes, and
// whether it was asked in a transaction, answering err.
type moduleRuns struct {
	runsapi.ModuleRuns

	deleting []kernel.ULID
	inTx     bool
	err      error
}

func (m *moduleRuns) Deleting(ctx context.Context, _ kernel.AccountID, module kernel.ULID) error {
	m.deleting = append(m.deleting, module)
	m.inTx = tx.In(ctx)
	return m.err
}

// TestAccDeletingAModuleDeletesItsVersionsAndRuns checks that a module's
// deletion deletes its runs through the runs domain in its transaction,
// with its versions, their test runs and their archives, and that while
// one of its runs is under way nothing is deleted.
//
// ref: decision 0014 § "Storage"
func TestAccDeletingAModuleDeletesItsVersionsAndRuns(t *testing.T) {
	setup := func(t *testing.T) (testRunHarness, *moduleRuns, []kernel.ULID) {
		t.Helper()
		runs := &creator{}
		mr := &moduleRuns{}
		h := newArchiveHarness(t, "network", fstest.MapFS{"network/main.tf": {Data: []byte("terraform {}\n")}},
			DefaultSettings(), func(d *Deps) {
				d.Runs, d.RuntimeConfigs, d.Contexts, d.Environment = runs, runtimeConfigs(), &attached{}, &environment{}
				d.ModuleRuns = mr
			})
		th := testRunHarness{archiveHarness: h, runs: runs}
		active := h.active(t, "0.1.0")
		h.src.mu.Lock()
		h.src.files[configFile] = &fstest.MapFile{Data: []byte("module_version: 0.2.0\ntests:\n  - name: plain\n")}
		h.src.mu.Unlock()
		failed := th.released(t)
		th.end(t, runs.byTitle(t, "plain"), kernel.RunStateFailed, kernel.RunStateApplying, true)
		if got := h.state(t, failed.ID).State; got != version.StateFailed {
			t.Fatalf("the tested version is %s, want FAILED", got)
		}
		return th, mr, []kernel.ULID{active.ID, failed.ID}
	}
	testRuns := func(t *testing.T, h testRunHarness) int {
		t.Helper()
		var n int
		if err := h.db.QueryRow(t.Context(), `SELECT count(*) FROM module_version_test_runs
			WHERE account_id = $1`, h.acct).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	t.Run("deleted", func(t *testing.T) {
		h, mr, versions := setup(t)
		if _, err := h.d.svc.Delete(t.Context(), kernel.Principal{AccountID: h.acct}, "terraform-aws-vpc", kernel.ExpectAny()); err != nil {
			t.Fatalf("Delete = %v", err)
		}
		if len(mr.deleting) != 1 || mr.deleting[0] != h.module || !mr.inTx {
			t.Errorf("the runs domain deleted the runs of %v, in a transaction %t; want the module's once, in one",
				mr.deleting, mr.inTx)
		}
		for _, id := range versions {
			h.gone(t, id)
		}
		if n := testRuns(t, h); n != 0 {
			t.Errorf("%d test runs are left, want none", n)
		}
	})
	t.Run("a run under way", func(t *testing.T) {
		h, mr, versions := setup(t)
		mr.err = fmt.Errorf("%w: 1 runs of module %s", runsapi.ErrModuleRunsActive, h.module)
		_, err := h.d.svc.Delete(t.Context(), kernel.Principal{AccountID: h.acct}, "terraform-aws-vpc", kernel.ExpectAny())
		if !errors.Is(err, runsapi.ErrModuleRunsActive) {
			t.Fatalf("Delete = %v, want ErrModuleRunsActive", err)
		}
		for _, id := range versions {
			if _, err := h.d.ver.Version(t.Context(), h.acct, h.module, id); err != nil {
				t.Errorf("version %s reads %v, want it kept", id, err)
			}
		}
		if live, err := h.objects.Live(t.Context(), objectstore.Modules, h.key(versions[0])); err != nil || !live {
			t.Errorf("Live = %t, %v; want the archive kept", live, err)
		}
		if n := testRuns(t, h); n != 1 {
			t.Errorf("%d test runs are left, want the 1 kept", n)
		}
	})
}
