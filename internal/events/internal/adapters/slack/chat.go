package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Connections reads an account's workspace with its token.
type Connections interface {
	Connection(ctx context.Context, account kernel.AccountID) (connecting.Connected, error)
}

// Chat writes messages to the workspaces of accounts.
type Chat struct {
	client *Client
	of     Connections
}

// NewChat writes with c to the workspaces of answers.
func NewChat(c *Client, of Connections) *Chat { return &Chat{client: c, of: of} }

// The buttons' names, which Slack sends back with the run's ID when one is
// pressed.
const (
	Confirm     = "run.confirm"
	Discard     = "run.discard"
	ShowChanges = "run.show_changes"
	HideChanges = "run.hide_changes"
)

// Slack's JSON of a message.
//
//nolint:tagliatelle // Slack's names
type (
	payload struct {
		Channel     string       `json:"channel"`
		TS          string       `json:"ts,omitempty"`
		Thread      string       `json:"thread_ts,omitempty"`
		Text        string       `json:"text"`
		Parse       string       `json:"parse,omitempty"`
		UnfurlLinks *bool        `json:"unfurl_links,omitempty"`
		UnfurlMedia *bool        `json:"unfurl_media,omitempty"`
		Attachments []attachment `json:"attachments,omitempty"`
	}
	attachment struct {
		Colour   string  `json:"color,omitempty"`
		Fallback string  `json:"fallback"`
		Blocks   []block `json:"blocks"`
	}
	block struct {
		Type     string   `json:"type"`
		Text     *text    `json:"text,omitempty"`
		Fields   []text   `json:"fields,omitempty"`
		Elements []button `json:"elements,omitempty"`
	}
	text struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Verbatim bool   `json:"verbatim,omitempty"`
	}
	button struct {
		Type   string `json:"type"`
		Action string `json:"action_id"`
		Style  string `json:"style,omitempty"`
		Value  string `json:"value"`
		Text   text   `json:"text"`
	}
)

// Post implements posting.Chat.
func (c *Chat) Post(ctx context.Context, to posting.Destination, content posting.Content) (string, error) {
	p := lay(content)
	p.Channel, p.Thread = to.Channel, to.Thread
	return c.send(ctx, to.Account, "chat.postMessage", p)
}

// Edit implements posting.Chat.
func (c *Chat) Edit(ctx context.Context, to posting.Destination, id string, content posting.Content) error {
	p := lay(content)
	p.Channel, p.TS = to.Channel, id
	_, err := c.send(ctx, to.Account, "chat.update", p)
	if refusal, ok := errors.AsType[*port.ChatError](err); ok && refusal.Code == "message_not_found" {
		return posting.ErrDeleted
	}
	return err
}

func (c *Chat) connection(ctx context.Context, account kernel.AccountID) (connecting.Connected, error) {
	w, err := c.of.Connection(ctx, account)
	if errors.Is(err, connecting.ErrNotConnected) {
		return w, posting.ErrNotConnected
	}
	return w, err //nolint:wrapcheck // the store names the read
}

func (c *Chat) send(ctx context.Context, account kernel.AccountID, method string, p payload) (string, error) {
	w, err := c.connection(ctx, account)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode a message to Slack: %w", err)
	}
	var out struct {
		TS string `json:"ts"`
	}
	err = c.client.call(ctx, w.Environment, method, jsonType, body, &out, bearer(w))
	return out.TS, err
}

const jsonType = "application/json; charset=utf-8"

// lay is c as Slack shows it. Only what a policy's author wrote is Slack's
// markup; all other text is escaped, and Slack is told to make no links or
// mentions of it by itself.
func lay(c posting.Content) payload {
	if c.Written {
		// Without link_names Slack makes no mention of a bare @channel or
		// #general, and without parse its author's markup counts. A bare address
		// becomes a link to itself.
		//
		// ref: https://docs.slack.dev/messaging/formatting-message-text#automatic-parsing
		return payload{Text: c.Text}
	}
	words := make([]string, 0, len(c.Mentions.Users)+len(c.Mentions.Groups)+1)
	for _, id := range c.Mentions.Users {
		words = append(words, "<@"+escape(id)+">")
	}
	for _, id := range c.Mentions.Groups {
		words = append(words, "<!subteam^"+escape(id)+">")
	}
	if c.Text != "" {
		words = append(words, escape(c.Text))
	}
	p := payload{Text: strings.Join(words, " "), Parse: "none", UnfurlLinks: new(bool), UnfurlMedia: new(bool)}
	if c.Run != nil {
		p.Attachments = []attachment{card(*c.Run)}
	}
	return p
}

var colours = map[runmessage.Colour]string{runmessage.Yellow: "#ECB22E", runmessage.Blue: "#36C5F0", runmessage.Red: "#E01E5A"}

func card(m runmessage.Message) attachment {
	owner := "Stack"
	if m.IsModule {
		owner = "Module"
	}
	fields := []text{markup("*Current state*\n" + escape(m.State))}
	if m.Delta != "" {
		fields = append(fields, markup("*Delta*\n"+escape(m.Delta)))
	}
	fields = append(fields, markup("*"+owner+"*\n"+link(m.Stack)))
	head := markup("*" + escape(m.Title) + "*\n" + link(m.Commit))
	blocks := []block{{Type: "section", Text: &head}, {Type: "section", Fields: fields}}
	if m.Planned == runmessage.Shown {
		listed := markup(resources(m.Resources))
		blocks = append(blocks, block{Type: "section", Text: &listed})
	}
	if buttons := buttonsOf(m); len(buttons) > 0 {
		blocks = append(blocks, block{Type: "actions", Elements: buttons})
	}
	return attachment{Colour: colours[m.Colour], Fallback: escape(m.Title), Blocks: blocks}
}

func buttonsOf(m runmessage.Message) []button {
	var out []button
	add := func(action, style, label string) {
		out = append(out, button{Type: "button", Action: action, Style: style, Value: m.Run.String(), Text: text{Type: "plain_text", Text: label}})
	}
	if m.Decide {
		add(Confirm, "primary", "Confirm")
		add(Discard, "danger", "Discard")
	}
	switch m.Planned {
	case runmessage.Hidden:
		add(ShowChanges, "", "Show planned changes")
	case runmessage.Shown:
		add(HideChanges, "", "Hide planned changes")
	case runmessage.None:
	}
	return out
}

// longest is how much of a list of resources is sent. Slack takes 3,000
// characters in a section, of which the summary and the count need some.
const longest = 2800

const fence = "```"

// resources is r as a block of code. A fence in an address would end it.
func resources(r runmessage.Resources) string {
	out, kept := "*"+escape(r.Summary)+"*", ""
	for i, line := range r.Lines {
		line = escape(strings.ReplaceAll(line, "`", "'")) + "\n"
		if len(kept)+len(line) > longest {
			r.More += len(r.Lines) - i
			break
		}
		kept += line
	}
	if kept != "" {
		out += "\n" + fence + "\n" + kept + fence
	}
	if r.More > 0 {
		out += "\n" + runmessage.More(r.More)
	}
	return out
}

func link(l runmessage.Link) string { return "<" + escape(l.URL) + "|" + escape(l.Text) + ">" }

func markup(s string) text { return text{Type: "mrkdwn", Text: s, Verbatim: true} }

// Escape implements posting.Chat.
func (*Chat) Escape(text string) string { return escape(text) }

// escape makes s text that can hold no link and no mention.
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

var _ posting.Chat = (*Chat)(nil)
