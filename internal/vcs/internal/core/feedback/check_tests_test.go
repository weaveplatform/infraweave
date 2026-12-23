package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// testedModules is the registry of one module, whose test runs at a commit
// are tests.
type testedModules struct {
	registryapi.Modules
	mod      registryapi.Module
	tests    []registryapi.CommitTest
	getErr   error
	testsErr error
}

func (m *testedModules) Get(context.Context, kernel.AccountID, kernel.ULID) (registryapi.Module, error) {
	return m.mod, m.getErr
}

func (m *testedModules) BySlug(context.Context, kernel.AccountID, string) (registryapi.Module, error) {
	return m.mod, m.getErr
}

func (*testedModules) Source(context.Context, kernel.AccountID, kernel.ULID) (registryapi.ModuleSource, error) {
	return registryapi.ModuleSource{Provider: "GITHUB_ENTERPRISE", Namespace: "acme", Repository: "terraform-aws-vpc"}, nil
}

func (m *testedModules) CommitTests(context.Context, kernel.AccountID, []kernel.ULID, string) ([]registryapi.CommitTest, error) {
	return m.tests, m.testsErr
}

// testRunWorld is the update of a module's test run of the case name.
func testRunWorld(t *testing.T, name string, negative bool) (*Service, *checkTargetFacts, *testedModules, outbox.Event) {
	t.Helper()
	s, f, event := checkTargetWorld(t)
	m := &testedModules{mod: registryapi.Module{ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc"}}
	m.tests = []registryapi.CommitTest{{Module: m.mod.ID, Name: name, Run: f.run.ID, Negative: negative}}
	s.checks.Modules = m
	f.run.Module, f.run.Stack, f.run.Type = m.mod.ID, kernel.ULID{}, kernel.RunTypeTesting
	f.history.Stack, f.history.Type = kernel.ULID{}, kernel.RunTypeTesting
	var update runsapi.Updated
	if err := json.Unmarshal(event.Document, &update); err != nil {
		t.Fatal(err)
	}
	update.Run.Type, update.Stack.ULID, update.IsModule = kernel.RunTypeTesting, m.mod.ID, true
	event.Document, _ = json.Marshal(update)
	return s, f, m, event
}

// requested decodes the check requests of an event's targets.
func requested(t *testing.T, s *Service, event outbox.Event) []CheckRequest {
	t.Helper()
	targets, err := s.Targets(t.Context(), event)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]CheckRequest, len(targets))
	for i, target := range targets {
		if err := json.Unmarshal(target.Payload, &out[i]); err != nil || !validCheckRequest(out[i]) {
			t.Fatalf("the target %s is refused: %v", target.Payload, err)
		}
	}
	return out
}

func names(requests []CheckRequest) string {
	out := make([]string, len(requests))
	for i, r := range requests {
		out[i] = r.Name
	}
	return strings.Join(out, " ")
}

// TestUnitTestRunCheckNames checks which checks a module's test run
// reports under each mode, and that a run its commit's newer test run
// replaced reports none of its own.
func TestUnitTestRunCheckNames(t *testing.T) {
	const own, aggregate = "infraweave/terraform-aws-vpc/default", "infraweave/modules"
	for mode, want := range map[string]string{"INDIVIDUAL": own, "AGGREGATED": aggregate, "ALL": own + " " + aggregate} {
		s, f, m, event := testRunWorld(t, "default", false)
		f.policy.Mode = mode
		if got := names(requested(t, s, event)); got != want {
			t.Errorf("%s requests %q, want %q", mode, got, want)
		}
		m.tests[0].Run = kernel.NewULID()
		if got := names(requested(t, s, event)); got != strings.TrimPrefix(strings.TrimPrefix(want, own), " ") {
			t.Errorf("%s of a replaced run requests %q", mode, got)
		}
	}
	s, _, m, event := testRunWorld(t, "default", false)
	m.testsErr = errors.New("dependency unavailable")
	if _, err := s.Targets(t.Context(), event); !errors.Is(err, m.testsErr) {
		t.Errorf("Targets with the commit's test runs unread = %v", err)
	}
}

