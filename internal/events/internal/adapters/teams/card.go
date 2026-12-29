package teams

import (
	"strings"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
)

// longest is the size of the largest message that Teams is sure to take, in
// UTF-16 code units: 80 KiB.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/format-your-bot-messages#message-size-limits
const longest = 80 << 10 / 2

// The JSON of an activity with a card. Text that people wrote goes into a
// TextRun, which shows Markdown and mentions as they are written.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/task-modules-and-cards/cards/cards-format
type (
	attachment struct {
		ContentType string `json:"contentType"`
		Content     card   `json:"content"`
	}
	card struct {
		Type    string    `json:"type"`
		Schema  string    `json:"$schema"`
		Version string    `json:"version"`
		Teams   options   `json:"msteams"`
		Body    []element `json:"body"`
		Actions []action  `json:"actions,omitempty"`
	}
	options struct {
		Width    string   `json:"width"`
		Entities []entity `json:"entities,omitempty"`
	}
	entity struct {
		Type      string    `json:"type"`
		Text      string    `json:"text"`
		Mentioned mentioned `json:"mentioned"`
	}
	mentioned struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	element struct {
		Type    string    `json:"type"`
		Text    string    `json:"text,omitempty"`
		Wrap    bool      `json:"wrap,omitempty"`
		Style   string    `json:"style,omitempty"`
		Spacing string    `json:"spacing,omitempty"`
		Items   []element `json:"items,omitempty"`
		Inlines []run     `json:"inlines,omitempty"`
	}
	run struct {
		Type   string  `json:"type"`
		Text   string  `json:"text"`
		Weight string  `json:"weight,omitempty"`
		Font   string  `json:"fontType,omitempty"`
		Select *action `json:"selectAction,omitempty"`
	}
	action struct {
		Type  string `json:"type"`
		Title string `json:"title,omitempty"`
		Verb  string `json:"verb,omitempty"`
		Style string `json:"style,omitempty"`
		Data  *data  `json:"data,omitempty"`
		URL   string `json:"url,omitempty"`
	}
	// data is what a pressed button sends back.
	data struct {
		Run string `json:"run"`
	}
)

const cardType = "application/vnd.microsoft.card.adaptive"

const none = "None"

// literal is s for a TextRun. Teams on iOS has been seen to read Markdown
// there, and Teams looks for the text of a mention anywhere in a card, so an
// invisible space keeps a link and a mention from taking form.
//
// ref: https://techcommunity.microsoft.com/discussions/teamsdeveloper/teams-adaptive-card-textrun-is-rendering-markdown/4079224
func literal(s string) string {
	return strings.NewReplacer("](", "]\u200b(", "<at>", "<at>\u200b").Replace(s)
}

func plain(s string) run  { return run{Type: "TextRun", Text: literal(s)} }
func strong(s string) run { return run{Type: "TextRun", Text: literal(s), Weight: "Bolder"} }

func leading(l runmessage.Link) run {
	out := plain(l.Text)
	if l.URL != "" {
		out.Select = &action{Type: "Action.OpenUrl", URL: l.URL}
	}
	return out
}

func line(spacing string, runs ...run) element {
	return element{Type: "RichTextBlock", Spacing: spacing, Inlines: runs}
}

func cardOf(body ...element) card {
	return card{Type: "AdaptiveCard", Schema: "http://adaptivecards.io/schemas/adaptive-card.json", Version: "1.5", Teams: options{Width: "Full"}, Body: body}
}

var (
	containers = map[runmessage.Colour]string{runmessage.Yellow: "warning", runmessage.Blue: "accent", runmessage.Red: "attention", "": "default"}
	styles     = map[string]string{runmessage.Confirm: "positive", runmessage.Discard: "destructive"}
)

// runCard shows m in at most room code units. The resources that don't fit are
// counted.
func runCard(m runmessage.Message, room int) card {
	c := cardOf(element{Type: "Container", Style: containers[m.Colour], Items: []element{line("", strong(m.Title)), line(none, leading(m.Commit))}})
	for _, f := range m.Facts() {
		c.Body = append(c.Body, line("", strong(f.Name+": "), leading(f.Value)))
	}
	for _, b := range m.Buttons() {
		c.Actions = append(c.Actions, action{Type: "Action.Execute", Title: b.Label, Verb: b.Action, Style: styles[b.Action], Data: &data{Run: m.Run.String()}})
	}
	if m.Planned != runmessage.Shown {
		return c
	}
	resource := func(s string) element {
		r := plain(s)
		r.Font = "Monospace"
		return line(none, r)
	}
	c.Body = append(c.Body, line("", strong(m.Resources.Summary)))
	r := m.Resources.Within(room-units(c)-units(line("", plain(runmessage.More(m.Resources.More+len(m.Resources.Lines))))), func(s string) int { return units(resource(s)) + 1 })
	for _, one := range r.Lines {
		c.Body = append(c.Body, resource(one))
	}
	if r.More > 0 {
		c.Body = append(c.Body, line("", plain(runmessage.More(r.More))))
	}
	return c
}

// textCard shows text, of which it cuts off what does not fit in room.
func textCard(text string, room int) card {
	c := cardOf()
	room -= units(c)
	spacing := ""
	for one := range strings.SplitSeq(text, "\n") {
		if strings.TrimSpace(one) == "" {
			spacing = ""
			continue
		}
		e := line(spacing, plain(one))
		if room -= units(e) + 1; room < 0 {
			e.Inlines[0].Text = cut(e.Inlines[0].Text, units(e)+room)
			c.Body = append(c.Body, e)
			break
		}
		c.Body, spacing = append(c.Body, e), none
	}
	return c
}
