package reap_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/issue"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// The expiries a test gives a run: still inside its TTL, or past it.
var (
	insideTTL = now.Add(2 * time.Hour)
	pastTTL   = now.Add(-time.Minute)
)

// untouched fails the test unless the run of owner kept every resource
// and its run state, and nothing was destroyed.
func untouched(t *testing.T, f *fixture, owner string, resources int) {
	t.Helper()
	if left := f.left(t); len(left) != resources {
		t.Errorf("the clouds hold %v, want %d resources", left, resources)
	}
	if !slices.Contains(f.stored(t), owner) {
		t.Errorf("the run state of %s went", owner)
	}
	if d := f.destroys(); len(d) != 0 {
		t.Errorf("Terraform destroyed %v", d)
	}
}

// reaped fails the test unless owner was reaped: the clouds and the store
// hold nothing of it.
func reaped(t *testing.T, f *fixture, r reap.Report, owner string) reap.Owner {
	t.Helper()
	o := ownerOf(t, r, owner)
	if o.Decision != reap.DecisionReaped || o.Error != "" || len(o.Remaining) != 0 {
		t.Errorf("%s: %+v", owner, o)
	}
	if left := f.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
	if slices.Contains(f.stored(t), owner) {
		t.Errorf("the run state of %s outlived its reap", owner)
	}
	return o
}

// A run whose workflow run has completed has nothing left to tear it
// down, so it is taken even inside its TTL.
func TestUnitReapTakesARunWhoseWorkflowRunHasEndedInsideItsTTL(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "4242", insideTTL)
	f.gh.set("4242", "completed")
	r := f.reap(t)
	o := reaped(t, f, r, owner)
	if o.WorkflowRun != "4242" || o.ExpiresAt != insideTTL.Format(time.RFC3339) || o.HostingEnvironment != clouds[0] {
		t.Errorf("%+v", o)
	}
	if !r.Passed {
		t.Errorf("the reap did not pass: %+v", r)
	}
	want := []string{"api", "repos/" + testRepository + "/actions/runs/4242", "--jq", ".status"}
	if calls := f.gh.calls(); len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Errorf("gh was asked %q", calls)
	}
}

// A run whose workflow run is active is never taken, whatever its expiry.
func TestUnitReapNeverTakesARunWhoseWorkflowRunIsActive(t *testing.T) {
	t.Parallel()
	for name, expiresAt := range map[string]time.Time{"inside its TTL": insideTTL, "past its TTL": pastTTL} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, status := range []string{"in_progress", "queued", "waiting"} {
				f := newFixture(t)
				owner := f.provision(t, "77", expiresAt)
				f.gh.set("77", status)
				r := f.reap(t)
				if o := ownerOf(t, r, owner); o.Decision != reap.DecisionSkippedRunActive || o.Error != "" {
					t.Errorf("%s: %+v", status, o)
				}
				if !r.Passed {
					t.Errorf("%s: a skipped run failed the reap: %+v", status, r)
				}
				untouched(t, f, owner, 3)
			}
		})
	}
}

// A workflow run whose status cannot be read fails the owner and touches
// nothing of it.
func TestUnitReapTouchesNothingWhenTheWorkflowRunCannotBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "88", pastTTL)
	f.gh.set("88", failing)
	r := f.reap(t)
	o := ownerOf(t, r, owner)
	if o.Decision != reap.DecisionFailed || !strings.Contains(o.Error, "HTTP 502") || r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	untouched(t, f, owner, 3)

	f = newFixture(t)
	f.put(t, "aws", fake.KindPlatform, "platform/a", labels("iw-lab-0001", "89", pastTTL.Format(time.RFC3339)))
	f.tools.Getenv = func(string) string { return "" }
	r = f.reap(t)
	if o := ownerOf(t, r, "iw-lab-0001"); o.Decision != reap.DecisionFailed || !strings.Contains(o.Error, "GH_REPO") {
		t.Errorf("without GH_REPO: %+v", o)
	}
	if left := f.left(t); len(left) != 1 {
		t.Errorf("without GH_REPO the clouds hold %v", left)
	}
}

// GitHub keeps a workflow run far longer than any TTL, so one it cannot
// find inside the TTL means the wrong repository or token, never an ended
// run.
func TestUnitReapTouchesNothingWhenTheWorkflowRunIsMissingInsideItsTTL(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "99", insideTTL)
	f.gh.set("99", notFound)
	r := f.reap(t)
	o := ownerOf(t, r, owner)
	if o.Decision != reap.DecisionFailed || !strings.Contains(o.Error, "inside the run's TTL") || r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	untouched(t, f, owner, 3)
}

