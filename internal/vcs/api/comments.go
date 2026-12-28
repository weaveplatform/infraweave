package api

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrCommentInput refuses an invalid notification comment before enqueueing.
var ErrCommentInput = errors.New("invalid VCS pull request comment")

// ErrCommentNotFound is a target pull request absent from the account.
var ErrCommentNotFound = errors.New("VCS pull request comment target not found")

// ErrCommentTooLong is a body the provider doesn't accept for its length.
var ErrCommentTooLong = errors.New("the comment is longer than the repository host accepts")

// PullRequestMatch names open pull requests of the repository of Owner, a
// stack or a module. ID is the provider's number, Commit the head and Branch
// the base; those that are set must all match, and at least one must be set.
type PullRequestMatch struct {
	Owner  kernel.ULID
	Module bool
	ID     *int64
	Commit string
	Branch string
}

// PullRequestComment addresses a recorded VCS pull request by its account-bound
// local identity. DedupKey is stable across attempts and updates. Body is plain
// Markdown; VCS appends its recovery marker. Policy eligibility belongs to the
// caller, which has already decided access to this account's target.
// Truncate cuts a body that is too long, which is refused otherwise. A comment
// the provider refuses is reported to the inbox as an error of Policy in
// Space.
type PullRequestComment struct {
	PullRequest kernel.ULID
	DedupKey    string
	Body        string
	Truncate    bool
	Policy      kernel.ULID
	Space       kernel.ULID
}

// Comments queues a notification comment update in its caller's transaction.
// Native effects run only in VCS jobs. Plan comments use VCS's own run-based
// keys and never edit another run's plan. Find answers the local identities
// of the pull requests a match names, none for a repository that takes no
// comments; Upsert answers ErrCommentNotFound for one that is closed since.
type Comments interface {
	Find(context.Context, kernel.AccountID, PullRequestMatch) ([]kernel.ULID, error)
	Upsert(context.Context, kernel.AccountID, PullRequestComment) error
}
