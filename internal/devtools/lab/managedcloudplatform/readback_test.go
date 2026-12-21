package managedcloudplatform

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
)

// A resource the owner search lists that no journalled inventory entry
// names keeps the readback present to its deadline, and the record and
// the deadline's line name it: no inventory entry is present to name.
func TestUnitAReadbackAtItsDeadlineNamesWhatTheOwnerSearchStillLists(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.rewriteJournal(t, func(d *journal.Deployment) { d.CleanupSeconds = 120 })
	stray := fake.Record{Kind: "stray", ID: "stray-1", Scope: "lab", Labels: map[string]string{fake.OwnerLabel: r.owner}}
	if err := r.clouds["azure"].Put(stray); err != nil {
		t.Fatal(err)
	}
	var c journal.Cleanup
	var err error
	synctest.Test(t, func(t *testing.T) { c, err = r.down(t, DownOptions{}) })
	errorIs(t, err, ErrCleanup)
	rb := cloudOf(t, c, "azure").Readback
	i := slices.IndexFunc(rb.Checks, func(c Check) bool { return c.Check == readOwnerSearch })
	if rb.Reason != "still present at the deadline" || i < 0 || rb.Checks[i].Unjournalled != "stray stray-1" {
		t.Errorf("azure's readback %+v", rb)
	}
	if want := "readback: still present at the deadline: stray stray-1"; !strings.Contains(r.progress.String(), want) {
		t.Errorf("the progress lacks %q:\n%s", want, r.progress.String())
	}
}