func TestUnitReapTakesARunWhoseWorkflowRunIsMissingPastItsTTL(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "99", pastTTL)
	f.gh.set("99", notFound)
	r := f.reap(t)
	reaped(t, f, r, owner)
	if !r.Passed {
		t.Errorf("%+v", r)
	}
}

// A run started outside a workflow, labelled local or not labelled at
// all, waits for its TTL.
func TestUnitReapSkipsARunStartedOutsideAWorkflowInsideItsTTL(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", insideTTL)
	f.put(t, "azure", fake.KindPlatform, "platform/unlabelled", labels("iw-lab-0002", "", insideTTL.Format(time.RFC3339)))
	r := f.reap(t)
	for _, o := range []string{owner, "iw-lab-0002"} {
		if got := ownerOf(t, r, o); got.Decision != reap.DecisionSkippedInsideTTL {
			t.Errorf("%s: %+v", o, got)
		}
	}
	if o := ownerOf(t, r, owner); o.WorkflowRun != "local" {
		t.Errorf("the journal's workflow-run label %q", o.WorkflowRun)
	}
	untouched(t, f, owner, 4)
	if calls := f.gh.calls(); len(calls) != 0 {
		t.Errorf("gh was asked about a run started outside a workflow: %q", calls)
	}
	if !r.Passed {
		t.Errorf("%+v", r)
	}
}

func TestUnitReapTakesARunStartedOutsideAWorkflowPastItsTTL(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	r := f.reap(t)
	reaped(t, f, r, owner)
	if len(f.gh.calls()) != 0 || !r.Passed {
		t.Errorf("gh %q, report %+v", f.gh.calls(), r)
	}
}

// The teardown resumes the run from the store and destroys its stages
// through their state in reverse: the pool deployment first, then the
// cluster and the hosting deployment side by side, leaving nothing to
// delete directly.
func TestUnitReapDestroysThroughTheRunStateInReverseStageOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	r := f.reap(t)
	o := reaped(t, f, r, owner)
	if got := f.destroys(); len(got) != 3 || got[0] != fake.RootPoolDeployment ||
		!slices.Equal(slices.Sorted(slices.Values(got[1:])), slices.Sorted(slices.Values([]string{fake.RootCluster, fake.RootHosting}))) {
		t.Errorf("destroyed %v, want %s first, then %s and %s", got, fake.RootPoolDeployment, fake.RootCluster, fake.RootHosting)
	}
	want := []string{
		runstate.StageKey(owner, "aws", "worker-cluster"),
		runstate.StageKey(owner, "aws", "worker-pool-deployment"),
		runstate.StageKey(owner, "aws", "hosting-deployment"),
	}
	slices.Sort(want)
	got := slices.Clone(o.StateDestroyed)
	slices.Sort(got)
	if !slices.Equal(got, want) || len(o.Deleted) != 0 {
		t.Errorf("state destroyed %v, deleted %v", o.StateDestroyed, o.Deleted)
	}
	var c journal.Cleanup
	if err := journal.ReadJSON(filepath.Join(f.settings.Directory, owner, journal.CleanupFile), &c); err != nil {
		t.Fatal(err)
	}
	if !c.Passed || c.Platform == nil || c.Platform.Offboarding != managedcloudplatform.SkippedResumed {
		t.Errorf("the resumed cleanup %+v", c)
	}
}

// What no state covers, such as what a run left before its journal
// reached the store, is deleted through the owner label.
func TestUnitReapDeletesDirectlyWhatNoStateCovers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0003"
	l := labels(owner, "local", pastTTL.Format(time.RFC3339))
	f.put(t, "aws", fake.KindCluster, "clusters/left", l)
	f.put(t, "azure", fake.KindNamespace, "clusters/other/namespace/left", l)
	r := f.reap(t)
	o := reaped(t, f, r, owner)
	if len(o.StateDestroyed) != 0 || len(o.Deleted) != 2 {
		t.Errorf("%+v", o)
	}
	if len(f.terraform.Ran()) != 0 {
		t.Errorf("Terraform ran without a journal: %v", f.terraform.Ran())
	}
}

