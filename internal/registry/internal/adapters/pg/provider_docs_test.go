package pg_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// docsOf are the documentation files of keys, each object named by set.
func docsOf(set string, keys ...string) []port.ProviderDoc {
	out := make([]port.ProviderDoc, 0, len(keys))
	for _, k := range keys {
		out = append(out, port.ProviderDoc{Key: k, Filename: k, Type: "UNKNOWN", Object: set + "/" + k, Size: 1})
	}
	return out
}

// TestAccProviderDocsStore replaces a version's documentation whole: of
// two replacements at once, each holding the version's row, exactly one
// set stays and the other's objects are answered to be deleted. Another
// account's documentation is neither listed nor read, and stays when the
// account's versions are purged.
//
// ref: decision 0014 § "Documentation", § "Storage"
func TestAccProviderDocsStore(t *testing.T) {
	ctx := t.Context()
	db, err := pgxpool.New(ctx, sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	s := pg.New(db, nil)
	acct, other := kernel.NewAccountID(), kernel.NewAccountID()
	v, kept := draftOf(acct, publishing(t, s, acct), "1.2.0"), draftOf(other, publishing(t, s, other), "1.2.0")
	for _, d := range []port.ProviderVersion{v, kept} {
		if err := s.CreateProviderVersion(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ReplaceDocs(ctx, other, kept.ID, docsOf("other", "other.md")); err != nil {
		t.Fatal(err)
	}

	sets := [][]port.ProviderDoc{docsOf("one", "a.md", "Z.md", "both.md"), docsOf("two", "b.md", "both.md")}
	replaced := make([][]string, len(sets))
	// The second replacement starts once the first has written its rows, and
	// the first commits once the second waits for the version's row, which
	// alone keeps them apart.
	written := make(chan struct{})
	for i, err := range concurrently(len(sets), func(i int) error {
		if i == 1 {
			<-written
		}
		return tx.Do(ctx, db, tx.Options{}, func(ctx context.Context) error {
			if _, err := s.ProviderVersion(ctx, acct, v.ID, port.Update); err != nil {
				return err //nolint:wrapcheck // the test reads the error as it is
			}
			var err error
			replaced[i], err = s.ReplaceDocs(ctx, acct, v.ID, sets[i])
			if i == 0 {
				close(written)
				waitForLock(ctx, t, db)
			}
			return err //nolint:wrapcheck // as above
		})
	}) {
		if err != nil {
			t.Errorf("replacement %d of two at once = %v", i, err)
		}
	}
	slices.Sort(replaced[1])
	want := make([]string, 0, len(sets[0]))
	for _, d := range sets[0] {
		want = append(want, d.Object)
	}
	slices.Sort(want)
	if len(replaced[0]) != 0 || !slices.Equal(replaced[1], want) {
		t.Errorf("the replacements answered the objects %v, want the first set's %v from the second alone", replaced, want)
	}
	stay := slices.Clone(sets[1])
	slices.SortFunc(stay, func(a, b port.ProviderDoc) int { return strings.Compare(a.Key, b.Key) })
	if got, err := s.Docs(ctx, acct, v.ID); err != nil || !reflect.DeepEqual(got, stay) {
		t.Errorf("Docs = %+v, %v; want the second set %+v, by key", got, err, stay)
	}

	if d, err := s.Doc(ctx, acct, v.ID, "both.md"); err != nil || d.Object != "two/both.md" {
		t.Errorf("Doc(both.md) = %+v, %v", d, err)
	}
	if _, err := s.Doc(ctx, acct, v.ID, "other.md"); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("another version's file reads %v, want port.ErrNotFound", err)
	}
	if got, err := s.Docs(ctx, acct, kept.ID); err != nil || len(got) != 0 {
		t.Errorf("another account's version lists %v, %v; want nothing", got, err)
	}

	keys, _, err := s.PurgeProviderVersions(ctx, acct, 500)
	want = append(make([]string, 0, 2+len(sets[1])), v.Sums.Key, v.Signature.Key)
	for _, d := range sets[1] {
		want = append(want, d.Object)
	}
	slices.Sort(keys)
	slices.Sort(want)
	if err != nil || !slices.Equal(keys, want) {
		t.Errorf("PurgeProviderVersions = %v, %v; want %v", keys, err, want)
	}
	if got, err := s.Docs(ctx, acct, v.ID); err != nil || len(got) != 0 {
		t.Errorf("the purged account lists %v, %v", got, err)
	}
	if got, err := s.Docs(ctx, other, kept.ID); err != nil || len(got) != 1 {
		t.Errorf("another account lists %v, %v; want its file", got, err)
	}
}
