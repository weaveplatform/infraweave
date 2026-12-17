package bootstrap_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
)

func TestUnitCheckListsTheSecretsEachEnvironmentLacks(t *testing.T) {
	h := newHarness(t)
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrMissing) || !strings.Contains(err.Error(), "secrets or states missing: 2") {
		t.Fatalf("check = %v, want 2 missing", err)
	}
	if want := "fixture-cloud: missing FIXTURE_BUCKET, FIXTURE_WRITER_ROLE\nbase/aws: applied\nfixture/aws: applied\n"; h.stdout.String() != want {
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
	states := []string{"base/aws: applied\nfixture/aws: applied\n", "fixture/aws: applied\n"}
	for _, args := range [][]string{{"--check"}, {"--check", fixtureRoot}} {
		if err := h.run(t, "", args...); err != nil {
			t.Fatalf("%v = %v", args, err)
		}
		if want := "fixture-cloud: all 3 secrets present\n" + states[len(args)-1]; h.stdout.String() != want {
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
		h.stdout.String() != "fixture-cloud: no such environment; missing FIXTURE_BUCKET, FIXTURE_INPUTS, FIXTURE_WRITER_ROLE\nbase/aws: applied\nfixture/aws: applied\n" {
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

func TestUnitCheckRefusesAnUnknownRoot(t *testing.T) {
	h := newHarness(t)
	if err := h.run(t, "", "--check", "none/aws"); !errors.Is(err, bootstrap.ErrMapping) {
		t.Errorf("check none/aws = %v", err)
	}
}

func TestUnitCheckReportsARootWhoseStateIsMissing(t *testing.T) {
	h := newHarness(t)
	h.runner.outputs, h.runner.changes = h.runner.applied, nil
	if err := h.run(t, "", fixtureRoot); err != nil {
		t.Fatal(err)
	}
	delete(h.aws.objects, "base/aws/terraform.tfstate")
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrMissing) || !strings.Contains(err.Error(), "secrets or states missing: 1") {
		t.Fatalf("check = %v, want 1 missing", err)
	}
	want := "fixture-cloud: all 3 secrets present\n" +
		"base/aws: not applied (no state at base/aws/terraform.tfstate)\n" +
		"fixture/aws: applied\n"
	if h.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", h.stdout.String(), want)
	}
}

func TestUnitCheckPassesWhenEveryRootHasStateAndSecrets(t *testing.T) {
	h := newHarness(t)
	h.runner.outputs, h.runner.changes = h.runner.applied, nil
	if err := h.run(t, "", fixtureRoot); err != nil {
		t.Fatal(err)
	}
	if err := h.run(t, "", "--check"); err != nil {
		t.Fatal(err)
	}
	want := "fixture-cloud: all 3 secrets present\nbase/aws: applied\nfixture/aws: applied\n"
	if h.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", h.stdout.String(), want)
	}
}

func TestUnitCheckOfARootWithoutSecretsReadsItsStateAlone(t *testing.T) {
	h := newHarness(t)
	if err := h.run(t, "", "--check", "base/aws"); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "base/aws: applied\n" {
		t.Errorf("stdout = %q", h.stdout.String())
	}
	if verbs := h.runner.verbs(); len(verbs) != 0 {
		t.Errorf("check ran %v; a root without secrets needs no GitHub login", verbs)
	}
	delete(h.aws.objects, "base/aws/terraform.tfstate")
	err := h.run(t, "", "--check", "base/aws")
	if !errors.Is(err, bootstrap.ErrMissing) || h.stdout.String() != "base/aws: not applied (no state at base/aws/terraform.tfstate)\n" {
		t.Errorf("check of a root without state = %v, %q", err, h.stdout.String())
	}
}

func TestUnitCheckFailsWhenTheStateBucketCannotBeReached(t *testing.T) {
	h := newHarness(t)
	h.aws.objects = map[string]bool{}
	h.aws.bucket = http.StatusForbidden
	err := h.run(t, "", "--check", "base/aws")
	if err == nil || errors.Is(err, bootstrap.ErrMissing) || !strings.Contains(err.Error(), "profile infraweave-lab") {
		t.Errorf("check with an unreachable bucket = %v, want an error naming the profile", err)
	}
	h = newHarness(t)
	h.tools.AWS = func(context.Context, bootstrap.State) (bootstrap.Backend, error) {
		return nil, errors.New("no profile")
	}
	if err := h.run(t, "", "--check", "base/aws"); err == nil || !strings.Contains(err.Error(), "profile infraweave-lab: no profile") {
		t.Errorf("check without a backend = %v, want an error naming the profile", err)
	}
}

// A fork's test infrastructure names its own state bucket; check reads the
// states there, and the mapping's bucket, which that fork does not own,
// holds none.
func TestUnitCheckReadsTheStatesOfTheConfiguredStateBucket(t *testing.T) {
	h := newHarness(t)
	h.aws.name = secondStateBucket
	err := h.run(t, "", "--check", "base/aws")
	if !errors.Is(err, bootstrap.ErrMissing) || h.stdout.String() != "base/aws: not applied (no state at base/aws/terraform.tfstate)\n" {
		t.Errorf("check of the mapping's bucket = %v, %q", err, h.stdout.String())
	}
	h.settings.StateBucket = secondStateBucket
	if err := h.run(t, "", "--check", "base/aws"); err != nil || h.stdout.String() != "base/aws: applied\n" {
		t.Errorf("check of %s = %v, %q", secondStateBucket, err, h.stdout.String())
	}
}

func TestUnitCheckRefusesAStateBucketThatIsNoS3BucketName(t *testing.T) {
	h := newHarness(t)
	h.settings.StateBucket = "Second_Lab"
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrStateBucket) || !strings.Contains(err.Error(), `"Second_Lab" is not an S3 bucket name`) {
		t.Errorf("check with state bucket Second_Lab = %v", err)
	}
	if verbs := h.runner.verbs(); len(verbs) != 0 {
		t.Errorf("check ran %v before refusing the setting", verbs)
	}
}
