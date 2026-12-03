package bootstrap_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
)

func TestUnitCheckListsTheSecretsEachEnvironmentLacks(t *testing.T) {
	h := newHarness(t)
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrMissing) || !strings.Contains(err.Error(), "secrets missing: 2") {
		t.Fatalf("check = %v, want 2 missing", err)
	}
	if want := "fixture-cloud: missing FIXTURE_BUCKET, FIXTURE_WRITER_ROLE\n"; h.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", h.stdout.String(), want)
	}
	if slices := h.runner.verbs(); len(slices) != 1 || slices[0] != "gh auth token" {
		t.Errorf("check ran %v; it applies nothing", slices)
	}
}

func TestUnitCheckPassesOnceTheEnvironmentHoldsEveryMappedAndManualSecret(t *testing.T) {
	h := newHarness(t)
	h.runner.outputs, h.runner.changes = h.runner.applied, nil
	if err := h.run(t, "", fixtureRoot); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--check"}, {"--check", fixtureRoot}} {
		if err := h.run(t, "", args...); err != nil {
			t.Fatalf("%v = %v", args, err)
		}
		if want := "fixture-cloud: all 3 secrets present\n"; h.stdout.String() != want {
			t.Errorf("%v stdout = %q, want %q", args, h.stdout.String(), want)
		}
		if found := leaks(h.stdout.String() + h.stderr.String()); len(found) > 0 {
			t.Errorf("check printed %q", found)
		}
	}
	delete(h.github.environments[fixtureEnv], "FIXTURE_INPUTS")
	if err := h.run(t, "", "--check"); !errors.Is(err, bootstrap.ErrMissing) || !strings.Contains(h.stdout.String(), "missing FIXTURE_INPUTS") {
		t.Errorf("check without the manual secret = %v, %q", err, h.stdout.String())
	}
}

func TestUnitCheckReportsAMissingEnvironmentAndRefusesWhatItCannotRead(t *testing.T) {
	h := newHarness(t)
	delete(h.github.environments, fixtureEnv)
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrMissing) ||
		h.stdout.String() != "fixture-cloud: no such environment; missing FIXTURE_BUCKET, FIXTURE_INPUTS, FIXTURE_WRITER_ROLE\n" {
		t.Errorf("check = %v, %q", err, h.stdout.String())
	}
	h = newHarness(t)
	h.github.listStatus = http.StatusForbidden
	if err := h.run(t, "", "--check"); !errors.Is(err, bootstrap.ErrGitHub) || !strings.Contains(err.Error(), "list fixture-cloud secrets: HTTP 403") {
		t.Errorf("check of an unreadable environment = %v", err)
	}
	h.runner.ghFails = true
	if err := h.run(t, "", "--check"); !errors.Is(err, bootstrap.ErrGitHub) {
		t.Errorf("check without gh = %v", err)
	}
}

func TestUnitCheckOfOneRootRefusesARootWithoutSecrets(t *testing.T) {
	h := newHarness(t)
	if err := h.run(t, "", "--check", "base/aws"); !errors.Is(err, bootstrap.ErrMapping) || !strings.Contains(err.Error(), "base/aws writes no secrets") {
		t.Errorf("check base/aws = %v", err)
	}
	if err := h.run(t, "", "--check", "none/aws"); !errors.Is(err, bootstrap.ErrMapping) {
		t.Errorf("check none/aws = %v", err)
	}
}
