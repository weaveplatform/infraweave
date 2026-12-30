package maps

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func contributorRuns(workflow string) string {
	return fmt.Sprintf("actions/workflows/%s/runs?branch=main&per_page=%d", workflow, ContributionRuns)
}

// contributionsSite has five cloud runs: one on main that uploaded two
// baselines, one of an expired and an unrelated artifact, one of a commit
// outside the checkout, and two whose branch only shares main's name or
// repository.
func contributionsSite() *site {
	s := newSite()
	run := func(id int64, commit, branch string, head int) string {
		return fmt.Sprintf(`{"id":%d,"head_sha":"%s","head_branch":"%s","repository":{"id":1},"head_repository":{"id":%d}}`, id, commit, branch, head)
	}
	s.paths[contributorRuns(Contributors[0])] = `{"workflow_runs":[` +
		run(1, landedCommit, "main", 1) + "," + run(2, mergeCommit, "main", 1) + "," + run(3, rerunMerge, "main", 1) + "," +
		run(4, landedCommit, "main", 2) + "," + run(5, landedCommit, "cloud-run/fix", 1) + `]}`
	for _, w := range Contributors[1:] {
		s.paths[contributorRuns(w)] = `{"workflow_runs":[]}`
	}
	s.paths["actions/runs/1/artifacts?per_page=100&page=1"] = `{"artifacts":[` +
		`{"id":10,"name":"` + BaselinePrefix + landedCommit + `","expired":false},` +
		`{"id":11,"name":"` + BaselinePrefix + landedCommit + `-cloud-hosting-environments","expired":false},` +
		`{"id":12,"name":"cover-aws-cross-cloud-workers","expired":false}]}`
	s.paths["actions/runs/2/artifacts?per_page=100&page=1"] = `{"artifacts":[` +
		`{"id":20,"name":"` + BaselinePrefix + mergeCommit + `-cloud-hosting-environments","expired":true},` +
		`{"id":21,"name":"cover-aws-cross-cloud-workers","expired":false}]}`
	return s
}

func TestUnitContributionsAreMainsRunsOfTheCheckedOutHistory(t *testing.T) {
	s := contributionsSite()
	in := func(commit string) bool { return commit != rerunMerge }
	got, err := Contributions(t.Context(), s.gh, in)
	want := []Contribution{{ID: 10, Run: 1, Commit: landedCommit}, {ID: 11, Run: 1, Commit: landedCommit}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Contributions = %+v, %v; want %+v", got, err, want)
	}
}

// GitHub knows a workflow only once main holds its file, so the change that
// adds a contributor joins what the others recorded.
func TestUnitAContributorMainDoesNotHaveYetContributesNothing(t *testing.T) {
	s := contributionsSite()
	delete(s.paths, contributorRuns(Contributors[len(Contributors)-1]))
	got, err := Contributions(t.Context(), s.gh, func(commit string) bool { return commit == landedCommit })
	if err != nil || len(got) != 2 {
		t.Errorf("Contributions = %+v, %v", got, err)
	}
}

func TestUnitContributionsFailsWhenGitHubDoes(t *testing.T) {
	for _, path := range []string{contributorRuns(Contributors[1]), "actions/runs/1/artifacts?per_page=100&page=1"} {
		s := contributionsSite()
		s.errors[path] = errors.New("HTTP 502")
		if _, err := Contributions(t.Context(), s.gh, func(string) bool { return true }); !errors.Is(err, ErrMaps) {
			t.Errorf("a failing %s: %v", path, err)
		}
	}
}
