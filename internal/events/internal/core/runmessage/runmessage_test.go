package runmessage_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

const public = "https://iw.example.com/"

func card(state kernel.RunState) runsapi.RunCard {
	return runsapi.RunCard{
		ID: kernel.NewULID(), Stack: kernel.NewULID(), Type: kernel.RunTypeTracked, State: state, Sequence: 4,
		CommitMessage: "Add a bucket\n\nWith its policy.", CommitAuthor: "Ada", TriggeredBy: "grace", Delta: &kernel.PlanDelta{Add: 3},
	}
}

func of(c runsapi.RunCard, changed *runsapi.ChangedResources) runmessage.Message {
	return runmessage.Of(runmessage.Run{Card: c, Slug: "net work", Name: "Network", Public: public}, changed)
}

func TestUnitARunsMessageSaysWhatChangesAndWhoAsked(t *testing.T) {
	c := card(kernel.RunStateUnconfirmed)
	m := of(c, nil)
	if want := "Tracked change triggered by grace"; m.Title != want {
		t.Errorf("title %q, want %q", m.Title, want)
	}
	if want := (runmessage.Link{Text: "Add a bucket", URL: "https://iw.example.com/stack/net%20work/run/" + c.ID.String()}); m.Commit != want {
		t.Errorf("commit %+v, want %+v", m.Commit, want)
	}
	if want := (runmessage.Link{Text: "Network", URL: "https://iw.example.com/stack/net%20work"}); m.Stack != want || m.IsModule {
		t.Errorf("stack %+v, want %+v", m.Stack, want)
	}
	if m.State != "UNCONFIRMED" || m.Delta != "3 to add, 0 to change, 0 to destroy" || m.Colour != runmessage.Yellow || !m.Decide || m.Planned != runmessage.Hidden {
		t.Errorf("message %+v", m)
	}
}

func TestUnitAMessageShowsEachStateItsWay(t *testing.T) {
	for state, want := range map[kernel.RunState]struct {
		colour runmessage.Colour
		decide bool
	}{
		kernel.RunStateQueued:          {},
		kernel.RunStateReady:           {},
		kernel.RunStatePreparing:       {},
		kernel.RunStateInitializing:    {},
		kernel.RunStatePlanning:        {},
		kernel.RunStatePendingReview:   {colour: runmessage.Yellow},
		kernel.RunStateUnconfirmed:     {colour: runmessage.Yellow, decide: true},
		kernel.RunStateConfirmed:       {colour: runmessage.Blue},
		kernel.RunStatePreparingApply:  {colour: runmessage.Blue},
		kernel.RunStateApplying:        {colour: runmessage.Blue},
		kernel.RunStatePerforming:      {colour: runmessage.Blue},
		kernel.RunStateDestroying:      {colour: runmessage.Blue},
		kernel.RunStateReplanRequested: {},
		kernel.RunStatePreparingReplan: {},
		kernel.RunStateFinished:        {},
		kernel.RunStateFailed:          {colour: runmessage.Red},
		kernel.RunStateDiscarded:       {colour: runmessage.Red},
		kernel.RunStateStopped:         {},
		kernel.RunStateCanceled:        {},
		kernel.RunStateSkipped:         {},
	} {
		if m := of(card(state), nil); m.Colour != want.colour || m.Decide != want.decide || m.State != string(state) {
			t.Errorf("%s is %+v, want %+v", state, m, want)
		}
	}
}

func TestUnitAMessageNamesEachTypeOfRun(t *testing.T) {
	for typ, want := range map[kernel.RunType]string{
		kernel.RunTypeTracked: "Tracked change", kernel.RunTypeProposed: "Proposed change", kernel.RunTypeTask: "Task",
		kernel.RunTypeTesting: "Module test", kernel.RunTypeDestroy: "Destroy run", kernel.RunTypeParse: "Module parse", "NEW": "Run",
	} {
		c := card(kernel.RunStateQueued)
		c.Type = typ
		if m := of(c, nil); m.Title != want+" triggered by grace" {
			t.Errorf("%s is %q, want %q", typ, m.Title, want)
		}
	}
	c := card(kernel.RunStateQueued)
	c.DriftDetection = true
	if m := of(c, nil); m.Title != "Drift detection triggered by grace" {
		t.Errorf("a drift detection is %q", m.Title)
	}
}

