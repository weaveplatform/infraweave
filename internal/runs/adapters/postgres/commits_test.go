package postgres_test

import (
	"context"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// A run a push creates keeps every commit the push bundled; one that names
// none, as a run stored without them does, bundles its own commit alone.
func TestAccRunBundlesItsPushCommits(t *testing.T) {
	w := newWorld(t)
	creator, _ := w.internalCreator()
	for name, tt := range map[string]struct{ given, want []string }{
		"push":   {[]string{"first", "second", "push"}, []string{"first", "second", "push"}},
		"manual": {nil, []string{"manual"}},
	} {
		request := creationRequest(w, name)
		request.Commits = tt.given
		var created runsapi.CreatedRun
		err := tx.Do(t.Context(), w.db, tx.Options{}, func(ctx context.Context) (err error) {
			created, err = creator.Create(ctx, request)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		run, err := w.store.Get(t.Context(), w.acct, created.ID)
		if err != nil || !slices.Equal(run.Bundled(), tt.want) {
			t.Errorf("%s bundles %v, %v, want %v", name, run.Bundled(), err, tt.want)
		}
	}
}