// Each provider's DeletionOrder decides the order, never the order its
// search lists resources in.
func TestUnitReapDeletesInTheProvidersOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0004"
	l := labels(owner, "", pastTTL.Format(time.RFC3339))
	for _, kind := range []string{fake.KindPlatform, fake.KindCluster, fake.KindNamespace} {
		f.put(t, "aws", kind, kind+"/1", l)
	}
	r := f.reap(t)
	o := reaped(t, f, r, owner)
	kinds := make([]string, 0, len(o.Deleted))
	for _, d := range o.Deleted {
		kinds = append(kinds, d.Kind)
	}
	if want := f.providers["aws"].DeletionOrder(); !slices.Equal(kinds, want) {
		t.Errorf("deleted %v, want %v", kinds, want)
	}
}

// A cloud whose label values admit no colon stores the expiry lower cased
// with every colon an underscore; it is read back as the same time.
func TestUnitReapReadsAGCPExpiryLabel(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		label string
		want  time.Time
	}{
		{"2026-12-07t18_00_00z", time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)},
		{"2026-12-07T18:00:00Z", time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)},
		{"2026-12-07T19:00:00+01:00", time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)},
	} {
		if got, err := reap.ParseExpiry(c.label); err != nil || !got.Equal(c.want) {
			t.Errorf("ParseExpiry(%q) = %v, %v", c.label, got, err)
		}
	}
	for _, bad := range []string{"", "tomorrow", "2026-12-07", "2026-12-07t18_00_00_5z"} {
		if _, err := reap.ParseExpiry(bad); err == nil {
			t.Errorf("ParseExpiry(%q) read an expiry", bad)
		}
	}
	f := newFixture(t)
	f.put(t, "azure", fake.KindPlatform, "platform/inside", labels("iw-lab-0005", "local", "2026-12-07t18_00_00z"))
	f.put(t, "azure", fake.KindPlatform, "platform/past", labels("iw-lab-0006", "local", "2026-12-07t11_59_00z"))
	r := f.reap(t)
	if o := ownerOf(t, r, "iw-lab-0005"); o.Decision != reap.DecisionSkippedInsideTTL || o.ExpiresAt != "2026-12-07T18:00:00Z" {
		t.Errorf("inside its TTL: %+v", o)
	}
	if o := ownerOf(t, r, "iw-lab-0006"); o.Decision != reap.DecisionReaped {
		t.Errorf("past its TTL: %+v", o)
	}
	if left := f.left(t); !slices.Equal(left, []string{"azure platform platform/inside"}) {
		t.Errorf("the clouds hold %v", left)
	}
}

// Resources no owner search lists are still found, through the journal
// the store keeps, and the teardown reads them back by their IDs.
func TestUnitReapFindsUnlabelledResourcesThroughTheRemoteJournal(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	for _, kind := range []string{fake.KindNamespace, fake.KindCluster, fake.KindPlatform} {
		f.providers["aws"].Hide(kind)
	}
	if listed, err := f.providers["aws"].LabResources(t.Context(), nil); err != nil || len(listed) != 0 {
		t.Fatalf("the owner search lists %v %v", listed, err)
	}
	r := f.reap(t)
	o := reaped(t, f, r, owner)
	if len(o.StateDestroyed) != 3 {
		t.Errorf("%+v", o)
	}
}

// An owner with no readable expiry is expired: every run sets one, so a
// labelled resource without one is no live run's. Its workflow run still
// decides as for any run.
func TestUnitReapTreatsAnOwnerWithoutAnExpiryAsExpired(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.put(t, "aws", fake.KindPlatform, "platform/none", labels("iw-lab-0007", "local", ""))
	f.put(t, "aws", fake.KindPlatform, "platform/garbled", labels("iw-lab-0008", "", "soon"))
	f.put(t, "aws", fake.KindPlatform, "platform/active", labels("iw-lab-0009", "501", ""))
	f.put(t, "aws", fake.KindPlatform, "platform/missing", labels("iw-lab-0010", "502", ""))
	f.gh.set("501", "in_progress")
	f.gh.set("502", notFound)
	r := f.reap(t)
	for owner, want := range map[string]string{
		"iw-lab-0007": reap.DecisionReaped, "iw-lab-0008": reap.DecisionReaped,
		"iw-lab-0009": reap.DecisionSkippedRunActive, "iw-lab-0010": reap.DecisionReaped,
	} {
		if o := ownerOf(t, r, owner); o.Decision != want || o.ExpiresAt != "" {
			t.Errorf("%s: %+v, want %s", owner, o, want)
		}
	}
	if left := f.left(t); !slices.Equal(left, []string{"aws platform platform/active"}) {
		t.Errorf("the clouds hold %v", left)
	}
}

