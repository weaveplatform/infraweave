package runmessage_test

import (
	"reflect"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
)

func TestUnitAMessageNamesItsFacts(t *testing.T) {
	link := runmessage.Link{Text: "Network", URL: "https://iw.example.com/stack/network"}
	m := runmessage.Message{State: "FINISHED", Delta: "1 to add", Stack: link}
	want := []runmessage.Fact{
		{Name: "Current state", Value: runmessage.Link{Text: "FINISHED"}},
		{Name: "Delta", Value: runmessage.Link{Text: "1 to add"}},
		{Name: "Stack", Value: link},
	}
	if got := m.Facts(); !reflect.DeepEqual(got, want) {
		t.Errorf("the facts are %+v, want %+v", got, want)
	}
	m.Delta, m.IsModule, want[2].Name = "", true, "Module"
	if got := m.Facts(); !reflect.DeepEqual(got, []runmessage.Fact{want[0], want[2]}) {
		t.Errorf("the facts of a module without a plan are %+v", got)
	}
}

func TestUnitAMessageOffersWhatCanBeDone(t *testing.T) {
	confirm, discard := runmessage.Button{Action: runmessage.Confirm, Label: "Confirm"}, runmessage.Button{Action: runmessage.Discard, Label: "Discard"}
	show, hide := runmessage.Button{Action: runmessage.ShowChanges, Label: "Show planned changes"}, runmessage.Button{Action: runmessage.HideChanges, Label: "Hide planned changes"}
	for _, tc := range []struct {
		m    runmessage.Message
		want []runmessage.Button
	}{
		{runmessage.Message{}, nil},
		{runmessage.Message{Decide: true, Planned: runmessage.Hidden}, []runmessage.Button{confirm, discard, show}},
		{runmessage.Message{Planned: runmessage.Shown}, []runmessage.Button{hide}},
	} {
		if got := tc.m.Buttons(); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v offers %+v, want %+v", tc.m, got, tc.want)
		}
	}
}

func TestUnitAListIsCutToASize(t *testing.T) {
	r := runmessage.Resources{Summary: "Resources +3", Lines: []string{"four", "five5", "x"}, More: 2}
	for _, tc := range []struct{ longest, kept, more int }{{10, 3, 2}, {9, 2, 3}, {8, 1, 4}, {3, 0, 5}} {
		if got := r.Within(tc.longest, func(line string) int { return len(line) }); len(got.Lines) != tc.kept || got.More != tc.more || got.Summary != r.Summary {
			t.Errorf("within %d: %+v, want %d lines and %d more", tc.longest, got, tc.kept, tc.more)
		}
	}
}
