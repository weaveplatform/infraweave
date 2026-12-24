package onboard

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// deletable matches a request that deletes or reads back one thing
// offboarding removes, never a listing.
var deletable = regexp.MustCompile(
	`^/(api/v1/(stacks|modules|terraform-providers|contexts|policies|[a-z-]+-integrations|worker-pools|spaces|api-keys)|operator/v1/organizations)/[^/]+$`,
)

// removals are the deletions and readbacks the platform received from the
// request numbered from on, as "METHOD path", in order.
func (f *fake) removals(from int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var calls []string
	for _, req := range f.requests[from:] {
		if req.host == "platform" && (req.method == http.MethodDelete || req.method == http.MethodGet) && deletable.MatchString(req.path) {
			calls = append(calls, req.method+" "+req.path)
		}
	}
	return calls
}

// sent is how many requests the platform and the provider have received.
func (f *fake) sent() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// recorder keeps each list RecordLeftovers received and how many requests
// had been sent when it did.
type recorder struct {
	f     *fake
	lists [][]string
	at    []int
	err   error
	// then, when set, runs after each record.
	then func()
}

func (r *recorder) record(leftovers []string) error {
	r.lists = append(r.lists, leftovers)
	r.at = append(r.at, r.f.sent())
	if r.then != nil {
		r.then()
	}
	return r.err
}

// offboardRecorded offboards what onboarding created on f, recording the
// leftovers into rec, from the request it returns on.
func offboardRecorded(t *testing.T, f *fake, record Record, rec *recorder) (Offboarded, int, error) {
	t.Helper()
	c := f.config()
	c.RecordLeftovers = rec.record
	from := f.sent()
	done, err := Offboard(context.Background(), c, record)
	return done, from, err
}

// deleteAndReadBack is the delete of path followed by its readback.
func deleteAndReadBack(path string) []string {
	return []string{http.MethodDelete + " " + path, http.MethodGet + " " + path}
}

// Each account's leftover stacks go first, then its Azure and its AWS
// integrations, then the run space and the keys, each read back as 404,
// and the organizations last; a stack without the scenario prefix is
// left to its organization's deletion.
func TestUnitOffboardDeletesStacksThenIntegrationsThenTheOrganization(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	runSpace := r.record.RunSpaceID
	stack := f.addEntity(stacksRoute, AccountSlug, "acc-0a1b2c3d-web", runSpace)
	f.addEntity(stacksRoute, AccountSlug, "kept", runSpaceParent)
	azure := f.addEntity(azureRoute, AccountSlug, "acc-0a1b2c3d-entra", runSpace)
	aws := f.addEntity(awsRoute, AccountSlug, "fed-aws-server", runSpace)
	far := f.addEntity(stacksRoute, OtherOrgAccount, "acc-0a1b2c3d-far", OtherOrgAccount)

	rec := &recorder{f: f}
	done, from, err := offboardRecorded(t, f, r.record, rec)
	if !errors.Is(err, ErrLeftovers) {
		t.Fatalf("err = %v; want the leftovers", err)
	}

	slug, other := OrganizationSlug(testOwner), OtherOrganizationSlug(testOwner)
	lab, otherAccount, otherOrg := r.record.Organizations[0].Accounts[0], r.record.Organizations[0].Accounts[1], r.record.Organizations[1].Accounts[0]
	want := slices.Concat(
		[]string{"GET /operator/v1/organizations/" + slug},
		deleteAndReadBack("/api/v1/stacks/"+stack),
		deleteAndReadBack("/api/v1/azure-integrations/"+azure),
		deleteAndReadBack("/api/v1/aws-integrations/"+aws),
		deleteAndReadBack("/api/v1/spaces/"+runSpace),
		deleteAndReadBack("/api/v1/api-keys/"+lab.Keys[WorkerPoolController]),
		deleteAndReadBack("/api/v1/api-keys/"+lab.Keys[AccountAdmin]),
		deleteAndReadBack("/api/v1/api-keys/"+lab.Keys[NoRole]),
		deleteAndReadBack("/api/v1/api-keys/"+otherAccount.Keys[OtherAccount]),
		[]string{"GET /operator/v1/organizations/" + other},
		deleteAndReadBack("/api/v1/stacks/"+far),
		deleteAndReadBack("/api/v1/api-keys/"+otherOrg.Keys[OtherOrg]),
		deleteAndReadBack("/operator/v1/organizations/"+slug),
		deleteAndReadBack("/operator/v1/organizations/"+other),
	)
	if got := f.removals(from); !slices.Equal(got, want) {
		t.Fatalf("removals\n got %v\nwant %v", got, want)
	}

	leftovers := []string{
		"stack acc-0a1b2c3d-web in " + AccountSlug, "azure integration acc-0a1b2c3d-entra in " + AccountSlug,
		"aws integration fed-aws-server in " + AccountSlug, "stack acc-0a1b2c3d-far in " + OtherOrgAccount,
	}
	if !slices.Equal(done.Leftovers, leftovers) || !slices.Contains(done.Absent, "stack "+stack) ||
		!slices.Contains(done.Absent, "azure integration "+azure) || !slices.Contains(done.Absent, "aws integration "+aws) ||
		done.Absent[len(done.Absent)-1] != "organization "+other {
		t.Fatalf("offboarded %+v", done)
	}
	// Each account listed hands over everything found so far.
	if len(rec.lists) != 3 || !slices.Equal(rec.lists[0], leftovers[:3]) || !slices.Equal(rec.lists[1], leftovers[:3]) ||
		!slices.Equal(rec.lists[2], leftovers) {
		t.Fatalf("recorded %v", rec.lists)
	}
	if len(f.orgs) != 0 || len(f.entities) != 0 {
		t.Fatalf("left %d organizations and %d entities", len(f.orgs), len(f.entities))
	}
}

