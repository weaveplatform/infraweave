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
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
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

// about is ctx for calls that tell whether account's integration works.
func about(ctx context.Context, account kernel.AccountID) context.Context {
	return outbound.About(ctx, outbound.Subject{Account: account, Kind: internalerror.SlackIntegration, ID: account.ULID})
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
	err = c.client.call(about(ctx, account), w.Environment, method, jsonType, body, &out, bearer(w))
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
	fields := make([]text, 0, 3)
	for _, f := range m.Facts() {
		value := escape(f.Value.Text)
		if f.Value.URL != "" {
			value = link(f.Value)
		}
		fields = append(fields, markup("*"+f.Name+"*\n"+value))
	}
	head := markup("*" + escape(m.Title) + "*\n" + link(m.Commit))
	blocks := []block{{Type: "section", Text: &head}, {Type: "section", Fields: fields}}
	if m.Planned == runmessage.Shown {
		listed := markup(resources(m.Resources))
		blocks = append(blocks, block{Type: "section", Text: &listed})
	}
	buttons := make([]button, 0, 3)
	for _, b := range m.Buttons() {
		buttons = append(buttons, button{Type: "button", Action: b.Action, Style: styles[b.Action], Value: m.Run.String(), Text: text{Type: "plain_text", Text: b.Label}})
	}
	if len(buttons) > 0 {
		blocks = append(blocks, block{Type: "actions", Elements: buttons})
	}
	return attachment{Colour: colours[m.Colour], Fallback: escape(m.Title), Blocks: blocks}
}

var styles = map[string]string{runmessage.Confirm: "primary", runmessage.Discard: "danger"}

// longest is how much of a list of resources is sent. Slack takes 3,000
// characters in a section, of which the summary and the count need some.
const longest = 2800

const fence = "```"

// resources is r as a block of code. A fence in an address would end it.
func resources(r runmessage.Resources) string {
	line := func(s string) string { return escape(strings.ReplaceAll(s, "`", "'")) + "\n" }
	r = r.Within(longest, func(s string) int { return len(line(s)) })
	out := "*" + escape(r.Summary) + "*"
	if len(r.Lines) > 0 {
		out += "\n" + fence + "\n"
		for _, one := range r.Lines {
			out += line(one)
		}
		out += fence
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
