package runmessage

import (
	"cmp"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// Colour marks a message, "" for one that has none.
type Colour string

// The colours: a run that waits for a person, one that changes something,
// and one that ended badly.
const (
	Yellow Colour = "yellow"
	Blue   Colour = "blue"
	Red    Colour = "red"
)

// Planned is what a message does with the planned changes.
type Planned string

// A message without planned changes offers nothing, one that hides them a
// button that shows them, and one that shows them a button that hides them.
const (
	None   Planned = ""
	Hidden Planned = "hidden"
	Shown  Planned = "shown"
)

// Link is a text that leads to URL.
type Link struct{ Text, URL string }

// Run is a run and the stack or module it belongs to. Public is the address
// the links start with.
type Run struct {
	Card               runsapi.RunCard
	Slug, Name, Public string
}

// Resources is a list of changed resources: a line for each, and in More
// how many it leaves out.
type Resources struct {
	Summary string
	Lines   []string
	More    int
}

// Message is what a channel shows of a run. Its text is plain and holds
// what people wrote. Decide is set while the run waits to be confirmed or
// discarded, and Delta is empty until the run has a plan.
type Message struct {
	Run           kernel.ULID
	Title         string
	Colour        Colour
	Commit, Stack Link
	IsModule      bool
	State, Delta  string
	Decide        bool
	Planned       Planned
	Resources     Resources
}

// titles name each type of run as the observed "Tracked change" names a
// tracked one.
var titles = map[kernel.RunType]string{
	kernel.RunTypeTracked:  "Tracked change",
	kernel.RunTypeProposed: "Proposed change",
	kernel.RunTypeTask:     "Task",
	kernel.RunTypeTesting:  "Module test",
	kernel.RunTypeDestroy:  "Destroy run",
	kernel.RunTypeParse:    "Module parse",
}

// colours are the states' that have one.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
var colours = map[kernel.RunState]Colour{
	kernel.RunStatePendingReview:  Yellow,
	kernel.RunStateUnconfirmed:    Yellow,
	kernel.RunStateConfirmed:      Blue,
	kernel.RunStatePreparingApply: Blue,
	kernel.RunStateApplying:       Blue,
	kernel.RunStatePerforming:     Blue,
	kernel.RunStateDestroying:     Blue,
	kernel.RunStateFailed:         Red,
	kernel.RunStateDiscarded:      Red,
}

// signs mark what happens to a resource, as Terraform's plan does.
var signs = map[string]string{
	"ADD": "+", "DELETE": "-", "REPLACE_DESTROY_BEFORE_CREATE": "-/+", "REPLACE_CREATE_BEFORE_DESTROY": "+/-",
	"IMPORT": "<=", "FORGET": "x", "CREATE_AFTER_FORGOTTEN": "+",
}

// pushed is who the runs domain records for a run that a push created.
const pushed = "vcs/commit"

// longestTitle is how much of a commit's first line is shown, in characters.
const longestTitle = 200

// Of is r's message. It lists changed, unless nil.
func Of(r Run, changed *runsapi.ChangedResources) Message {
	c, owner := r.Card, "stack"
	if c.IsModule {
		owner = "module"
	}
	home := strings.TrimSuffix(r.Public, "/") + "/" + owner + "/" + url.PathEscape(r.Slug)
	m := Message{
		Run: c.ID, Title: titleOf(c), Colour: colours[c.State], State: string(c.State), Decide: c.State == kernel.RunStateUnconfirmed, IsModule: c.IsModule,
		Commit: Link{Text: subject(c), URL: home + "/run/" + c.ID.String()}, Stack: Link{Text: r.Name, URL: home},
	}
	if d := c.Delta; d != nil {
		m.Delta = delta(*d)
		if d.Add+d.Change+d.Delete+d.Import+d.Move+d.Forget > 0 {
			m.Planned = Hidden
		}
	}
	if m.Planned == Hidden && changed != nil {
		m.Planned, m.Resources = Shown, list(*c.Delta, *changed)
	}
	return m
}

func titleOf(c runsapi.RunCard) string {
	title := cmp.Or(titles[c.Type], "Run")
	if c.DriftDetection {
		title = "Drift detection"
	}
	who := c.TriggeredBy
	if who == "" || who == pushed {
		who = cmp.Or(c.CommitAuthor, who)
	}
	if who == "" {
		return title
	}
	return title + " triggered by " + who
}

// subject is what the run is called: its own title or its commit's first
// line.
func subject(c runsapi.RunCard) string {
	first, _, _ := strings.Cut(strings.TrimSpace(cmp.Or(c.Title, c.CommitMessage)), "\n")
	if utf8.RuneCountInString(first) > longestTitle {
		first = string([]rune(first)[:longestTitle]) + "…"
	}
	return cmp.Or(first, c.ID.String())
}

func delta(d kernel.PlanDelta) string {
	out := fmt.Sprintf("%d to add, %d to change, %d to destroy", d.Add, d.Change, d.Delete)
	for _, rare := range []struct {
		n    int
		what string
	}{{d.Import, "import"}, {d.Move, "move"}, {d.Forget, "forget"}} {
		if rare.n > 0 {
			out += fmt.Sprintf(", %d to %s", rare.n, rare.what)
		}
	}
	return out
}

func list(d kernel.PlanDelta, changed runsapi.ChangedResources) Resources {
	out := Resources{Summary: "Resources", More: changed.Total - len(changed.Changes)}
	for _, one := range []struct {
		n    int
		sign string
	}{{d.Add, "+"}, {d.Change, "~"}, {d.Delete, "-"}} {
		if one.n > 0 {
			out.Summary += fmt.Sprintf(" %s%d", one.sign, one.n)
		}
	}
	for _, c := range changed.Changes {
		out.Lines = append(out.Lines, cmp.Or(signs[c.Action], "~")+" "+c.Address)
	}
	return out
}

// More says how many resources a list leaves out.
func More(n int) string { return fmt.Sprintf("and %d more", n) }