// prefixSearch is a provider whose owner search also lists owners whose
// name starts with the owner's: a delete must still name the owner
// exactly.
type prefixSearch struct{ *fake.Provider }

func (p prefixSearch) Owned(ctx context.Context, ids provider.Identifiers, owner string) ([]provider.Resource, error) {
	all, err := p.LabResources(ctx, ids)
	var out []provider.Resource
	for _, r := range all {
		if strings.HasPrefix(r.Owner, owner) {
			out = append(out, r)
		}
	}
	return out, err //nolint:wrapcheck // the fake's own error
}

func TestUnitReapNeverDeletesAnotherOwnersResource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.registry.Register(prefixSearch{f.providers["aws"]})
	taken, other := "iw-lab-00aa", "iw-lab-00aab"
	f.put(t, "aws", fake.KindCluster, "clusters/taken", labels(taken, "", pastTTL.Format(time.RFC3339)))
	f.put(t, "aws", fake.KindCluster, "clusters/other", labels(other, "601", pastTTL.Format(time.RFC3339)))
	f.put(t, "azure", fake.KindCluster, "clusters/other", labels(other, "601", pastTTL.Format(time.RFC3339)))
	f.gh.set("601", "in_progress")
	r := f.reap(t)
	if o := ownerOf(t, r, taken); o.Decision != reap.DecisionReaped || len(o.Deleted) != 1 || o.Deleted[0].ID != "clusters/taken" {
		t.Errorf("%s: %+v", taken, o)
	}
	if o := ownerOf(t, r, other); o.Decision != reap.DecisionSkippedRunActive {
		t.Errorf("%s: %+v", other, o)
	}
	if left := f.left(t); !slices.Equal(left, []string{"aws cluster clusters/other", "azure cluster clusters/other"}) {
		t.Errorf("the clouds hold %v", left)
	}
}

// A teardown whose stages each take nearly their sized destroy bound, as
// a slow cloud's do, still ends within the reaper's default bound, with
// time left for its direct deletes and readback: the pool deployment's
// 9 minutes and then the hosting deployment's 24 beside the cluster's 14.
func TestUnitAReapOfASlowTeardownEndsWithinTheDefaultBound(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	rt, ok := f.tools.Commands.(*router)
	if !ok {
		t.Fatalf("the fixture's commands are a %T", f.tools.Commands)
	}
	rt.slow = map[string]time.Duration{
		fake.RootPoolDeployment: 9 * time.Minute, fake.RootCluster: 14 * time.Minute, fake.RootHosting: 24 * time.Minute,
	}
	var r reap.Report
	synctest.Test(t, func(t *testing.T) { r = f.reap(t) })
	reaped(t, f, r, owner)
}

// The reaper's default bound holds the longest teardown the sized
// destroy bounds allow, and its direct deletes and readback after it.
func TestUnitTheReapersDefaultBoundCoversTheLongestTeardown(t *testing.T) {
	t.Parallel()
	if longest := managedcloudplatform.LongestTeardown(); reap.DefaultBound < longest+10*time.Minute {
		t.Errorf("the default bound %s leaves less than 10 minutes after the longest teardown, %s", reap.DefaultBound, longest)
	}
}

// A resource that outlasts the bound fails the reap: it is reported as
// remaining after a readback every ReadbackInterval for the whole bound.
func TestUnitReapFailsWhenAResourceRemains(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0011"
	f.put(t, "aws", "bucket", "buckets/left", labels(owner, "local", pastTTL.Format(time.RFC3339)))
	var r reap.Report
	var elapsed time.Duration
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		r = f.reap(t)
		elapsed = time.Since(started)
	})
	o := ownerOf(t, r, owner)
	if o.Decision != reap.DecisionFailed || r.Passed || len(o.Remaining) != 1 || o.Remaining[0].Outcome != managedcloudplatform.Present ||
		!strings.Contains(o.Error, "aws bucket buckets/left") {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	if elapsed != reap.DefaultBound {
		t.Errorf("the readback gave up after %s, want the bound %s", elapsed, reap.DefaultBound)
	}
}

