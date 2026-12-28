package pg_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/pullrequest"
)

// open keeps another pull request like the world's, changed by change.
func (w *commentWorld) open(t *testing.T, number string, change func(*pullrequest.Request)) kernel.ULID {
	t.Helper()
	r := w.request
	r.ID, r.Number = kernel.NewULID(), number
	change(&r)
	if err := tx.Do(t.Context(), w.f.db, tx.Options{}, func(ctx context.Context) error { return w.f.store.Upsert(ctx, r) }); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func TestAccPullRequestsAreFoundInTheStacksRepository(t *testing.T) {
	w := newCommentWorld(t)
	seven, main := w.request.ID, func(r *pullrequest.Request) { r.BaseBranch = "main" }
	eight := w.open(t, "8", main)
	nine := w.open(t, "9", main)
	w.open(t, "10", func(r *pullrequest.Request) { r.BaseBranch, r.State = "main", pullrequest.Closed })
	moved := strings.Repeat("c", 40)
	eleven := w.open(t, "11", func(r *pullrequest.Request) { r.HeadSHA = moved })
	w.open(t, "8", func(r *pullrequest.Request) { r.BaseBranch, r.RepositoryID, r.Repository = "main", "99", "other" })
	number := func(n int64) *int64 { return &n }
	stack := w.facts.stack.ID
	for _, tc := range []struct {
		name  string
		match vcsapi.PullRequestMatch
		want  []kernel.ULID
	}{
		{"by number", vcsapi.PullRequestMatch{ID: number(7)}, []kernel.ULID{seven}},
		{"by head", vcsapi.PullRequestMatch{Commit: moved}, []kernel.ULID{eleven}},
		{"by base", vcsapi.PullRequestMatch{Branch: "main"}, []kernel.ULID{eight, nine}},
		{"by number and another base", vcsapi.PullRequestMatch{ID: number(7), Branch: "main"}, nil},
		{"a closed one", vcsapi.PullRequestMatch{ID: number(10)}, nil},
		{"by nothing", vcsapi.PullRequestMatch{}, nil},
	} {
		tc.match.Owner = stack
		got, err := w.service.Find(t.Context(), w.f.acct, tc.match)
		slices.SortFunc(tc.want, func(a, b kernel.ULID) int { return strings.Compare(a.String(), b.String()) })
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s finds %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
	if got, err := w.service.Find(t.Context(), kernel.NewAccountID(), vcsapi.PullRequestMatch{Owner: stack, ID: number(7)}); err != nil || len(got) != 0 {
		t.Errorf("another account finds %v, %v", got, err)
	}
}

func TestAccANotificationCommentIsCutOrRefusedAndNeverOnAClosedRequest(t *testing.T) {
	w := newCommentWorld(t)
	upsert := func(in vcsapi.PullRequestComment) error {
		return tx.Do(t.Context(), w.f.db, tx.Options{}, func(ctx context.Context) error { return w.service.Upsert(ctx, w.f.acct, in) })
	}
	long := vcsapi.PullRequestComment{PullRequest: w.request.ID, DedupKey: "notification:long", Body: strings.Repeat("ü", 1_100_000)}
	if err := upsert(long); !errors.Is(err, vcsapi.ErrCommentTooLong) {
		t.Fatal(err)
	}
	long.Truncate = true
	if err := upsert(long); err != nil {
		t.Fatal(err)
	}
	if err := w.service.Commented(t.Context(), w.commentJob(t)); err != nil {
		t.Fatal(err)
	}
	got := w.fake.Comments("acme", "infra", "7")
	if len(got) != 1 || !strings.Contains(got[0].Body, "ü\n\n_The rest of this comment is left out") {
		t.Fatalf("%d comments, want one that says it is cut", len(got))
	}
	first, second := kernel.NewULID(), kernel.NewULID()
	one := vcsapi.PullRequestComment{PullRequest: w.request.ID, DedupKey: "notification:shared", Body: "first", Policy: first, Space: first}
	if err := upsert(one); err != nil {
		t.Fatal(err)
	}
	one.Body, one.Policy, one.Space = "second", second, kernel.ULID{}
	if err := upsert(one); err != nil {
		t.Fatal(err)
	}
	var policy, space *string
	if err := w.f.db.QueryRow(t.Context(), `SELECT binding->>'policy',binding->>'space' FROM vcs_pr_comments WHERE dedup_key='notification:shared'`).
		Scan(&policy, &space); err != nil || policy == nil || *policy != second.String() || space != nil {
		t.Errorf("a comment two policies write is kept as %v's in %v, %v; want the last one's", policy, space, err)
	}
	if _, err := w.f.db.Exec(t.Context(), `UPDATE pull_requests SET state='closed' WHERE id=$1`, w.request.ID); err != nil {
		t.Fatal(err)
	}
	if err := upsert(one); !errors.Is(err, vcsapi.ErrCommentNotFound) {
		t.Errorf("a comment on a closed request: %v", err)
	}
}
