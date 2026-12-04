package vcsci

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/google/go-github/v93/github"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/coverage"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
)

func reportRun(ctx context.Context, provider, directory, outcome string, getenv func(string) string) error {
	if !slices.Contains(vcsplatform.Names(), provider) {
		return fmt.Errorf("%w: %q", vcsplatform.ErrProvider, provider)
	}
	var result journal.Result
	readErr := journal.ReadJSON(filepath.Join(directory, journal.ResultFile), &result)
	state := "failed"
	switch {
	case outcome == "success" && readErr == nil && result.Skipped:
		state = "skipped"
	case outcome == "success" && readErr == nil && result.Passed:
		state = "passed"
	}
	message := fmt.Sprintf("### VCS %s %s\n", provider, state)
	if state == "skipped" {
		message += fmt.Sprintf("\n%s\n", result.SkipReason)
	}
	if result.Census != nil {
		message += fmt.Sprintf("\n%d scenarios and %d steps passed.\n", result.Scenarios, result.Steps)
	}
	summaryErr := appendOutput(getenv("GITHUB_STEP_SUMMARY"), message)
	if state != "failed" {
		return summaryErr
	}
	issueErr := reportFailure(ctx, provider, getenv)
	return errors.Join(summaryErr, issueErr, fmt.Errorf("%w: the %s run failed", errWorkflow, provider))
}

func reportFailure(ctx context.Context, provider string, getenv func(string) string) error {
	client, owner, repo, err := githubActions(getenv)
	if err != nil {
		return err
	}
	title := "vcs-lab failed on " + provider
	body := fmt.Sprintf("The %s VCS lab failed on `%s`. [Workflow results](%s/%s/actions/runs/%s).",
		provider, getenv("GITHUB_SHA"), getenv("GITHUB_SERVER_URL"), getenv("GITHUB_REPOSITORY"), getenv("GITHUB_RUN_ID"))
	for issue, err := range client.Issues.ListByRepoIter(ctx, owner, repo, &github.IssueListByRepoOptions{
		State: "open", ListOptions: github.ListOptions{PerPage: 100},
	}) {
		if err != nil {
			return fmt.Errorf("find VCS provider failure issue: %w", err)
		}
		if issue.GetTitle() == title && issue.PullRequestLinks == nil {
			if _, _, err := client.Issues.CreateComment(ctx, owner, repo, issue.GetNumber(), github.IssueCommentRequest{Body: body}); err != nil {
				return fmt.Errorf("update VCS provider failure issue: %w", err)
			}
			return nil
		}
	}
	if _, _, err := client.Issues.Create(ctx, owner, repo, github.CreateIssueRequest{Title: title, Body: &body}); err != nil {
		return fmt.Errorf("open VCS provider failure issue: %w", err)
	}
	return nil
}

func mergeCoverage(ctx context.Context, artifacts, output, revision string) error {
	if !commit.MatchString(revision) {
		return fmt.Errorf("%w: GITHUB_SHA must be the nightly revision", errWorkflow)
	}
	for _, provider := range vcsplatform.Names() {
		var result journal.Result
		file := filepath.Join(artifacts, "vcs-coverage-"+provider, journal.ResultFile)
		if err := journal.ReadJSON(file, &result); err != nil {
			return fmt.Errorf("read %s coverage result: %w", provider, err)
		}
		var cleanup journal.Cleanup
		usable := result.Passed && !result.Skipped && result.Cleanup != nil && json.Unmarshal(*result.Cleanup, &cleanup) == nil && cleanup.Passed
		optionalSkip := provider == "bitbucket-dc" && result.Skipped && !result.Passed
		valid := usable || optionalSkip
		if result.Revision != revision || result.Dirty || !valid {
			return fmt.Errorf("%w: %s did not provide a clean nightly result for %s", errWorkflow, provider, revision)
		}
		if usable {
			if _, err := os.Stat(filepath.Join(artifacts, "vcs-coverage-"+provider, "coverage")); err != nil {
				return fmt.Errorf("%s has no coverage counters: %w", provider, err)
			}
		}
	}
	if err := coverage.Merge(ctx, artifacts, filepath.Join(output, "vcs.out")); err != nil {
		return fmt.Errorf("merge VCS coverage: %w", err)
	}
	if err := journal.WriteJSON(filepath.Join(output, "revision.json"), struct {
		Revision string `json:"revision"`
	}{Revision: revision}); err != nil {
		return fmt.Errorf("write VCS coverage revision: %w", err)
	}
	return nil
}