// A readback that cannot be read is never absent: the owner fails, what
// its cloud last listed is unknown, and a cloud that listed nothing of it
// is unknown itself. A listing that fails fails the reap too.
func TestUnitReapNeverReadsAnUnavailableReadbackAsAbsent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0012"
	f.put(t, "aws", fake.KindCluster, "clusters/unread", labels(owner, "local", pastTTL.Format(time.RFC3339)))
	for _, cloud := range clouds {
		f.providers[cloud].Unavailable("Owned")
		f.providers[cloud].Unavailable("Owned")
	}
	r := f.reap(t)
	o := ownerOf(t, r, owner)
	want := []reap.Resource{
		{Cloud: "aws", Kind: fake.KindCluster, ID: "clusters/unread", Scope: "region", Outcome: managedcloudplatform.Unknown},
		{Cloud: "azure", Outcome: managedcloudplatform.Unknown},
	}
	if o.Decision != reap.DecisionFailed || !slices.Equal(o.Remaining, want) || !strings.Contains(o.Error, provider.ErrUnavailable.Error()) || r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	if left := f.left(t); !slices.Equal(left, []string{"aws cluster clusters/unread"}) {
		t.Errorf("the clouds hold %v", left)
	}

	f = newFixture(t)
	f.put(t, "aws", fake.KindCluster, "clusters/listed", labels("iw-lab-0013", "local", pastTTL.Format(time.RFC3339)))
	f.providers["azure"].Unavailable("LabResources")
	r = f.reap(t)
	if r.Passed || !strings.Contains(r.Error, "azure lab resources") || ownerOf(t, r, "iw-lab-0013").Decision != reap.DecisionReaped {
		t.Errorf("a listing that failed: %+v", r)
	}
}

// The run state outlives a reap that leaves anything: a later reap
// resumes from it.
func TestUnitReapKeepsTheRunStateWhileAnythingRemains(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	f.put(t, "aws", "bucket", "buckets/left", labels(owner, "local", pastTTL.Format(time.RFC3339)))
	f.settings.Bound = 2 * time.Minute
	var r reap.Report
	synctest.Test(t, func(t *testing.T) { r = f.reap(t) })
	o := ownerOf(t, r, owner)
	if o.Decision != reap.DecisionFailed || len(o.Remaining) != 1 || r.Passed {
		t.Errorf("%+v", o)
	}
	if !slices.Contains(f.stored(t), owner) {
		t.Errorf("the run state went while %v remains", f.left(t))
	}
	if raw, ok, err := f.store.Get(t.Context(), runstate.JournalKey(owner)); err != nil || !ok || len(raw) == 0 {
		t.Errorf("the journal went: %v %v", ok, err)
	}
}

// Once the readback finds nothing, the run state goes, also for an owner
// whose store holds no journal.
func TestUnitReapRemovesTheRunStateOnceReadbackFindsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	partial := "iw-lab-0014"
	if err := f.store.Put(t.Context(), runstate.OwnerKey(partial)+"/hosting/variables.tfvars.json", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	f.put(t, "aws", fake.KindCluster, "clusters/lagging", labels(partial, "local", pastTTL.Format(time.RFC3339)))
	f.providers["aws"].Lag(fake.KindCluster, 2)
	var r reap.Report
	synctest.Test(t, func(t *testing.T) { r = f.reap(t) })
	reaped(t, f, r, owner)
	reaped(t, f, r, partial)
	if owners := f.stored(t); len(owners) != 0 || !r.Passed {
		t.Errorf("the store still holds %v; %+v", owners, r)
	}
}

// A dry run decides on every owner and changes nothing.
func TestUnitReapDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "4242", insideTTL)
	f.gh.set("4242", "completed")
	f.put(t, "azure", fake.KindPlatform, "platform/left", labels("iw-lab-0015", "", pastTTL.Format(time.RFC3339)))
	f.put(t, "azure", fake.KindPlatform, "platform/live", labels("iw-lab-0016", "", insideTTL.Format(time.RFC3339)))
	f.settings.DryRun = true
	r := f.reap(t)
	for o, want := range map[string]string{
		owner: reap.DecisionReap, "iw-lab-0015": reap.DecisionReap, "iw-lab-0016": reap.DecisionSkippedInsideTTL,
	} {
		if got := ownerOf(t, r, o); got.Decision != want || len(got.Deleted) != 0 || len(got.StateDestroyed) != 0 {
			t.Errorf("%s: %+v, want %s", o, got, want)
		}
	}
	if o := ownerOf(t, r, owner); len(o.Remaining) != 3 {
		t.Errorf("the dry run reports %v of the provisioned run", o.Remaining)
	}
	untouched(t, f, owner, 5)
	var written reap.Report
	f.read(t, reap.ReportFile, &written)
	if !written.DryRun || !written.Passed || len(written.Owners) != 3 {
		t.Errorf("reap.json %+v", written)
	}
}