func TestUnitAMessageNamesTheCommitsAuthorWhenNobodyTriggeredIt(t *testing.T) {
	c := card(kernel.RunStateQueued)
	for _, tc := range []struct{ by, author, want string }{
		{"", "Ada", "Tracked change triggered by Ada"},
		{"vcs/commit", "Ada", "Tracked change triggered by Ada"},
		{"vcs/commit", "", "Tracked change triggered by vcs/commit"},
		{"", "", "Tracked change"},
	} {
		c.TriggeredBy, c.CommitAuthor = tc.by, tc.author
		if m := of(c, nil); m.Title != tc.want {
			t.Errorf("%+v is %q", tc, m.Title)
		}
	}
}

func TestUnitAModulesRunLinksToItsModule(t *testing.T) {
	c := card(kernel.RunStateFinished)
	c.IsModule, c.Title, c.Delta = true, "examples/basic", nil
	m := of(c, nil)
	if m.Stack.URL != "https://iw.example.com/module/net%20work" || !strings.HasPrefix(m.Commit.URL, m.Stack.URL+"/run/") || m.Commit.Text != "examples/basic" || !m.IsModule {
		t.Errorf("message %+v", m)
	}
	if m.Delta != "" || m.Planned != runmessage.None {
		t.Errorf("a run without a plan says %q and offers %v", m.Delta, m.Planned)
	}
	c.Title, c.CommitMessage = "", " \n"
	if m := of(c, nil); m.Commit.Text != c.ID.String() {
		t.Errorf("a run without a title links with %q", m.Commit.Text)
	}
	c.CommitMessage = strings.Repeat("é", 300)
	if m := of(c, nil); m.Commit.Text != strings.Repeat("é", 200)+"…" {
		t.Errorf("a long title is %q", m.Commit.Text)
	}
}

func TestUnitAMessageListsWhatIsPlanned(t *testing.T) {
	c := card(kernel.RunStateUnconfirmed)
	c.Delta = &kernel.PlanDelta{Add: 3, Change: 1, Delete: 2, Import: 1, Move: 1, Forget: 1}
	var changed runsapi.ChangedResources
	for _, action := range []string{"ADD", "CHANGE", "DELETE", "REPLACE_DESTROY_BEFORE_CREATE", "REPLACE_CREATE_BEFORE_DESTROY", "IMPORT", "FORGET", "CREATE_AFTER_FORGOTTEN", "OTHER"} {
		changed.Changes = append(changed.Changes, runsapi.ResourceChange{Address: "a." + strings.ToLower(action), Action: action})
	}
	changed.Total = 40
	m := of(c, &changed)
	if want := []string{
		"+ a.add", "~ a.change", "- a.delete", "-/+ a.replace_destroy_before_create", "+/- a.replace_create_before_destroy",
		"<= a.import", "x a.forget", "+ a.create_after_forgotten", "~ a.other",
	}; !slices.Equal(m.Resources.Lines, want) {
		t.Errorf("lines %q\nwant %q", m.Resources.Lines, want)
	}
	if m.Planned != runmessage.Shown || m.Resources.Summary != "Resources +3 ~1 -2" || m.Resources.More != 31 {
		t.Errorf("message %+v", m)
	}
	if m.Delta != "3 to add, 1 to change, 2 to destroy, 1 to import, 1 to move, 1 to forget" {
		t.Errorf("delta %q", m.Delta)
	}
	c.Delta = &kernel.PlanDelta{}
	if m := of(c, nil); m.Planned != runmessage.None || m.Delta != "0 to add, 0 to change, 0 to destroy" {
		t.Errorf("a plan without changes offers %v and says %q", m.Planned, m.Delta)
	}
}

func TestUnitMoreIsCountedInWords(t *testing.T) {
	for n, want := range map[int]string{1: "and 1 more", 31: "and 31 more"} {
		if got := runmessage.More(n); got != want {
			t.Errorf("%d is %q", n, got)
		}
	}
}
