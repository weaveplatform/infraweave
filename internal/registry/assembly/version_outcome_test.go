package assembly

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// testEvents is a real outbox that knows the registry's kinds.
func testEvents(t *testing.T, db pg.DB) *outbox.Outbox {
	t.Helper()
	kinds := outbox.NewKinds()
	if err := RegisterEvents(kinds); err != nil {
		t.Fatal(err)
	}
	return outbox.New(db, queue.New(db), kinds)
}

// releaseTriggers keeps the releases it is asked to evaluate the trigger
// policies of, in a transaction, and fails with err.
type releaseTriggers struct {
	got []kernel.ULID
	err error
}

func (r *releaseTriggers) Enqueue(ctx context.Context, _ kernel.AccountID, _, v kernel.ULID) error {
	if !tx.In(ctx) {
		return errors.New("enqueued outside the transaction that activates the version")
	}
	if r.err != nil {
		return r.err
	}
	r.got = append(r.got, v)
	return nil
}

// runFacts answers every run as FINISHED.
type runFacts struct{ runsapi.CheckFacts }

func (runFacts) Run(_ context.Context, _ kernel.AccountID, run kernel.ULID) (runsapi.CheckRun, error) {
	at := time.Unix(1795130000, 0)
	return runsapi.CheckRun{ID: run, State: kernel.RunStateFinished, CreatedAt: at, UpdatedAt: at}, nil
}

// spaceFacts names every space team.
type spaceFacts struct{}

func (spaceFacts) PolicySpace(_ context.Context, _ kernel.AccountID, id kernel.ULID) (accessapi.PolicySpace, error) {
	return accessapi.PolicySpace{ID: id, Slug: "team", Name: "Team", Labels: []string{}}, nil
}