// Every registered cloud needs its identifiers, and nothing else is
// accepted; a refusal happens before anything is read or touched.
func TestUnitReapRequiresIdentifiersForEveryCloud(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.put(t, "aws", fake.KindPlatform, "platform/kept", labels("iw-lab-0017", "", pastTTL.Format(time.RFC3339)))
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"account":"acct-aws-7f3a9c","project":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"a cloud left out":      {[]string{"aws=" + f.files["aws"]}, "no file names azure"},
		"an unregistered cloud": {append(slices.Clone(f.settings.CloudIdentifiers), "gcp="+f.files["aws"]), "no provider is registered"},
		"a cloud named twice":   {append(slices.Clone(f.settings.CloudIdentifiers), "aws="+f.files["aws"]), "named twice"},
		"a relative path":       {[]string{"aws=aws.json", "azure=" + f.files["azure"]}, "not an absolute path"},
		"no cloud":              {[]string{"=" + f.files["aws"]}, "not <cloud>=<absolute path>"},
		"refused identifiers":   {[]string{"aws=" + bad, "azure=" + f.files["azure"]}, "project is not an identifier"},
		"a missing file":        {[]string{"aws=" + filepath.Join(t.TempDir(), "gone.json"), "azure=" + f.files["azure"]}, "unreadable"},
	} {
		s := f.settings
		s.CloudIdentifiers = c.args
		_, err := reap.Reap(t.Context(), s, f.tools)
		if !errors.Is(err, reap.ErrReap) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(f.settings.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused reap made its directory: %v", err)
	}
	if left := f.left(t); len(left) != 1 || len(f.gh.calls()) != 0 {
		t.Errorf("a refused reap touched %v, asked gh %q", left, f.gh.calls())
	}
}

// No record shows a value that names an account, even inside a
// resource's ID.
func TestUnitReapRedactsIdentifiersFromItsReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0018"
	f.put(t, "aws", fake.KindCluster, "accounts/"+account("aws")+"/clusters/left", labels(owner, "", pastTTL.Format(time.RFC3339)))
	f.put(t, "azure", "bucket", "accounts/"+account("azure")+"/buckets/left", labels(owner, "", pastTTL.Format(time.RFC3339)))
	f.settings.Bound = time.Millisecond
	f.reap(t)
	for _, name := range []string{reap.ReportFile, reap.ResultFile} {
		text := f.read(t, name, nil)
		for _, cloud := range clouds {
			if strings.Contains(text, account(cloud)) {
				t.Errorf("%s shows the account of %s:\n%s", name, cloud, text)
			}
		}
		if !strings.Contains(text, "accounts/[account]/") {
			t.Errorf("%s does not name the redacted account:\n%s", name, text)
		}
	}
}

// result.json is the journal.Result the issue command files a failed
// reap from: one phase per owner reap did not skip.
func TestUnitReapWritesAResultTheIssueCommandReads(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	failed, taken, skipped := "iw-lab-0019", "iw-lab-0020", "iw-lab-0021"
	f.put(t, "aws", "bucket", "buckets/left", labels(failed, "", pastTTL.Format(time.RFC3339)))
	f.put(t, "aws", fake.KindCluster, "clusters/taken", labels(taken, "", pastTTL.Format(time.RFC3339)))
	f.put(t, "aws", fake.KindCluster, "clusters/live", labels(skipped, "", insideTTL.Format(time.RFC3339)))
	f.settings.Bound = time.Millisecond
	r := f.reap(t)
	var result journal.Result
	if err := journal.ReadJSON(filepath.Join(f.settings.Directory, reap.ResultFile), &result); err != nil {
		t.Fatal(err)
	}
	if result.CapabilityProfile != reap.CapabilityProfile || result.Revision != revision || result.Passed || r.Passed {
		t.Errorf("result.json %+v", result)
	}
	want := []journal.Phase{
		{Name: failed, Error: "1 resources remain: aws bucket buckets/left"},
		{Name: taken, Passed: true},
	}
	if !slices.Equal(result.Phases, want) {
		t.Errorf("phases %+v, want %+v", result.Phases, want)
	}
	body := issue.Body(&result, nil, func(name string) string {
		return map[string]string{"GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": testRepository, "GITHUB_RUN_ID": "7"}[name]
	})
	for _, line := range []string{
		"The " + reap.CapabilityProfile + " run failed at " + revision,
		"- `" + failed + "`: 1 resources remain: aws bucket buckets/left",
	} {
		if !strings.Contains(body, line) {
			t.Errorf("the issue body lacks %q:\n%s", line, body)
		}
	}
	if strings.Contains(body, skipped) || strings.Contains(body, taken) {
		t.Errorf("the issue body names an owner that did not fail:\n%s", body)
	}
}

