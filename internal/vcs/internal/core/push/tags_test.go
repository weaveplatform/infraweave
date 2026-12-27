package push

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/intake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/tags"
)

var errTags = errors.New("tags unavailable")

type tagRecorder struct {
	pushed []string
	err    error
}

func (r *tagRecorder) Pushed(ctx context.Context, k tags.Key, tag string, deleted bool) error {
	if !tx.In(ctx) {
		return errors.New("a tag was kept outside the delivery's transaction")
	}
	r.pushed = append(r.pushed, fmt.Sprintf("%s/%s:%s:%t", k.Namespace, k.Name, tag, deleted))
	return r.err
}

// TestUnitDeliveryKeepsEveryTag checks that a delivery's pushed and deleted
// tags reach the stored list at the repository's current path, a deletion no
// run follows included, with or without the lifecycle.
func TestUnitDeliveryKeepsEveryTag(t *testing.T) {
	acct, integration, stack := kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID()
	old := vcsapi.Repository{ID: "7", Namespace: "acme", Name: "infra"}
	head := strings.Repeat("1", 40)
	zero := strings.Repeat("0", 40)
	if !port.ZeroCommit(zero) {
		t.Fatal("the fixture's deletion is none")
	}
	events := []vcsapi.Event{
		{Type: "tag", Repository: old, Tag: "v2", Head: head},
		{Type: "tag", Repository: old, Tag: "v1", Before: head, Head: zero},
		{Type: "push", Repository: old, Branch: "gone", Before: head, Head: zero},
	}
	for name, native := range map[string]bool{"renamed": true, "no lifecycle": false} {
		repository := &reviewCurrentRepository{current: old}
		recorder := &tagRecorder{}
		deps := Deps{
			Stacks: reviewRenamedStacks{current: repository, stack: stack}, Tags: recorder,
			Sources: &pushSource{t: t}, Jobs: &preparedJobs{}, Store: preparedStore{},
			Integrations: eventUse{use: stacksapi.Use{Integration: integration, Provider: "GITLAB", Default: true}, found: true},
		}
		want := []string{"acme/infra:v2:false", "acme/infra:v1:true"}
		if native {
			deps.Lifecycle = repository
			want = []string{"acme/renamed:v2:false", "acme/renamed:v1:true"}
		}
		delivery := intake.Delivery{
			Account:     acct,
			ID:          kernel.NewULID(),
			Integration: integration,
			Provider:    "GITLAB",
			ReceivedAt:  time.Now(),
			Deadline:    time.Now().Add(time.Minute),
		}
		prepared, err := New(deps).Prepare(t.Context(), delivery, events)
		if err != nil {
			t.Fatal(name, err)
		}
		repository.current.Name = "renamed"
		if err := tx.Do(t.Context(), evaluationDB{}, tx.Options{}, prepared.Commit); err != nil || !slices.Equal(recorder.pushed, want) {
			t.Errorf("%s: kept %v, %v; want %v", name, recorder.pushed, err, want)
		}
		recorder.err = errTags
		if err := tx.Do(t.Context(), evaluationDB{}, tx.Options{}, prepared.Commit); !errors.Is(err, errTags) {
			t.Errorf("%s: a tag that is not kept completed the delivery: %v", name, err)
		}
	}
}