// outcomes reads the harness's account's module_version events, oldest
// first.
func (h testRunHarness) outcomes(t *testing.T) ([]outbox.Event, []registryapi.VersionUpdated) {
	t.Helper()
	rows, err := h.db.Query(t.Context(), `SELECT schema_version, space, subject_kind, subject_id, sequence, document
		FROM events WHERE account_id = $1 AND kind = $2 ORDER BY occurred_at, id`, h.acct, registryapi.VersionUpdatedKind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var (
		events []outbox.Event
		docs   []registryapi.VersionUpdated
	)
	for rows.Next() {
		var (
			e outbox.Event
			d registryapi.VersionUpdated
		)
		if err := rows.Scan(&e.SchemaVersion, &e.Space, &e.Subject.Kind, &e.Subject.ID, &e.Sequence, &e.Document); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(e.Document, &d); err != nil {
			t.Fatal(err)
		}
		events, docs = append(events, e), append(docs, d)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return events, docs
}

const oneCase = `module_version: 0.1.0
tests:
  - name: plain
`

// TestAccAModuleVersionOutcomeAppendsOneEvent checks that a version
// appends one module_version event when it leaves PENDING, FAILED or
// ACTIVE, with the notification policy's document of the module and the
// version as of that moment, and that nothing else appends one.
//
// ref: decision 0015 § "One event model"; report 19 § 3, § 5
// ref: Spacelift as observed, 2026-12-19: a retest is a new version record; a version fails at its first failed test run
func TestAccAModuleVersionOutcomeAppendsOneEvent(t *testing.T) {
	h := newTestRunHarness(t, oneCase)
	v := h.released(t)
	if events, _ := h.outcomes(t); len(events) != 0 {
		t.Fatalf("a PENDING version appended %+v", events)
	}
	h.end(t, h.runs.byTitle(t, "plain"), kernel.RunStateFailed, kernel.RunStateApplying, true)
	h.runs.got, h.runs.ids = nil, nil
	again, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module})
	if err != nil {
		t.Fatal(err)
	}
	if events, _ := h.outcomes(t); len(events) != 1 {
		t.Fatalf("a failed version and a PENDING one appended %d events, want 1", len(events))
	}
	h.archive(t)
	h.end(t, h.runs.byTitle(t, "plain"), kernel.RunStateFinished, "", true)
	if _, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{
		Account: h.acct, Module: h.module, Number: "0.1.0",
	}); err == nil {
		t.Fatal("a held number was released again")
	}
	m, err := h.d.store.ByID(t.Context(), h.acct, h.module)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.d.ver.Annotate(t.Context(), by(h.acct, "alice"), h.module, again.ID, new("n")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.d.ver.Yank(t.Context(), by(h.acct, "alice"), h.module, again.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.d.ver.Delete(t.Context(), by(h.acct, "alice"), h.module, again.ID); err != nil {
		t.Fatal(err)
	}

	events, docs := h.outcomes(t)
	if len(events) != 2 {
		t.Fatalf("the versions appended %d events, want 2", len(events))
	}
	for i, want := range []struct {
		id     kernel.ULID
		state  version.State
		latest bool
	}{{v.ID, version.StateFailed, false}, {again.ID, version.StateActive, true}} {
		e, d := events[i], docs[i]
		if e.SchemaVersion != registryapi.VersionUpdatedVersion || e.Space != m.Space.String() || e.Sequence != 1 ||
			e.Subject != (outbox.Subject{Kind: "version", ID: want.id.String()}) {
			t.Errorf("event %d is %+v", i, e)
		}
		if d.Version.ID != want.id.String() || d.Version.State != string(want.state) || d.Version.Latest != want.latest ||
			d.Version.Number != "0.1.0" || d.Version.Commit.Hash == "" || d.Version.CreatedAt == 0 {
			t.Errorf("event %d's version is %+v, want %+v", i, d.Version, want)
		}
		if len(d.Version.TestRuns) != 1 || d.Version.TestRuns[0].Title != "plain" || d.Version.TestRuns[0].State != "FINISHED" {
			t.Errorf("event %d's test runs are %+v, want one of the case plain", i, d.Version.TestRuns)
		}
		if d.Module.ID != "terraform-aws-vpc" || d.Module.Name != "vpc" || d.Module.TerraformProvider != "aws" ||
			d.Module.Space.ID != "team" || d.Module.Branch != "main" || d.Module.Repository != "terraform-aws-vpc" {
			t.Errorf("event %d's module is %+v", i, d.Module)
		}
	}
}

// TestAccAVersionWithSeveralCasesAppendsItsFailureOnce checks that a
// version fails, and says so, at its first failed test case, and is silent
// about how the others end.
func TestAccAVersionWithSeveralCasesAppendsItsFailureOnce(t *testing.T) {
	h := newTestRunHarness(t, twoCases)
	h.released(t)
	h.end(t, h.runs.byTitle(t, "plain"), kernel.RunStateFailed, kernel.RunStateApplying, true)
	h.end(t, h.runs.byTitle(t, "broken"), kernel.RunStateFailed, kernel.RunStateApplying, true)
	if _, docs := h.outcomes(t); len(docs) != 1 || docs[0].Version.State != "FAILED" || len(docs[0].Version.TestRuns) != 2 {
		t.Errorf("the version appended %+v, want its failure once, with both test runs", docs)
	}
}

// TestAccAnActiveModuleVersionRequestsItsTriggerPoliciesOnce checks that a
// version asks for its module's trigger policies when it becomes ACTIVE,
// in the activating transaction, and in no other outcome.
//
// ref: decision 0014 § "Module versions", "Events"
func TestAccAnActiveModuleVersionRequestsItsTriggerPoliciesOnce(t *testing.T) {
	h := newTestRunHarness(t, oneCase)
	h.released(t)
	h.end(t, h.runs.byTitle(t, "plain"), kernel.RunStateFailed, kernel.RunStateApplying, true)
	if len(h.triggers.got) != 0 {
		t.Fatalf("a FAILED version asked for %v", h.triggers.got)
	}
	h.runs.got, h.runs.ids = nil, nil
	v := h.released(t)
	run := h.runs.byTitle(t, "plain")
	h.triggers.err = errors.New("queue down")
	if err := tx.Do(t.Context(), h.db, tx.Options{}, func(ctx context.Context) error {
		return h.d.TestHook().Ended(ctx, runsapi.TestEnded{
			Account: h.acct, Module: h.module, Run: run, State: kernel.RunStateFinished, Destroyed: true,
		})
	}); !errors.Is(err, h.triggers.err) {
		t.Fatalf("Ended while the queue is down = %v, want its error", err)
	}
	if got := h.state(t, v.ID).State; got != version.StatePending {
		t.Fatalf("a version whose request failed is %s, want PENDING", got)
	}
	h.triggers.err = nil
	h.end(t, run, kernel.RunStateFinished, "", true)
	h.end(t, run, kernel.RunStateFinished, "", true)
	if !slices.Equal(h.triggers.got, []kernel.ULID{v.ID}) {
		t.Errorf("the ACTIVE version asked for %v, want %s once", h.triggers.got, v.ID)
	}
}

// TestAccARegistryAnswersAReleasesFacts checks the module and version a
// release's trigger policies read, and that a deleted version is gone.
func TestAccARegistryAnswersAReleasesFacts(t *testing.T) {
	h := newTestRunHarness(t, oneCase)
	v := h.released(t)
	h.end(t, h.runs.byTitle(t, "plain"), kernel.RunStateFinished, "", true)
	got, err := h.d.Releases().Release(t.Context(), h.acct, h.module, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m := got.Module; m.ID != "terraform-aws-vpc" || m.Name != "vpc" || m.Branch != "main" || m.TerraformProvider != "aws" ||
		m.Repository != "terraform-aws-vpc" || m.Space.ID != "team" || m.WorkerPool != nil || got.Space.IsZero() {
		t.Errorf("the release's module is %+v", got)
	}
	if ver := got.Version; ver.ID != v.ID.String() || ver.Number != "0.1.0" || ver.State != "ACTIVE" || !ver.Latest ||
		len(ver.TestRuns) != 1 || ver.TestRuns[0].Title != "plain" || ver.CreatedAt.IsZero() || ver.Commit.At.IsZero() {
		t.Errorf("the release's version is %+v", ver)
	}
	if len(got.Consumers) != 0 {
		t.Errorf("the release's consumers are %v, want none", got.Consumers)
	}
	if _, err := h.d.ver.Delete(t.Context(), by(h.acct, "alice"), h.module, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.d.Releases().Release(t.Context(), h.acct, h.module, v.ID); !errors.Is(err, policyapi.ErrReleaseGone) {
		t.Errorf("a deleted version's release = %v, want ErrReleaseGone", err)
	}
	if _, err := h.d.Releases().Release(t.Context(), h.acct, kernel.NewULID(), v.ID); !errors.Is(err, policyapi.ErrReleaseGone) {
		t.Errorf("a deleted module's release = %v, want ErrReleaseGone", err)
	}
}

// heldStacks is the stacks domain, which has every stack.
type heldStacks struct{ stacksapi.Stacks }

func (heldStacks) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

// The states a stack's run is in after uses.
const (
	waiting = iota
	finished
	discarded
)

// uses records that stack's run initialized with the version number of the
// harness's module, and how it ended unless it is waiting.
func (h testRunHarness) uses(t *testing.T, stack kernel.ULID, number string, state int) {
	t.Helper()
	run := kernel.NewULID()
	if err := tx.Do(t.Context(), h.db, tx.Options{}, func(ctx context.Context) error {
		if err := h.d.RunModules().Resolved(ctx, h.acct, stack, run, []runsapi.ResolvedModule{
			{Source: "infraweave.example/acme/vpc/aws", Version: number},
		}); err != nil || state == waiting {
			return err
		}
		return h.d.RunModules().Ended(ctx, h.acct, stack, run, state == finished)
	}); err != nil {
		t.Fatal(err)
	}
}

// TestAccAReleaseNamesThePreviousVersionsConsumers checks that a release's
// consumers are the stacks that consume the version that was the module's
// highest ACTIVE one before it, by ID, one whose run on it waits for its
// confirmation among them: neither those of an older version nor a stack
// whose run on it was discarded. A release below the highest number names
// the consumers of the highest all the same, and one read after a later
// release names those it had when it was released.
//
// ref: report 15 § 8; captures C55 and C381
func TestAccAReleaseNamesThePreviousVersionsConsumers(t *testing.T) {
	h := newTestRunHarness(t, "")
	web, api, old, dropped, newest := kernel.NewULID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	versions := map[string]kernel.ULID{}
	for _, n := range []string{"0.0.9", "0.1.0", "0.2.0", "0.1.1"} {
		v := h.release(t, n)
		h.archive(t)
		versions[n] = v.ID
		switch n {
		case "0.0.9":
			h.uses(t, web, n, finished)
			h.uses(t, old, n, finished)
		case "0.1.0":
			h.uses(t, web, n, finished)
			h.uses(t, api, n, waiting)
			h.uses(t, dropped, n, discarded)
		case "0.2.0":
			h.uses(t, newest, n, finished)
		}
	}
	for n, want := range map[string][]kernel.ULID{"0.1.1": {newest}, "0.2.0": {web, api}, "0.1.0": {old}, "0.0.9": nil} {
		slices.SortFunc(want, func(a, b kernel.ULID) int { return strings.Compare(a.String(), b.String()) })
		got, err := h.d.Releases().Release(t.Context(), h.acct, h.module, versions[n])
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Consumers, want) || got.Version.Latest != (n == "0.2.0") {
			t.Errorf("the release %s names %v, latest %t; want %v", n, got.Consumers, got.Version.Latest, want)
		}
	}
}
