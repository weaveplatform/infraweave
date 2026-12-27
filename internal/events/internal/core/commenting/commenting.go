package commenting

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/routing"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

// Deps are the sink's. Atomic runs its function in a transaction.
type Deps struct {
	Comments vcsapi.Comments
	Atomic   func(context.Context, func(context.Context) error) error
}

// Service is the pull request sink.
type Service struct{ d Deps }

// New constructs the sink on d.
func New(d Deps) *Service { return &Service{d: d} }

// Name is the sink's in a notification policy.
func (*Service) Name() string { return routing.PullRequest }

var (
	errTarget = errors.New("the delivery names no pull request")
	errRule   = errors.New("the delivery has no pull request rule")
)

// words are what a comment says when its rule has no body.
var words = map[string]string{
	runsapi.UpdatedKind:            "A run on ${{ event.run_updated.stack.name }} is ${{ event.run_updated.run.state }}: ${{ event.run_updated.urls.run }}",
	registryapi.VersionUpdatedKind: "Version ${{ event.module_version.version.number }} of ${{ event.module_version.module.name }} is ${{ event.module_version.version.state }}.",
	internalerror.Kind:             "${{ event.internal_error.error }}\n\n${{ event.internal_error.message }}",
}

// Deliver queues m's comment. It runs in a transaction of its own because
// the queue refuses a comment that can never be posted, which must fail the
// delivery; another attempt queues the same comment again.
func (s *Service) Deliver(ctx context.Context, m port.Message) (func(context.Context) error, error) {
	_, target, _ := strings.Cut(m.Target, "/")
	request, err := kernel.ParseULID(target)
	if err != nil {
		return nil, permanent(errTarget)
	}
	var rule policyapi.PullRequestMessage
	if m.Rule == nil || json.Unmarshal(m.Rule, &rule) != nil {
		return nil, permanent(errRule)
	}
	body := value(rule.Body)
	if strings.TrimSpace(body) == "" {
		if body, err = m.Text(ctx, words[m.Event.Kind]); err != nil {
			return nil, err //nolint:wrapcheck // names what can't be rendered
		}
	}
	space, _ := kernel.ParseULID(m.Event.Space) //nolint:errcheck // an event without a space concerns the account
	comment := vcsapi.PullRequestComment{
		PullRequest: request, DedupKey: key(m, value(rule.DeduplicationKey)), Body: body, Truncate: value(rule.TruncateBody),
		Policy: m.Policy, Space: cmp.Or(space, m.Account),
	}
	err = s.d.Atomic(ctx, func(ctx context.Context) error {
		return s.d.Comments.Upsert(ctx, kernel.AccountID{ULID: m.Account}, comment) //nolint:wrapcheck // classified below
	})
	switch {
	case errors.Is(err, vcsapi.ErrCommentNotFound):
		return nil, &port.Skip{Reason: "The pull request is no longer open."}
	case errors.Is(err, vcsapi.ErrCommentInput), errors.Is(err, vcsapi.ErrCommentTooLong):
		return nil, permanent(fmt.Errorf("comment on the pull request: %w", err))
	case err != nil:
		return nil, fmt.Errorf("queue the pull request comment: %w", err)
	}
	return nil, nil //nolint:nilnil // nothing is left to record
}

func value[T any](p *T) T {
	var out T
	if p != nil {
		out = *p
	}
	return out
}

func permanent(err error) error {
	return queue.Permanent(err) //nolint:wrapcheck // queue control classification
}

// key names the comment that a later one with the same deduplication key
// replaces, or one of m's own without a key. It is a digest, because a policy
// may write any text, and holds the account, because two accounts may share
// a repository and its host finds a comment by its key.
func key(m port.Message, deduplication string) string {
	if deduplication == "" {
		return "notification:" + m.DeliveryID().String()
	}
	sum := sha256.Sum256([]byte(m.Account.String() + "\x00" + deduplication))
	return "notification:" + hex.EncodeToString(sum[:])
}

var _ port.Sink = (*Service)(nil)
