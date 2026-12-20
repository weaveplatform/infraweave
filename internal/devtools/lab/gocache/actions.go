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
	c, err := newClient(token, repository, base)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// NewRuns returns the Runs of repository through the same client as
// NewActions.
func NewRuns(token, repository, base string) (Runs, error) {
	c, err := newClient(token, repository, base)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func newClient(token, repository, base string) (gitHubActions, error) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return gitHubActions{}, fmt.Errorf("%w: repository %q is not owner/name", ErrSettings, repository)
	}
	options := []github.ClientOptionsFunc{github.WithAuthToken(token), github.WithTimeout(actionsTimeout)}
	if base != "" {
		options = append(options, github.WithURLs(&base, &base))
	}
	client, err := github.NewClient(options...)
	if err != nil {
		return gitHubActions{}, fmt.Errorf("%w: client: %w", ErrActions, err)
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

// Run is a workflow run's latest attempt.
type Run struct {
	ID int64
	// Status is queued, in_progress, completed or another status of the
	// Actions API, and Conclusion, once it is completed, success or how
	// it ended otherwise.
	Status, Conclusion string
	// StartedAt is when the run's latest attempt started.
	StartedAt time.Time
}

// Runs reads a workflow's pull-request runs.
type Runs interface {
	// PullRequestRuns lists the runs of workflow on pull requests whose
	// head is head, queued ones included.
	PullRequestRuns(ctx context.Context, workflow, head string) ([]Run, error)
}

// PullRequestRuns lists workflow's pull-request runs at head. A rerun is
// an attempt of its run, so the first page holds every run of one head.
func (g gitHubActions) PullRequestRuns(ctx context.Context, workflow, head string) ([]Run, error) {
	runs, resp, err := g.client.Actions.ListWorkflowRunsByFileName(ctx, g.owner, g.repo, workflow, &github.ListWorkflowRunsOptions{
		Event: "pull_request", HeadSHA: head, ListOptions: github.ListOptions{PerPage: 20},
	})
	if err != nil {
		return nil, failed("list the "+workflow+" runs of "+head, resp, err)
	}
	out := make([]Run, 0, len(runs.WorkflowRuns))
	for _, r := range runs.WorkflowRuns {
		out = append(out, Run{ID: r.GetID(), Status: r.GetStatus(), Conclusion: r.GetConclusion(), StartedAt: r.GetRunStartedAt().Time})
	}
	return out, nil
}
