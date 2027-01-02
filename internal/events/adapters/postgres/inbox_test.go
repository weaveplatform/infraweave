package postgres_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/events/core/inbox"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/search/searchtest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var then = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func entry(account kernel.AccountID, title, body, key string) inbox.Entry {
	return inbox.Entry{
		Account: account, ID: kernel.NewULID(), Type: inbox.Stack, Target: "stack/infra", Severity: "ERROR",
		Title: title, Body: body, GroupingKey: key, Occurrences: 1, CreatedAt: then, LastOccurrenceAt: then,
	}
}

func (f *fixture) atomic(t *testing.T, run func(context.Context) error) error {
	t.Helper()
	return tx.Do(t.Context(), f.pool, tx.Options{}, run)
}

func (f *fixture) record(t *testing.T, e inbox.Entry) inbox.Entry {
	t.Helper()
	var out inbox.Entry
	if err := f.atomic(t, func(ctx context.Context) (err error) {
		out, err = f.store.Record(ctx, e)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) dismiss(t *testing.T, account kernel.AccountID, which inbox.Which) []inbox.Entry {
	t.Helper()
	var out []inbox.Entry
	if err := f.atomic(t, func(ctx context.Context) (err error) {
		out, err = f.store.Dismiss(ctx, account, which)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAccInboxCountsARepeatOnItsOpenEntry(t *testing.T) {
	f := open(t)
	account := kernel.NewAccountID()
	first := f.record(t, entry(account, "It failed", "HTTP 500", "vcs"))
	again := entry(account, "It failed", "HTTP 500", "vcs")
	again.LastOccurrenceAt = then.Add(time.Hour)
	got := f.record(t, again)
	if got.ID != first.ID || got.Occurrences != 2 || !got.LastOccurrenceAt.Equal(then.Add(time.Hour)) || !got.CreatedAt.Equal(then) {
		t.Errorf("the repeat is %+v", got)
	}
	late := entry(account, "It failed", "HTTP 500", "vcs")
	late.LastOccurrenceAt = then.Add(time.Minute)
	if got := f.record(t, late); got.Occurrences != 3 || !got.LastOccurrenceAt.Equal(then.Add(time.Hour)) {
		t.Errorf("an older occurrence recorded late moves the last one back: %+v", got)
	}
	others := []inbox.Entry{
		entry(account, "It failed", "HTTP 502", "vcs"), entry(account, "It broke", "HTTP 500", "vcs"),
		entry(account, "It failed", "HTTP 500", "cloud"), entry(kernel.NewAccountID(), "It failed", "HTTP 500", "vcs"),
	}
	elsewhere := entry(account, "It failed", "HTTP 500", "vcs")
	elsewhere.Target = "stack/network"
	for _, other := range append(others, elsewhere) {
		if got := f.record(t, other); got.ID != other.ID || got.Occurrences != 1 {
			t.Errorf("%+v was counted on another entry: %+v", other, got)
		}
	}
	if closed := f.dismiss(t, account, inbox.Which{IDs: []kernel.ULID{first.ID}}); len(closed) != 1 || !closed[0].Dismissed || closed[0].Occurrences != 3 {
		t.Fatalf("dismissed %+v", closed)
	}
	if got := f.record(t, again); got.ID == first.ID || got.Occurrences != 1 || got.Dismissed {
		t.Errorf("a repeat after the dismissal is %+v", got)
	}
}

// TestAccInboxCountsRepeatsOfTwoServers has two servers record the same
// problem at once.
func TestAccInboxCountsRepeatsOfTwoServers(t *testing.T) {
	f := open(t)
	account := kernel.NewAccountID()
	const each = 20
	var wait sync.WaitGroup
	failed := make(chan error, 2*each)
	for range 2 {
		server := postgres.New(f.pool, nil)
		wait.Go(func() {
			for range each {
				failed <- tx.Do(t.Context(), f.pool, tx.Options{}, func(ctx context.Context) error {
					_, err := server.Record(ctx, entry(account, "It failed", "HTTP 500", "vcs"))
					return err
				})
			}
		})
	}
	wait.Wait()
	close(failed)
	for err := range failed {
		if err != nil {
			t.Error(err)
		}
	}
	if rows := f.count(t, "SELECT count(*) FROM notifications"); rows != 1 {
		t.Errorf("%d entries, want 1", rows)
	}
	if n := f.count(t, "SELECT sum(occurrences_count) FROM notifications"); n != 2*each {
		t.Errorf("%d occurrences, want %d", n, 2*each)
	}
}

func TestAccInboxDismissals(t *testing.T) {
	f := open(t)
	account, other := kernel.NewAccountID(), kernel.NewAccountID()
	one := f.record(t, entry(account, "one", "", "a"))
	two := f.record(t, entry(account, "two", "", "a"))
	three := f.record(t, entry(account, "three", "", "b"))
	theirs := f.record(t, entry(other, "one", "", "a"))
	open := func(of kernel.AccountID, want int64) {
		t.Helper()
		if n, err := f.store.CountOpen(t.Context(), of); err != nil || n != want {
			t.Errorf("%d open entries, want %d: %v", n, want, err)
		}
	}
	open(account, 3)
	if got := f.dismiss(t, account, inbox.Which{IDs: []kernel.ULID{theirs.ID, kernel.NewULID()}}); len(got) != 0 {
		t.Errorf("another account's entry was dismissed: %+v", got)
	}
	if got := f.dismiss(t, account, inbox.Which{Group: "unknown"}); len(got) != 0 {
		t.Errorf("an unknown group dismissed %+v", got)
	}
	open(account, 3)
	if got := f.dismiss(t, account, inbox.Which{Group: "a"}); len(got) != 2 || got[0].ID != one.ID || got[1].ID != two.ID {
		t.Errorf("the group is %+v", got)
	}
	if got := f.dismiss(t, account, inbox.Which{IDs: []kernel.ULID{one.ID}}); len(got) != 0 {
		t.Errorf("an entry was dismissed twice: %+v", got)
	}
	open(account, 1)
	if err := f.atomic(t, func(ctx context.Context) error {
		n, err := f.store.DismissAll(ctx, account)
		if n != 1 {
			t.Errorf("%d dismissed, want %s alone", n, three.Title)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	open(account, 0)
	open(other, 1)
}

func TestAccInboxCountsOfEntities(t *testing.T) {
	f := open(t)
	account, stack, pool := kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID()
	for i, component := range []kernel.ULID{stack, stack, pool, {}} {
		e := entry(account, "It failed", string(rune('a'+i)), "k")
		e.Component = component
		f.record(t, e)
	}
	theirs := entry(kernel.NewAccountID(), "It failed", "", "k")
	theirs.Component = stack
	f.record(t, theirs)
	got, err := f.store.CountOf(t.Context(), account, []kernel.ULID{stack, kernel.NewULID()})
	if err != nil || len(got) != 1 || got[stack] != 2 {
		t.Errorf("counts %v, %v", got, err)
	}
}

func TestAccInboxSearch(t *testing.T) {
	f := open(t)
	account := kernel.NewAccountID()
	for i, title := range []string{"first", "second", "third"} {
		e := entry(account, title, "HTTP 500", title)
		e.LastOccurrenceAt = then.Add(time.Duration(i) * time.Hour)
		f.record(t, e)
	}
	f.record(t, entry(kernel.NewAccountID(), "theirs", "", "k"))
	f.dismiss(t, account, inbox.Which{Group: "second"})
	titles := func(in search.Input) []string {
		t.Helper()
		page, err := f.store.SearchInbox(t.Context(), account, in)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(page.Edges))
		for _, e := range page.Edges {
			out = append(out, e.Node.Title)
		}
		return out
	}
	open := search.Predicate{Field: "dismissed", Constraint: search.Constraint{BooleanEquals: []bool{false}}}
	for _, tc := range []struct {
		name string
		in   search.Input
		want []string
	}{
		{"everything, the latest first", search.Input{}, []string{"third", "second", "first"}},
		{"what is open", search.Input{Predicates: []search.Predicate{open}}, []string{"third", "first"}},
		{"a phrase", search.Input{FullText: "SECO"}, []string{"second"}},
		{"by title", search.Input{OrderBy: []search.Order{{Field: "title"}}}, []string{"first", "second", "third"}},
	} {
		if got := titles(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	suggested, err := f.store.SuggestInbox(t.Context(), account, search.SuggestionsInput{Fields: []string{"title"}})
	if err != nil || suggested.Count != 3 || len(suggested.Fields) != len(inbox.Fields) {
		t.Errorf("suggested %+v, %v", suggested, err)
	}
}

func TestAccInboxPruneAndPurge(t *testing.T) {
	f := open(t)
	account, other := kernel.NewAccountID(), kernel.NewAccountID()
	old := f.record(t, entry(account, "old", "", "k"))
	repeated := f.record(t, entry(account, "repeated", "", "k"))
	repeated.LastOccurrenceAt = then.Add(time.Hour)
	f.record(t, repeated)
	f.record(t, entry(other, "theirs", "", "k"))
	for _, want := range []int64{1, 1, 0} {
		if n, err := f.store.PruneInbox(t.Context(), then.Add(time.Minute), 1); err != nil || n != want {
			t.Errorf("pruned %d, want %d: %v", n, want, err)
		}
	}
	if n := f.count(t, "SELECT count(*) FROM notifications WHERE id = $1", old.ID); n != 0 {
		t.Error("the old entry stays")
	}
	f.record(t, entry(other, "theirs", "", "k"))
	if _, err := f.store.Purge(t.Context(), account.ULID, 10); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, "SELECT count(*) FROM notifications"); n != 1 {
		t.Errorf("%d entries after the purge, want the other account's alone", n)
	}
}

func TestUnitInboxWritesNeedATransaction(t *testing.T) {
	store := postgres.New(nil, nil)
	_, record := store.Record(t.Context(), inbox.Entry{})
	_, one := store.Dismiss(t.Context(), kernel.AccountID{}, inbox.Which{})
	_, all := store.DismissAll(t.Context(), kernel.AccountID{})
	for _, err := range []error{record, one, all} {
		if !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("outside a transaction: %v", err)
		}
	}
}

// FuzzInboxSearch: no value a caller sends reaches the query's text.
func FuzzInboxSearch(f *testing.F) {
	entity, scope := postgres.InboxSearch()
	searchtest.FuzzCompile(f, entity, scope)
}