// A stack a gherkin feature scenario left is recorded before anything is
// deleted, then deleted with everything else, and offboarding still
// fails, naming it.
func TestUnitALeftStackIsDeletedAndStillFailsTheRun(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	stack := f.addEntity(stacksRoute, AccountSlug, "acc-0a1b2c3d-left", r.record.RunSpaceID)
	rec := &recorder{f: f}
	done, from, err := offboardRecorded(t, f, r.record, rec)
	named := "stack acc-0a1b2c3d-left in " + AccountSlug
	if !errors.Is(err, ErrLeftovers) || err.Error() != ErrLeftovers.Error()+": "+named {
		t.Fatalf("err = %v; want the leftover named", err)
	}
	noSecret(t, "the error", err.Error())
	if len(rec.lists) == 0 || !slices.Equal(rec.lists[0], []string{named}) {
		t.Fatalf("recorded %v", rec.lists)
	}
	f.mu.Lock()
	deleted := slices.IndexFunc(f.requests, func(s seen) bool {
		return s.method == http.MethodDelete && s.path == "/api/v1/stacks/"+stack
	})
	f.mu.Unlock()
	if deleted < from || deleted < rec.at[0] {
		t.Fatalf("the stack was deleted at request %d, recorded at %d", deleted, rec.at[0])
	}
	if !slices.Equal(done.Leftovers, []string{named}) || !slices.Contains(done.Absent, "stack "+stack) ||
		len(f.entities) != 0 || len(f.orgs) != 0 {
		t.Fatalf("offboarded %+v; left %d entities and %d organizations", done, len(f.entities), len(f.orgs))
	}
}

// A record that cannot be written stops offboarding before anything is
// deleted, so no leak is removed unrecorded.
func TestUnitALeftoverRecordThatCannotBeWrittenDeletesNothing(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	f.addEntity(stacksRoute, AccountSlug, "acc-0a1b2c3d-left", r.record.RunSpaceID)
	rec := &recorder{f: f, err: errors.New("disk full")}
	_, from, err := offboardRecorded(t, f, r.record, rec)
	if err == nil || err.Error() != "record the leftovers: disk full" {
		t.Fatalf("err = %v", err)
	}
	for _, call := range f.removals(from) {
		if strings.HasPrefix(call, http.MethodDelete) {
			t.Fatalf("deleted %s without a record", call)
		}
	}
	if len(f.entities) != 1 || len(f.orgs) != 2 {
		t.Fatalf("left %d entities and %d organizations", len(f.entities), len(f.orgs))
	}
}