// TestUnitTestRunCheckTitles checks the state and the title of a test
// case's check by how its run ended: by the resources it created when a
// plain case passed, and by the job's failure otherwise.
//
// ref: Spacelift as observed, 2026-12-19 and 2026-12-23 (C382)
func TestUnitTestRunCheckTitles(t *testing.T) {
	added := func(n int) *kernel.PlanDelta { return &kernel.PlanDelta{Add: n} }
	for name, tc := range map[string]struct {
		negative bool
		state    kernel.RunState
		delta    *kernel.PlanDelta
		want     port.CheckState
		title    string
	}{
		"one resource":                 {false, kernel.RunStateFinished, added(1), port.CheckSuccess, "1 resource successfully created"},
		"two resources":                {false, kernel.RunStateFinished, added(2), port.CheckSuccess, "2 resources successfully created"},
		"no resource":                  {false, kernel.RunStateFinished, added(0), port.CheckNeutral, "0 resources successfully created"},
		"a failure":                    {false, kernel.RunStateFailed, added(1), port.CheckFailure, "Job has failed"},
		"an expected failure":          {true, kernel.RunStateFailed, added(1), port.CheckSuccess, "Job has failed as expected"},
		"an expected failure to plan":  {true, kernel.RunStateFailed, nil, port.CheckSuccess, "Job has failed as expected"},
		"a negative case that applies": {true, kernel.RunStateFinished, added(1), port.CheckFailure, "FINISHED"},
		"a finish with no count":       {false, kernel.RunStateFinished, nil, port.CheckSuccess, "FINISHED"},
		"a cancel":                     {true, kernel.RunStateCanceled, nil, port.CheckCanceled, "CANCELED"},
		"a queued run":                 {false, kernel.RunStateQueued, nil, port.CheckQueued, "QUEUED"},
		"a planning run":               {true, kernel.RunStatePlanning, nil, port.CheckInProgress, "PLANNING"},
		"a run that destroys":          {false, kernel.RunStateDestroying, added(1), port.CheckInProgress, "DESTROYING"},
	} {
		t.Run(name, func(t *testing.T) {
			s, f, _, event := testRunWorld(t, "default", tc.negative)
			f.run.State, f.run.Delta = tc.state, tc.delta
			requests := requested(t, s, event)
			if len(requests) != 1 {
				t.Fatalf("requests = %q, want the case's check", names(requests))
			}
			report, owner, sequence, found, err := s.checkReport(t.Context(), requests[0].Binding, requests[0])
			if err != nil || !found || report.State != tc.want || report.Title != tc.title || !strings.HasPrefix(report.Summary, tc.title+".") || owner.ID != f.run.ID ||
				sequence != f.run.Sequence ||
				!strings.HasSuffix(report.URL, "/api/v1/modules/terraform-aws-vpc/run?id="+f.run.ID.String()) {
				t.Errorf("the check = %+v by %s, found %t, %v; want %s %q", report, owner.ID, found, err, tc.want, tc.title)
			}
		})
	}
}

// TestUnitTestRunCheckOptions checks that the options that quieten a
// stack's checks read a test case by whether it passed, not by its run's
// state.
func TestUnitTestRunCheckOptions(t *testing.T) {
	for name, tc := range map[string]struct {
		policy   port.CheckPolicy
		negative bool
		delta    *kernel.PlanDelta
		want     string
	}{
		"failures only, an expected failure": {port.CheckPolicy{FailuresOnly: true}, true, nil, ""},
		"failures only, a failure":           {port.CheckPolicy{FailuresOnly: true}, false, nil, "infraweave/terraform-aws-vpc/default"},
		"changes only, nothing planned":      {port.CheckPolicy{SkipUnchanged: true}, true, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, f, _, event := testRunWorld(t, "default", tc.negative)
			f.policy = tc.policy
			f.run.State, f.run.Delta = kernel.RunStateFailed, tc.delta
			if got := names(requested(t, s, event)); got != tc.want {
				t.Errorf("requests %q, want %q", got, tc.want)
			}
		})
	}
}

