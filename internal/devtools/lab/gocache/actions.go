package gocache

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
)

// actionsTimeout bounds each Actions API call.
const actionsTimeout = 30 * time.Second

// NewActions returns the Actions of repository, owner/name, through the
// GitHub API at base, or api.github.com when base is empty, as token. It
// reads runs and jobs alone, which the token's actions: read allows.
func NewActions(token, repository, base string) (Actions, error) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("%w: repository %q is not owner/name", ErrSettings, repository)
	}
	options := []github.ClientOptionsFunc{github.WithAuthToken(token), github.WithTimeout(actionsTimeout)}
	if base != "" {
		options = append(options, github.WithURLs(&base, &base))
	}
	client, err := github.NewClient(options...)
	if err != nil {
		return nil, fmt.Errorf("%w: client: %w", ErrActions, err)
	}
	return gitHubActions{client: client, owner: owner, repo: name}, nil
}

type gitHubActions struct {
	client      *github.Client
	owner, repo string
}

// failed names the call and the response's status, or, with no response,
// the error, which a cancelled context is.
func failed(call string, resp *github.Response, err error) error {
	if resp != nil && resp.Response != nil {
		return fmt.Errorf("%w: %s: HTTP %d", ErrActions, call, resp.StatusCode)
	}
	return fmt.Errorf("%w: %s: no response: %w", ErrActions, call, err)
}

// PublishRuns lists the publish workflow's runs on a push of commit to
// main. A push starts one run, and a rerun is an attempt of it, so the
// first page holds them all.
func (g gitHubActions) PublishRuns(ctx context.Context, commit string) ([]PublishRun, error) {
	runs, resp, err := g.client.Actions.ListWorkflowRunsByFileName(ctx, g.owner, g.repo, PublishWorkflow, &github.ListWorkflowRunsOptions{
		Branch: mainline, Event: "push", HeadSHA: commit, ListOptions: github.ListOptions{PerPage: 20},
	})
	if err != nil {
		return nil, failed("list the "+PublishWorkflow+" runs of "+commit, resp, err)
	}
	out := make([]PublishRun, 0, len(runs.WorkflowRuns))
	for _, r := range runs.WorkflowRuns {
		out = append(out, PublishRun{ID: r.GetID(), Status: r.GetStatus(), StartedAt: r.GetRunStartedAt().Time})
	}
	return out, nil
}

// PublishJobs lists the jobs of the latest attempt of run. The publish
// workflow has fewer jobs than one page holds.
func (g gitHubActions) PublishJobs(ctx context.Context, run int64) ([]PublishJob, error) {
	jobs, resp, err := g.client.Actions.ListWorkflowJobs(ctx, g.owner, g.repo, run, &github.ListWorkflowJobsOptions{
		Filter: "latest", ListOptions: github.ListOptions{PerPage: 100},
	})
	if err != nil {
		return nil, failed(fmt.Sprintf("list the jobs of run %d", run), resp, err)
	}
	out := make([]PublishJob, 0, len(jobs.Jobs))
	for _, j := range jobs.Jobs {
		out = append(out, PublishJob{Name: j.GetName(), Status: j.GetStatus(), Conclusion: j.GetConclusion()})
	}
	return out, nil
}
