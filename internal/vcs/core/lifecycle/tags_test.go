package lifecycle

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

type movedTags struct {
	moves []moved
	err   error
}

func (m *movedTags) Moved(_ context.Context, _ kernel.AccountID, _ kernel.ULID, from, to stacksapi.VCSRepository) error {
	m.moves = append(m.moves, moved{from, to})
	return m.err
}

// TestUnitRenameMovesTags checks that a repository's tags follow each rename
// its stacks do, and that a rename whose tags do not move fails.
func TestUnitRenameMovesTags(t *testing.T) {
	w := newWorld()
	kept := &movedTags{}
	w.s.Tags = kept
	if err := w.s.Seed(t.Context(), w.acct, w.id, w.use, repo("1", "acme", "infra")); err != nil {
		t.Fatal(err)
	}
	if err := w.apply(t, vcsapi.Event{Repository: repo("1", "platform", "cloud")}); err != nil {
		t.Fatal(err)
	}
	if len(kept.moves) != 1 || !slices.Equal(kept.moves, w.stacks.moves) {
		t.Errorf("tags moved %v, stacks %v", kept.moves, w.stacks.moves)
	}
	kept.err = errStorage
	if err := w.apply(t, vcsapi.Event{Repository: repo("1", "platform", "again")}); !errors.Is(err, errStorage) {
		t.Errorf("a rename whose tags did not move = %v", err)
	}
}
