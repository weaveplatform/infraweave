package runmessage

// Fact is a line below a message's title. Its value has no URL unless it leads
// somewhere.
type Fact struct {
	Name  string
	Value Link
}

// Facts are m's, in the order a message shows them.
func (m Message) Facts() []Fact {
	out := []Fact{{Name: "Current state", Value: Link{Text: m.State}}}
	if m.Delta != "" {
		out = append(out, Fact{Name: "Delta", Value: Link{Text: m.Delta}})
	}
	owner := "Stack"
	if m.IsModule {
		owner = "Module"
	}
	return append(out, Fact{Name: owner, Value: m.Stack})
}

// The actions of the buttons, which a chat system sends back when one is
// pressed.
const (
	Confirm     = "run.confirm"
	Discard     = "run.discard"
	ShowChanges = "run.show_changes"
	HideChanges = "run.hide_changes"
)

// Button is a button and the action it asks for.
type Button struct{ Action, Label string }

// Buttons are those m offers, in order.
func (m Message) Buttons() []Button {
	var out []Button
	if m.Decide {
		out = append(out, Button{Action: Confirm, Label: "Confirm"}, Button{Action: Discard, Label: "Discard"})
	}
	switch m.Planned {
	case Hidden:
		out = append(out, Button{Action: ShowChanges, Label: "Show planned changes"})
	case Shown:
		out = append(out, Button{Action: HideChanges, Label: "Hide planned changes"})
	case None:
	}
	return out
}

// Within is r with the first of its lines whose sizes add up to at most
// longest. The others are counted in More.
func (r Resources) Within(longest int, size func(line string) int) Resources {
	for i, line := range r.Lines {
		if longest -= size(line); longest < 0 {
			r.More += len(r.Lines) - i
			r.Lines = r.Lines[:i]
			break
		}
	}
	return r
}
