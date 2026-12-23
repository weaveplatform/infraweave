package assembly

import (
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// chainedCases names a number and two cases, b waiting on a.
const chainedCases = `module_version: 0.9.0
tests:
  - name: a
    id: a
    environment:
      TF_VAR_x: "1"
  - name: b
    id: b
    depends_on: [a]
`

// propose hands the domain a push of commit to branch that its push policy
// or the default rule proposes.
func (h testRunHarness) propose(t *testing.T, branch, commit string) {
	t.Helper()
	if err := h.d.Modules().Pushed(t.Context(), registryapi.Push{
		Account: h.acct, Module: h.module, Branch: branch, Commit: commit, Outcome: registryapi.PushPropose,
	}); err != nil {
		t.Fatalf("Pushed(%s, %s) = %v", branch, commit, err)
	}
}

// started checks that the runs asked for since the last call are those of
// the cases titles, in order.
func (h testRunHarness) started(t *testing.T, when string, titles ...string) []runsapi.CreateRequest {
	t.Helper()
	got := h.runs.titles()
	requests := h.runs.got
	if !slices.Equal(got, titles) {
		t.Fatalf("%s started %v, want %v", when, got, titles)
	}
	h.runs.got = nil
	return requests
}

// TestAccAProposingPushTestsTheCommitWithoutAVersion checks that a push to
// another branch starts the test cases its commit's file names, once, on
// that commit and branch and in depends_on order, and neither creates a
// version nor holds a number.
//
// ref: Spacelift as observed, 2026-12-19: "A push to a branch other than the tracked one starts one TESTING run per test case, belonging to no version (run.branch = that branch, triggeredBy empty)"
func TestAccAProposingPushTestsTheCommitWithoutAVersion(t *testing.T) {
	h := newTestRunHarness(t, chainedCases)
	commit := strings.Repeat("a", 40)
	h.propose(t, "feature", commit)
	r := h.started(t, "the push", "a")[0]
	if r.Type != kernel.RunTypeTesting || r.Commit.Hash != commit || r.Commit.Branch != "feature" || r.TriggeredBy != "" ||
		r.Module == nil || r.Module.ID != h.module || r.LocalWorkspace != "" {
		t.Errorf("the push started %+v", r)
	}
	if !slices.ContainsFunc(r.ConfigElements, func(e runsapi.ConfigElement) bool { return e.Name == "TF_VAR_x" && string(e.Value) == "1" }) {
		t.Errorf("the run carries %+v, want the case's variable", r.ConfigElements)
	}
	a := h.runs.ids[0]
	h.propose(t, "feature", commit)
	h.started(t, "a second delivery")

	h.end(t, a, kernel.RunStateFinished, "", true)
	if b := h.started(t, "the end of a", "b")[0]; b.Commit.Hash != commit || b.Commit.Branch != "feature" {
		t.Errorf("b tests %+v, want %s on feature", b.Commit, commit)
	}
	if vs := h.versions(t); len(vs) != 0 {
		t.Errorf("the push created the versions %+v", vs)
	}
	tests, err := h.d.Modules().CommitTests(t.Context(), h.acct, []kernel.ULID{h.module}, commit)
	if err != nil || len(tests) != 2 || tests[0].Name != "a" || tests[0].Passed == nil || !*tests[0].Passed || tests[1].Passed != nil {
		t.Errorf("CommitTests = %+v, %v, want a passed and b under way", tests, err)
	}

	h.propose(t, "second", commit)
	h.started(t, "the same commit on another branch", "a")
	if _, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module, Number: "0.9.0"}); err != nil {
		t.Errorf("a release of the number the proposed change names = %v, want none refused", err)
	}
}

// TestAccAProposingPushOfNothingToTestStartsNothing checks the pushes that
// start no run and are not reported either.
func TestAccAProposingPushOfNothingToTestStartsNothing(t *testing.T) {
	for name, file := range map[string]string{
		"no file": "", "no cases": "module_version: 0.2.0\n", "a file that is not YAML": "tests: [\n",
		"two cases of one ID": "tests:\n  - name: a\n    id: a\n  - name: b\n    id: a\n",
	} {
		h := newTestRunHarness(t, file)
		h.propose(t, "feature", strings.Repeat("a", 40))
		h.started(t, name)
	}
	h := newTestRunHarness(t, chainedCases)
	if _, err := h.d.svc.SetDisabled(t.Context(), kernel.Principal{AccountID: h.acct}, "terraform-aws-vpc", true); err != nil {
		t.Fatal(err)
	}
	h.propose(t, "feature", strings.Repeat("a", 40))
	h.started(t, "a disabled module")
}

// TestAccAnUntestedHeadIsTestedOnce checks that a proposal for an untested
// commit starts the cases of one that no run of the module tested and
// nothing at a commit whose version or proposed change was tested, on
// whichever branch.
//
// ref: Spacelift as observed, 2026-12-23 (C383)
func TestAccAnUntestedHeadIsTestedOnce(t *testing.T) {
	h := newTestRunHarness(t, chainedCases)
	opened := func(commit string) {
		t.Helper()
		if err := h.d.Modules().Pushed(t.Context(), registryapi.Push{
			Account: h.acct, Module: h.module, Branch: "request", Commit: commit, Outcome: registryapi.PushPropose, Untested: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	untested, tested := strings.Repeat("a", 40), strings.Repeat("b", 40)
	opened(untested)
	h.started(t, "a request at an untested head", "a")
	h.propose(t, "feature", tested)
	h.started(t, "the push", "a")
	opened(tested)
	h.started(t, "a request at a tested head")

	h = newTestRunHarness(t, chainedCases)
	h.released(t)
	h.started(t, "the release", "a")
	opened(head)
	h.started(t, "a request at a released head")
}
