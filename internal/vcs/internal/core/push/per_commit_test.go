package push

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/intake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

var (
	perCommitOne   = strings.Repeat("1", 40)
	perCommitTwo   = strings.Repeat("2", 40)
	perCommitThree = strings.Repeat("3", 40)
)

type perCommitPush struct {
	pushSource
	recovered bool
}

func perCommitItems() *vcsapi.CommitCollection {
	return port.NativeCommits("commits", []vcsapi.PushCommit{
		{Hash: perCommitOne, At: time.Now(), Files: new([]string{"main.tf"})},
		{Hash: perCommitTwo, At: time.Now(), Files: new([]string{"docs.md"})},
		{Hash: perCommitThree, At: time.Now(), Files: new([]string{"other.tf"})},
	}, "")
}

func (s *perCommitPush) PreparePush(_ context.Context, _ kernel.AccountID, _ kernel.ULID, _ string, event vcsapi.Event) (port.PreparedPush, error) {
	out := port.PreparedPush{
		Commit: stacksapi.Commit{Hash: event.Head}, Files: []string{"other.tf"},
		Earlier: []stacksapi.Commit{{Hash: perCommitOne}, {Hash: perCommitTwo}},
	}
	if s.recovered {
		out.RecoveredCommits = perCommitItems()
	}
	return out, nil
}

// Each commit of a push prepared per commit is an event of its own, as
// though it had been pushed alone onto the one before it.
func TestUnitPreparePerCommitEvents(t *testing.T) {
	before := strings.Repeat("0", 40)
	for _, recovered := range []bool{false, true} {
		s := New(Deps{
			Stacks: &repositoryStacks{rows: []stacksapi.Stack{{ID: kernel.NewULID()}}}, Sources: &perCommitPush{recovered: recovered},
			Integrations: eventUse{use: stacksapi.Use{Provider: "GITHUB_ENTERPRISE"}, found: true},
		})
		event := vcsapi.Event{Type: "push", Branch: "main", Before: before, Head: perCommitThree, Commits: perCommitItems()}
		if recovered {
			event.Commits = nil
		}
		prepared, err := s.Prepare(t.Context(), intake.Delivery{Provider: "GITHUB_ENTERPRISE", Deadline: time.Now().Add(time.Minute)}, []vcsapi.Event{event})
		if err != nil {
			t.Fatal(err)
		}
		events := prepared.(*plan).events //nolint:forcetypeassert // this package's concrete dispatcher result
		if len(events) != 3 {
			t.Fatalf("prepared %d events, want 3", len(events))
		}
		for i, want := range []struct {
			before, head string
			files        []string
		}{
			{before, perCommitOne, []string{"main.tf"}},
			{perCommitOne, perCommitTwo, []string{"docs.md"}},
			{perCommitTwo, perCommitThree, []string{"other.tf"}},
		} {
			got := events[i]
			commits, err := preparedPushCommits(got)
			if got.Event.Before != want.before || got.Event.Head != want.head || got.Commit.Hash != want.head || got.Commit.Branch != "main" ||
				!slices.Equal(got.Files, want.files) || !got.PerCommit || got.Event.Branch != "main" {
				t.Errorf("event %d = %+v, want %+v", i, got, want)
			}
			if err != nil || !commits.Known || len(*commits.Value) != 1 || *(*commits.Value)[0].Commit.Hash.Value != want.head {
				t.Errorf("event %d carries the commits %+v, %v, want its own", i, commits, err)
			}
		}
	}
}

// A per-commit push stops older plans only for a run it creates: evaluated
// again, it creates none, and each commit would otherwise stop the plan of
// the others.
func TestUnitPerCommitEvaluation(t *testing.T) {
	w := newEvaluation(t)
	w.cap = 500
	w.stack.ProjectRoot = new("infra")
	one, two, three := w.push("main", perCommitOne, "infra/a.tf"), w.push("main", perCommitTwo, "docs.md"), w.push("main", perCommitThree, "infra/b.tf")
	for _, event := range []*Prepared{&one, &two, &three} {
		event.PerCommit = true
	}
	for event, hash := range map[*Prepared]string{&one: perCommitOne, &two: perCommitTwo, &three: perCommitThree} {
		event.Event.Commits = port.OwnCommit(perCommitItems(), hash)
	}
	w.events = []Prepared{one, two, three}
	if err := w.s.Evaluated(t.Context(), w.job); err != nil {
		t.Fatal(err)
	}
	if len(w.requests) != 2 || w.requests[0].Commit.Hash != perCommitOne || w.requests[1].Commit.Hash != perCommitThree || w.used != 2 {
		t.Fatalf("runs = %+v, admitted %d, want one for each commit under the root", w.requests, w.used)
	}
	if !slices.Equal(w.heads, []string{perCommitOne, perCommitTwo, perCommitThree}) || !slices.Equal(w.tracked, []string{perCommitOne, perCommitThree}) {
		t.Errorf("heads %v, tracked %v", w.heads, w.tracked)
	}
	for _, request := range w.requests {
		if !slices.Equal(request.Commits, []string{request.Commit.Hash}) {
			t.Errorf("the run on %s bundles %v, want its own commit", request.Commit.Hash, request.Commits)
		}
	}
	superseded := func() int {
		n := 0
		for _, step := range w.order {
			if step == "supersede" {
				n++
			}
		}
		return n
	}
	if got := superseded(); got != 2 {
		t.Errorf("superseded %d times, want once per created run", got)
	}
	if err := w.s.Evaluated(t.Context(), w.job); err != nil {
		t.Fatal(err)
	}
	if got := superseded(); got != 2 || w.used != 2 {
		t.Errorf("a second evaluation superseded %d times and admitted %d", got-2, w.used-2)
	}
}

// A push evaluated once bundles every commit it lists into its run, from
// the recovered list when the provider's own was incomplete.
func TestUnitPushRunBundlesItsCommits(t *testing.T) {
	want := []string{perCommitOne, perCommitTwo, perCommitThree}
	newestFirst := perCommitItems()
	slices.Reverse(newestFirst.Items)
	native, unlisted := perCommitItems(), port.OwnCommit(perCommitItems(), perCommitOne)
	for name, tt := range map[string]struct {
		native, recovered *vcsapi.CommitCollection
		want              []string
	}{
		"native":                  {native, nil, want},
		"recovered":               {unlisted, native, want},
		"a list without the head": {unlisted, nil, []string{perCommitOne, perCommitThree}},
		"a list newest first":     {newestFirst, nil, want},
		"no list":                 {nil, nil, []string{perCommitThree}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newEvaluation(t)
			w.cap = 500
			event := w.push("main", perCommitThree, "main.tf")
			event.Event.Commits, event.RecoveredCommits = tt.native, tt.recovered
			w.events = []Prepared{event}
			if err := w.s.Evaluated(t.Context(), w.job); err != nil {
				t.Fatal(err)
			}
			if len(w.requests) != 1 || !slices.Equal(w.requests[0].Commits, tt.want) {
				t.Fatalf("runs = %+v, want one bundling %v", w.requests, tt.want)
			}
		})
	}
}