// An owner whose journal or labels cannot say which run it is fails, and
// nothing of it is touched: a journal the store cannot read, one that
// does not decode, one that names another owner, resources that name two
// workflow runs and an owner label of another form.
func TestUnitReapTouchesNothingOfARunItCannotRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	source := f.provision(t, "", pastTTL)
	raw, ok, err := f.store.Get(t.Context(), runstate.JournalKey(source))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := f.store.Delete(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	unreadable, garbled, borrowed := "iw-lab-0040", "iw-lab-0041", "iw-lab-0042"
	if err := os.MkdirAll(filepath.Join(string(f.store), filepath.FromSlash(runstate.JournalKey(unreadable))), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Put(t.Context(), runstate.JournalKey(garbled), []byte("{")); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Put(t.Context(), runstate.JournalKey(borrowed), raw); err != nil {
		t.Fatal(err)
	}
	f.put(t, "azure", fake.KindCluster, "clusters/one", labels("iw-lab-0043", "701", pastTTL.Format(time.RFC3339)))
	f.put(t, "azure", fake.KindNamespace, "clusters/one/namespace/two", labels("iw-lab-0043", "702", pastTTL.Format(time.RFC3339)))
	f.put(t, "azure", fake.KindCluster, "clusters/odd", labels("not-an-owner", "", pastTTL.Format(time.RFC3339)))
	r := f.reap(t)
	for owner, why := range map[string]string{
		unreadable: "the run-state journal", garbled: "invalid deployment journal", borrowed: "names " + source,
		"iw-lab-0043": "701, 702", "not-an-owner": "another form",
	} {
		if o := ownerOf(t, r, owner); o.Decision != reap.DecisionFailed || !strings.Contains(o.Error, why) {
			t.Errorf("%s: %+v, want an error naming %q", owner, o, why)
		}
	}
	// The journal's own run, its run state gone, is still reaped by its labels.
	if o := ownerOf(t, r, source); o.Decision != reap.DecisionReaped || len(o.Deleted) != 3 {
		t.Errorf("%s: %+v", source, o)
	}
	if left := f.left(t); len(left) != 3 || r.Passed {
		t.Errorf("the clouds hold %v; passed=%t", left, r.Passed)
	}
	if d := f.destroys(); len(d) != 0 || len(f.gh.calls()) != 0 {
		t.Errorf("destroyed %v, asked gh %q", d, f.gh.calls())
	}
}

// guarded is a provider that is no Reaper: it lists no run's resources and
// deletes nothing, so what it still finds of an owner remains.
type guarded struct{ provider.Provider }

func TestUnitReapReportsWhatACloudWithoutAReaperStillHolds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.registry.Register(guarded{f.providers["azure"]})
	owner := "iw-lab-0044"
	f.put(t, "aws", fake.KindCluster, "clusters/taken", labels(owner, "", pastTTL.Format(time.RFC3339)))
	f.put(t, "azure", fake.KindCluster, "clusters/held", labels(owner, "", pastTTL.Format(time.RFC3339)))
	f.put(t, "azure", fake.KindCluster, "clusters/unseen", labels("iw-lab-0045", "", pastTTL.Format(time.RFC3339)))
	f.settings.Bound = time.Millisecond
	r := f.reap(t)
	o := ownerOf(t, r, owner)
	want := []reap.Resource{{Cloud: "azure", Kind: fake.KindCluster, ID: "clusters/held", Scope: "region", Outcome: managedcloudplatform.Present}}
	if o.Decision != reap.DecisionFailed || len(o.Deleted) != 1 || !slices.Equal(o.Remaining, want) || r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	for _, other := range r.Owners {
		if other.Owner == "iw-lab-0045" {
			t.Errorf("a cloud without a Reaper contributed an owner: %+v", other)
		}
	}
}

