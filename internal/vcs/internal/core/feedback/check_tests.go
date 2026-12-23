package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// TestCase is the module's test case a run tests; a negative case passes
// when its run fails.
type TestCase struct {
	Name     string `json:"name"`
	Negative bool   `json:"negative,omitempty"`
}

// VersionCheck is the outcome of a module's version: the version and the
// title its commit's check has.
type VersionCheck struct {
	ID     kernel.ULID `json:"id"`
	Title  string      `json:"title"`
	Failed bool        `json:"failed,omitempty"`
}

// testCase is the case r tests, and nil when a newer run of its commit
// replaced r, whose check the newer one reports.
func (s *Service) testCase(ctx context.Context, account kernel.AccountID, r runsapi.CheckRun) (*TestCase, error) {
	tests, err := s.checks.Modules.CommitTests(ctx, account, []kernel.ULID{r.Module}, r.CommitSHA)
	if err != nil {
		return nil, fmt.Errorf("VCS check test case: %w", err)
	}
	for _, t := range tests {
		if t.Run == r.ID {
			return &TestCase{Name: t.Name, Negative: t.Negative}, nil
		}
	}
	return nil, nil //nolint:nilnil // a replaced run has no case and is no failure
}

// runCheck is the state of b's run as its check has it, and the check's
// title; false for a run no check reports yet. A stack's run is titled by
// its state. A module's test run is judged by whether its case passed and
// titled by the resources it created, or by the job's failure; an ending
// that says neither keeps the run's state as its title. A case that
// creates nothing passes, and its check is neutral.
//
// ref: Spacelift as observed, 2026-12-19 and 2026-12-23 (C382)
func runCheck(b CheckBinding, fact runsapi.CheckRun) (port.CheckState, string, bool) {
	title := string(fact.State)
	if b.Case == nil {
		state, ok := checkState(fact.State, fact.Delta)
		if state == port.CheckNeutral {
			title = "No changes"
		}
		return state, title, ok
	}
	if fact.State == kernel.RunStateDestroying {
		return port.CheckInProgress, title, true
	}
	switch passed := (moduleTest{negative: b.Case.Negative, run: fact}).passed(); {
	case passed && b.Case.Negative:
		return port.CheckSuccess, "Job has failed as expected", true
	case passed && fact.Delta != nil:
		state, noun := port.CheckSuccess, "resources"
		switch fact.Delta.Add {
		case 0:
			state = port.CheckNeutral
		case 1:
			noun = "resource"
		}
		return state, fmt.Sprintf("%d %s successfully created", fact.Delta.Add, noun), true
	case fact.State == kernel.RunStateFinished && !passed:
		return port.CheckFailure, title, true
	case fact.State == kernel.RunStateFailed:
		return port.CheckFailure, "Job has failed", true
	}
	state, ok := checkState(fact.State, nil)
	return state, title, ok
}

// versionTargets selects the check a module version's outcome reports on
// the commit it was released from, where the module's integration reports
// individual checks.
func (s *Service) versionTargets(ctx context.Context, event outbox.Event) ([]vcsapi.FeedbackTarget, error) {
	if s.checks == nil || s.checks.Modules == nil || event.Kind != registryapi.VersionUpdatedKind || event.SchemaVersion != registryapi.VersionUpdatedVersion {
		return nil, nil
	}
	var update registryapi.VersionUpdated
	if json.Unmarshal(event.Document, &update) != nil || update.Version.ID != event.Subject.ID || !port.ValidCommit(update.Version.Commit.Hash) {
		return nil, nil
	}
	version, err := kernel.ParseULID(update.Version.ID)
	if err != nil {
		return nil, nil //nolint:nilerr // a subject that is no version has no check
	}
	account := kernel.AccountID{ULID: event.Account}
	mod, err := s.checks.Modules.BySlug(ctx, account, update.Module.ID)
	if errors.Is(err, registryapi.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("VCS version check module: %w", err)
	}
	b, err := s.selectModuleCheck(ctx, account, runsapi.CheckRun{
		Module: mod.ID, Type: kernel.RunTypeTesting, CommitSHA: update.Version.Commit.Hash, Branch: update.Version.Commit.Branch,
		CreatedAt: time.Unix(0, update.Version.CreatedAt).UTC().Truncate(time.Microsecond),
	})
	if errors.Is(err, ErrNoCheck) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	failed := update.Version.State != "ACTIVE"
	if b.Policy.Mode == "AGGREGATED" || b.Policy.FailuresOnly && !failed {
		return nil, nil
	}
	outcome := "published"
	if failed {
		outcome = "has failed"
	}
	b.Key = versionBindingKey(version)
	b.Version = &VersionCheck{
		ID: version, Failed: failed,
		Title: port.CheckText(fmt.Sprintf("Version %s of module %q %s", update.Version.Number, mod.Name, outcome), 255),
	}
	return checkFeedback(event, []CheckRequest{{Binding: b, Name: individualName(b), Sequence: event.Sequence}})
}

// checkFeedback is the event's feedback target of each request.
func checkFeedback(event outbox.Event, requests []CheckRequest) ([]vcsapi.FeedbackTarget, error) {
	targets := make([]vcsapi.FeedbackTarget, 0, len(requests))
	for _, request := range requests {
		body, err := json.Marshal(request)
		if err != nil {
			return nil, fmt.Errorf("VCS check target: %w", err)
		}
		targets = append(targets, vcsapi.FeedbackTarget{
			Account: event.Account, EventID: event.ID,
			Key: "check:" + request.Binding.Key + ":" + checkClass(request.Aggregate) + ":" + request.Name,
			Job: ReportCheck.Name, Payload: body,
		})
	}
	return targets, nil
}

func versionBindingKey(version kernel.ULID) string { return "version:" + version.String() }

// testSummary is the summary of a test case's check, which opens with its
// title: a provider with commit statuses alone shows no other text.
func testSummary(title string, delta *kernel.PlanDelta) string {
	if delta == nil {
		return title + "."
	}
	return title + ". " + changeSummary(delta)
}
