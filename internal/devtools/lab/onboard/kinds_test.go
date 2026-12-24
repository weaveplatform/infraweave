package onboard

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/spacekinds"
)

// A kind the product guards a space with and offboarding does not delete
// would refuse the run space's deletion at the end of a run.
func TestUnitTheLeftoverKindsAreEveryKindThatKeepsASpace(t *testing.T) {
	var guarded []string
	covered := make([]string, 0, len(leftoverKinds))
	for _, k := range spacekinds.All {
		guarded = append(guarded, k.Lists...)
	}
	for _, k := range leftoverKinds {
		covered = append(covered, k.collection)
	}
	slices.Sort(guarded)
	slices.Sort(covered)
	if !slices.Equal(guarded, covered) {
		t.Errorf("the product guards a space with %q, and offboarding deletes %q", guarded, covered)
	}
}

// Whatever a scenario left in the run space, of any kind and any name, and
// in a space of its own there, is named by the check after its capability
// profile and deleted by offboarding, whose run space deletion then passes.
func TestUnitEveryKindLeftInTheRunSpaceIsNamedAndDeleted(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	runSpace, account := r.record.RunSpaceID, f.accounts[AccountSlug].id
	f.spaces[account+"/outer"] = &fakeSpace{account: account, parent: runSpace}
	f.spaces[account+"/inner"] = &fakeSpace{account: account, parent: "outer"}
	var want []string
	for _, k := range leftoverKinds {
		if k.collection == vcsRoute {
			for provider := range vcsRoutes {
				id := f.addEntity(vcsRoute, AccountSlug, "left "+provider, "inner")
				f.entities[vcsRoute+"/"+id].provider = provider
				want = append(want, k.name+" left "+provider)
			}
			continue
		}
		name := "Left"
		if k.collection == poolsRoute {
			name = "acc-0a1b2c3d-pool"
		}
		f.addEntity(k.collection, AccountSlug, name, runSpace)
		want = append(want, k.name+" "+name)
	}
	want = append(want, "space inner", "space outer")
	slices.Sort(want)
	got, err := Leftovers(context.Background(), f.config(), KeyFile(r.dir, AccountAdmin), runSpace)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("leftovers = %q, %v; want %q", got, err, want)
	}

	done, from, err := offboardRecorded(t, f, r.record, &recorder{f: f})
	if !errors.Is(err, ErrLeftovers) || len(done.Leftovers) != len(want) || len(f.entities) != 0 || len(f.orgs) != 0 {
		t.Fatalf("offboarding = %v, leaving %d entities and %d organizations; leftovers %q", err, len(f.entities), len(f.orgs), done.Leftovers)
	}
	var deleted []string
	for _, call := range f.removals(from) {
		if path, ok := strings.CutPrefix(call, http.MethodDelete+" /api/v1/spaces/"); ok {
			deleted = append(deleted, path)
		}
	}
	if wantSpaces := []string{"inner", "outer", runSpace}; !slices.Equal(deleted, wantSpaces) {
		t.Errorf("the spaces were deleted as %q, want each before its parent: %q", deleted, wantSpaces)
	}
}

// The run's own worker pool stays attached to the run space between
// capability profiles.
func TestUnitTheRunsOwnWorkerPoolIsNoLeftover(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	f.addEntity(poolsRoute, AccountSlug, "aws-1", r.record.RunSpaceID)
	if got, err := Leftovers(context.Background(), f.config(), KeyFile(r.dir, AccountAdmin), r.record.RunSpaceID); err != nil || len(got) != 0 {
		t.Errorf("leftovers = %q, %v; want none", got, err)
	}
}

func TestUnitALeftIntegrationOfAnUnknownProviderFailsOffboardingNamingIt(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	id := f.addEntity(vcsRoute, AccountSlug, "acc-0a1b2c3d-new", r.record.RunSpaceID)
	f.entities[vcsRoute+"/"+id].provider = "ORIGIN"
	if _, _, err := offboardRecorded(t, f, r.record, &recorder{f: f}); err == nil || !strings.Contains(err.Error(), "acc-0a1b2c3d-new") {
		t.Errorf("offboarding = %v; want the integration named", err)
	}
}

func TestUnitASpacesDepthEndsOnACycle(t *testing.T) {
	tree := spaceTree{parent: map[string]string{"a": "b", "b": "a"}}
	if got := tree.depth("a"); got != 2 {
		t.Errorf("depth on a cycle = %d", got)
	}
}