// versionEvent is the outcome of version 0.2.0 of the module m holds.
func versionEvent(t *testing.T, m *testedModules, state, commit string) outbox.Event {
	t.Helper()
	id := kernel.NewULID()
	document, err := json.Marshal(registryapi.VersionUpdated{
		Module:  registryapi.VersionModule{ID: m.mod.Slug, Name: m.mod.Name},
		Version: registryapi.VersionDocument{ID: id.String(), Number: "0.2.0", State: state, CreatedAt: 1, Commit: registryapi.VersionCommit{Hash: commit, Branch: "main"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return outbox.Event{
		Account: kernel.NewULID(), ID: kernel.NewULID(), Kind: registryapi.VersionUpdatedKind, SchemaVersion: registryapi.VersionUpdatedVersion,
		Subject: outbox.Subject{Kind: "version", ID: id.String()}, Sequence: 1, Document: document,
	}
}

// TestUnitVersionCheck checks the check a version's outcome reports on the
// commit it was released from: named for the module, titled with the
// version's number and the module's name, linked to the version.
//
// ref: Spacelift as observed, 2026-12-19
func TestUnitVersionCheck(t *testing.T) {
	commit := strings.Repeat("a", 40)
	for state, want := range map[string]struct {
		state port.CheckState
		title string
	}{
		"ACTIVE": {port.CheckSuccess, `Version 0.2.0 of module "vpc" published`},
		"FAILED": {port.CheckFailure, `Version 0.2.0 of module "vpc" has failed`},
	} {
		s, _, m, _ := testRunWorld(t, "default", false)
		event := versionEvent(t, m, state, commit)
		requests := requested(t, s, event)
		if names(requests) != "infraweave/terraform-aws-vpc" || requests[0].Binding.Commit != commit || requests[0].Aggregate {
			t.Fatalf("%s requests %+v, want the module's check on the commit", state, requests)
		}
		report, owner, _, found, err := s.checkReport(t.Context(), requests[0].Binding, requests[0])
		if err != nil || !found || report.State != want.state || report.Title != want.title || owner.ID != m.mod.ID ||
			!strings.HasSuffix(report.URL, "/api/v1/modules/terraform-aws-vpc/version?id="+event.Subject.ID) {
			t.Errorf("%s reports %+v, found %t, %v", state, report, found, err)
		}
	}
}

// TestUnitVersionCheckReportsNothing checks which version outcomes report
// no check, and that one that cannot be read is tried again.
func TestUnitVersionCheckReportsNothing(t *testing.T) {
	cause := errors.New("dependency unavailable")
	for name, tc := range map[string]struct {
		commit string
		change func(*Service, *checkTargetFacts, *testedModules, *outbox.Event)
		want   error
	}{
		"no commit":         {"", func(*Service, *checkTargetFacts, *testedModules, *outbox.Event) {}, nil},
		"no registry":       {"a", func(s *Service, _ *checkTargetFacts, _ *testedModules, _ *outbox.Event) { s.checks.Modules = nil }, nil},
		"no checks":         {"a", func(s *Service, _ *checkTargetFacts, _ *testedModules, _ *outbox.Event) { s.checks = nil }, nil},
		"an aggregate mode": {"a", func(_ *Service, f *checkTargetFacts, _ *testedModules, _ *outbox.Event) { f.policy.Mode = "AGGREGATED" }, nil},
		"failures only": {"a", func(_ *Service, f *checkTargetFacts, _ *testedModules, _ *outbox.Event) {
			f.policy.FailuresOnly = true
		}, nil},
		"another schema":    {"a", func(_ *Service, _ *checkTargetFacts, _ *testedModules, e *outbox.Event) { e.SchemaVersion++ }, nil},
		"a broken document": {"a", func(_ *Service, _ *checkTargetFacts, _ *testedModules, e *outbox.Event) { e.Document = []byte("{") }, nil},
		"another subject":   {"a", func(_ *Service, _ *checkTargetFacts, _ *testedModules, e *outbox.Event) { e.Subject.ID = "other" }, nil},
		"a module now gone": {"a", func(_ *Service, _ *checkTargetFacts, m *testedModules, _ *outbox.Event) {
			m.getErr = registryapi.ErrNotFound
		}, nil},
		"an unread module":   {"a", func(_ *Service, _ *checkTargetFacts, m *testedModules, _ *outbox.Event) { m.getErr = cause }, cause},
		"an unread provider": {"a", func(_ *Service, f *checkTargetFacts, _ *testedModules, _ *outbox.Event) { f.bindingError = cause }, cause},
	} {
		t.Run(name, func(t *testing.T) {
			s, f, m, _ := testRunWorld(t, "default", false)
			event := versionEvent(t, m, "ACTIVE", strings.Repeat(tc.commit, 40))
			tc.change(s, f, m, &event)
			targets, err := s.Targets(t.Context(), event)
			if len(targets) != 0 || !errors.Is(err, tc.want) {
				t.Errorf("Targets = %+v, %v; want none and %v", targets, err, tc.want)
			}
		})
	}
}