// The report names every registered cloud, in registry order, with the
// count its listing returned.
func TestUnitReapReportCloudsHoldsEveryRegisteredCloudRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	expiry := pastTTL.Format(time.RFC3339)
	f.put(t, "aws", fake.KindCluster, "clusters/one", labels("iw-lab-0050", "", expiry))
	f.put(t, "aws", fake.KindCluster, "clusters/two", labels("iw-lab-0051", "", expiry))
	f.put(t, "azure", fake.KindCluster, "clusters/three", labels("iw-lab-0052", "", expiry))
	f.settings.DryRun = true
	r := f.reap(t)
	want := []reap.CloudReport{{Cloud: "aws", Read: true, Resources: 2}, {Cloud: "azure", Read: true, Resources: 1}}
	if !slices.Equal(r.Clouds, want) || !r.Passed {
		t.Errorf("clouds %+v passed=%t", r.Clouds, r.Passed)
	}
	var written struct {
		Clouds []reap.CloudReport `json:"clouds"`
	}
	f.read(t, reap.ReportFile, &written)
	if !slices.Equal(written.Clouds, want) {
		t.Errorf("reap.json holds %+v", written.Clouds)
	}
}

// A cloud whose listing fails is recorded as unread with its error, and the
// report does not pass.
func TestUnitReapReportCloudsRecordsAListingThatFailed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.put(t, "aws", fake.KindCluster, "clusters/one", labels("iw-lab-0053", "", pastTTL.Format(time.RFC3339)))
	f.providers["azure"].Unavailable("LabResources")
	f.settings.DryRun = true
	r := f.reap(t)
	if len(r.Clouds) != 2 || r.Clouds[0] != (reap.CloudReport{Cloud: "aws", Read: true, Resources: 1}) {
		t.Fatalf("clouds %+v", r.Clouds)
	}
	azure := r.Clouds[1]
	if azure.Cloud != "azure" || azure.Read || azure.Resources != 0 || !strings.Contains(azure.Error, provider.ErrUnavailable.Error()) || r.Passed {
		t.Errorf("azure %+v passed=%t", azure, r.Passed)
	}
}

// A cloud whose provider cannot list is named and recorded as unread.
func TestUnitReapReportCloudsRecordsAProviderThatCannotList(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.registry.Register(guarded{f.providers["azure"]})
	r := f.reap(t)
	if len(r.Clouds) != 2 || r.Clouds[1].Cloud != "azure" || r.Clouds[1].Read || r.Clouds[1].Error == "" {
		t.Errorf("clouds %+v", r.Clouds)
	}
	if r.Passed {
		t.Error("a reap passed with a cloud it did not read")
	}
}

// A store that lacks a started stage's files cannot be torn down through
// its state: the owner fails and keeps its run state, while what carries
// its label is still deleted directly.
func TestUnitReapDeletesDirectlyWhenTheRunStateIsIncomplete(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := f.provision(t, "", pastTTL)
	if err := os.Remove(filepath.Join(string(f.store), filepath.FromSlash(runstate.StageKey(owner, "aws", "worker-cluster")), "variables.tfvars.json")); err != nil {
		t.Fatal(err)
	}
	r := f.reap(t)
	o := ownerOf(t, r, owner)
	if o.Decision != reap.DecisionFailed || !strings.Contains(o.Error, runstate.ErrIncomplete.Error()) || len(o.Deleted) != 3 {
		t.Errorf("%+v", o)
	}
	if left := f.left(t); len(left) != 0 {
		t.Errorf("the clouds hold %v", left)
	}
	if !slices.Contains(f.stored(t), owner) {
		t.Error("the run state of a failed teardown went")
	}
}

// A delete the cloud refuses fails the owner, and the store's listing
// failing fails the reap.
func TestUnitReapFailsAnOwnerWhoseDeleteIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0046"
	f.put(t, "aws", fake.KindCluster, "clusters/refused", labels(owner, "", pastTTL.Format(time.RFC3339)))
	f.providers["aws"].Unavailable("Delete")
	f.settings.Bound = time.Millisecond
	r := f.reap(t)
	if o := ownerOf(t, r, owner); o.Decision != reap.DecisionFailed || !strings.Contains(o.Error, "aws delete cluster clusters/refused") ||
		len(o.Remaining) != 1 {
		t.Errorf("%+v", o)
	}

	f = newFixture(t)
	if err := os.WriteFile(filepath.Join(string(f.store), "runs"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = f.reap(t)
	if r.Passed || !strings.Contains(r.Error, "the run-state store's owners") {
		t.Errorf("an unlisted store: %+v", r)
	}
}