// A stack that refuses its deletion, as one with an active run does,
// fails offboarding naming the stack and the answer, and nothing after it
// is deleted: the run space, the keys and the organizations stay for the
// reaper.
func TestUnitARefusedStackDeletionFailsTheTeardownNamingIt(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	stack := f.addEntity(stacksRoute, AccountSlug, "acc-0a1b2c3d-busy", r.record.RunSpaceID)
	f.entities[stacksRoute+"/"+stack].refuse = http.StatusConflict
	rec := &recorder{f: f}
	_, _, err := offboardRecorded(t, f, r.record, rec)
	var refusal *Refused
	if !errors.As(err, &refusal) || refusal.Step != "stack delete" || refusal.Status != http.StatusConflict ||
		err.Error() != "stack acc-0a1b2c3d-busy in "+AccountSlug+": stack delete answered 409" || errors.Is(err, ErrLeftovers) {
		t.Fatalf("err = %v", err)
	}
	if len(rec.lists) != 1 || !slices.Equal(rec.lists[0], []string{"stack acc-0a1b2c3d-busy in " + AccountSlug}) {
		t.Fatalf("recorded %v", rec.lists)
	}
	if len(f.orgs) != 2 || len(f.entities) != 1 || f.spaces[f.accounts[AccountSlug].id+"/"+testOwner] == nil || len(f.keys) == 0 {
		t.Fatal("offboarding went on past a refused stack deletion")
	}
}

// What is already gone counts as done: a leftover another cleanup deleted
// after it was listed, and a whole organization offboarded before, so a
// repeated offboarding passes.
func TestUnitARepeatedTeardownPasses(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	gone := f.addEntity(stacksRoute, AccountSlug, "acc-0a1b2c3d-gone", r.record.RunSpaceID)
	f.addEntity(awsRoute, AccountSlug, "acc-0a1b2c3d-role", "")
	rec := &recorder{f: f}
	rec.then = func() {
		f.mu.Lock()
		delete(f.entities, stacksRoute+"/"+gone)
		f.mu.Unlock()
	}
	if _, _, err := offboardRecorded(t, f, r.record, rec); !errors.Is(err, ErrLeftovers) || len(f.orgs) != 0 || len(f.entities) != 0 {
		t.Fatalf("the first offboarding = %v; left %d organizations", err, len(f.orgs))
	}
	recorded := len(rec.lists)
	again, _, err := offboardRecorded(t, f, r.record, rec)
	if err != nil || !slices.Equal(again.Absent, []string{"organization " + OrganizationSlug(testOwner), "organization " + OtherOrganizationSlug(testOwner)}) ||
		len(again.Leftovers) != 0 || len(rec.lists) != recorded {
		t.Fatalf("the repeated offboarding = %+v, %v after %d records", again, err, len(rec.lists))
	}
}

// A listing offboarding cannot read stops it before anything of the
// account is deleted, naming the listing.
func TestUnitALeftoverListingThatCannotBeReadStopsOffboarding(t *testing.T) {
	for route, kind := range map[string]string{stacksRoute: "stack", azureRoute: "azure integration", awsRoute: "aws integration"} {
		t.Run(route, func(t *testing.T) {
			f := newFake(t)
			r := onboardRun(t, f)
			if r.err != nil {
				t.Fatal(r.err)
			}
			f.fail["GET /api/v1/"+route] = http.StatusServiceUnavailable
			_, _, err := offboardRecorded(t, f, r.record, &recorder{f: f})
			if err == nil || err.Error() != kind+" list answered 503" || len(f.orgs) != 2 {
				t.Fatalf("err = %v with %d organizations left", err, len(f.orgs))
			}
		})
	}
	b := cannedBrowser(t, map[string]string{"/api/v1/stacks": "not json"})
	if _, err := listLeftovers(context.Background(), b, leftoverKinds[0], spaceTree{}); err == nil || err.Error() != "stack list answered 200" {
		t.Fatalf("a listing that is not JSON = %v", err)
	}
}

