package maps

import (
	"context"
	"fmt"
	"strings"
)

// ContributionRuns is how many of each contributor's newest runs on main
// Contributions reads. Every push to main joins what they uploaded into
// the baseline it publishes, so a run has to be among them only from its
// end to the next push.
const ContributionRuns = 10

// Contributors are the workflows whose runs on main collect the coverage
// of the capability profiles no pull request runs. A run uploads it as a
// baseline named BaselinePrefix and the commit it tested, with a suffix:
// under the bare name it would be the newest baseline Published finds for
// that commit, and it holds the run's own entries alone.
var Contributors = []string{"chat-service-integration.yml", "cloud-hosting-environments.yml", "vcs-provider-integration.yml"}

// Contribution is a coverage baseline a contributor's run uploaded.
type Contribution struct {
	// ID is the artifact's.
	ID int64
	// Run is the workflow run that uploaded it.
	Run int64
	// Commit is the main commit the run tested.
	Commit string
}

// Contributions returns every unexpired coverage baseline the newest runs
// of Contributors uploaded for a commit that in reports true for. Only a
// run on main of this repository counts: a fork's branch can be called
// main too. GitHub answers 404 for a workflow whose file main does not hold,
// as on the pull request that adds it, which has recorded nothing.
func Contributions(ctx context.Context, gh GH, in func(commit string) bool) ([]Contribution, error) {
	var out []Contribution
	for _, w := range Contributors {
		var listing struct {
			Runs []contributorRun `json:"workflow_runs"` //nolint:tagliatelle // GitHub's spelling
		}
		path := fmt.Sprintf("repos/{owner}/{repo}/actions/workflows/%s/runs?branch=%s&per_page=%d", w, Mainline, ContributionRuns)
		err := api(ctx, gh, path, &listing)
		if err != nil && strings.Contains(err.Error(), "HTTP 404") {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, run := range listing.Runs {
			if run.HeadBranch != Mainline || run.Repository.ID == 0 || run.HeadRepository.ID != run.Repository.ID || !in(run.HeadSHA) {
				continue
			}
			artifacts, err := listArtifacts(ctx, gh, run.ID)
			if err != nil {
				return nil, err
			}
			for _, a := range artifacts {
				if !a.Expired && strings.HasPrefix(a.Name, BaselinePrefix+run.HeadSHA) {
					out = append(out, Contribution{ID: a.ID, Run: run.ID, Commit: run.HeadSHA})
				}
			}
		}
	}
	return out, nil
}

// contributorRun is an entry of a contributor's run listing.
type contributorRun struct {
	ID             int64         `json:"id"`
	HeadSHA        string        `json:"head_sha"`    //nolint:tagliatelle // GitHub's spelling
	HeadBranch     string        `json:"head_branch"` //nolint:tagliatelle // as above
	Repository     repositoryRef `json:"repository"`
	HeadRepository repositoryRef `json:"head_repository"` //nolint:tagliatelle // as above
}

type repositoryRef struct {
	ID int64 `json:"id"`
}
