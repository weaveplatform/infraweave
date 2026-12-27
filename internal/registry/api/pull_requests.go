package api

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// PullRequestReader supplies the open pull requests that target each
// module's tracked branch and have a test run of the module on one of
// their heads, the most recently updated first. The vcs domain, which keeps
// the requests, implements this back edge; the module read has already
// checked reach.
type PullRequestReader interface {
	PullRequests(ctx context.Context, account kernel.AccountID, modules []Module) (map[kernel.ULID][]PullRequest, error)
	// WebHost is the web host of the VCS integration a module's repository
	// is read through, empty for a module detached from it or read without
	// one.
	WebHost(ctx context.Context, account kernel.AccountID, module Module) (string, error)
}

// PullRequest is a request's public metadata and the module's test runs on
// its heads, the current head's first, then newest first.
type PullRequest struct {
	ID, AuthorLogin, Title, URL, HeadBranch, HeadBranchURL, HeadSHA string
	Draft                                                           bool
	CreatedAt, UpdatedAt                                            time.Time
	Runs                                                            []kernel.ULID
}