// A context a gherkin feature scenario left keeps its space from being
// deleted, so it goes after the stacks attached to it and before the run
// space, and is a leftover like a stack.
func TestUnitALeftContextIsDeletedAfterTheStacksAndBeforeTheRunSpace(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	runSpace := r.record.RunSpaceID
	left := f.addEntity(contextsRoute, AccountSlug, "acc-0a1b2c3d-fed-aws-server", runSpace)
	stack := f.addEntity(stacksRoute, AccountSlug, "acc-0a1b2c3d-web", runSpace)
	azure := f.addEntity(azureRoute, AccountSlug, "acc-0a1b2c3d-entra", runSpace)
	rec := &recorder{f: f}
	done, from, err := offboardRecorded(t, f, r.record, rec)
	named := "context acc-0a1b2c3d-fed-aws-server in " + AccountSlug
	if !errors.Is(err, ErrLeftovers) || !strings.Contains(err.Error(), named) {
		t.Fatalf("err = %v; want the left context named", err)
	}
	want := slices.Concat(
		deleteAndReadBack("/api/v1/stacks/"+stack),
		deleteAndReadBack("/api/v1/contexts/"+left),
		deleteAndReadBack("/api/v1/azure-integrations/"+azure),
		deleteAndReadBack("/api/v1/spaces/"+runSpace),
	)
	if got := f.removals(from); len(got) < 1+len(want) || !slices.Equal(got[1:1+len(want)], want) {
		t.Fatalf("removals\n got %v\nwant, after the organization's read, %v", got, want)
	}
	if !slices.Contains(done.Leftovers, named) || !slices.Contains(done.Absent, "context "+left) || len(f.entities) != 0 || len(f.orgs) != 0 {
		t.Fatalf("offboarded %+v; left %d entities and %d organizations", done, len(f.entities), len(f.orgs))
	}
}

// A run space that still holds the run's own worker pool, which its hosting's
// teardown removes, refuses its
// deletion, and the failure carries the platform's reason, which names
// what holds the space.
func TestUnitARefusedRunSpaceDeletionCarriesThePlatformsReason(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	f.addEntity(poolsRoute, AccountSlug, "attached", r.record.RunSpaceID)
	_, err := Offboard(context.Background(), f.config(), r.record)
	var refusal *Refused
	if !errors.As(err, &refusal) || refusal.Step != "run space delete" || refusal.Status != http.StatusUnprocessableEntity ||
		refusal.Detail != spaceHeld || err.Error() != "run space delete answered 422: "+spaceHeld {
		t.Fatalf("err = %v", err)
	}
	noSecret(t, "the error", err.Error())
}

// The reason is the platform's own text, so it is kept to one bounded
// line, and only a problem answer gives one.
func TestUnitARefusalsReasonIsOneBoundedLineOfAProblemAnswer(t *testing.T) {
	problem := http.Header{"Content-Type": {"application/problem+json"}}
	for name, c := range map[string]struct {
		header http.Header
		body   string
		want   string
	}{
		"a problem":           {problem, `{"detail":"context still has attachments"}`, "context still has attachments"},
		"control characters":  {problem, `{"detail":"one\ntwo\u0007 three"}`, "one two three"},
		"a long detail":       {problem, `{"detail":"` + strings.Repeat("a", 2*detailLimit) + `"}`, strings.Repeat("a", detailLimit)},
		"no detail":           {problem, `{"title":"validation failed"}`, ""},
		"not a problem":       {http.Header{"Content-Type": {"application/json"}}, `{"detail":"other"}`, ""},
		"a malformed problem": {problem, `{"detail":`, ""},
	} {
		if got := problemDetail(c.header, []byte(c.body)); got != c.want {
			t.Errorf("%s: %q; want %q", name, got, c.want)
		}
	}
}
