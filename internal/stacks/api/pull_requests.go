package api

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// PullRequestReader supplies the open requests that have runs on each stack.
// The owning VCS domain implements this back edge; the stack read has already
// checked reach. Input settings select the current repository and binding.
type PullRequestReader interface {
	PullRequests(context.Context, kernel.AccountID, []Settings) (map[kernel.ULID][]PullRequest, error)
	// WebHosts are the web hosts of the VCS integrations the stacks'
	// repositories are read through, by stack, with a stack detached from
	// its integration, or read without one, absent.
	WebHosts(context.Context, kernel.AccountID, []Settings) (map[kernel.ULID]string, error)
}

// PullRequest is a request's public metadata and the matching run identities.
// Runs are ordered with the current head first, then newest first.
type PullRequest struct {
	ID, AuthorLogin, Title, URL, HeadBranch, HeadBranchURL, HeadSHA string
	Draft                                                           bool
	CreatedAt, UpdatedAt                                            time.Time
	Runs                                                            []kernel.ULID
}
