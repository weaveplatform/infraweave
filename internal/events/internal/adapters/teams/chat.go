package teams

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
)

// Connections finds the bot and the team by which an account reaches a
// channel, false when it reaches it by none; *joining.Service is one.
type Connections interface {
	Reach(ctx context.Context, account kernel.AccountID, channel string) (joining.App, joining.Team, bool, error)
	// Read asks Microsoft for the channels of a team anew.
	Read(ctx context.Context, team joining.Key) ([]joining.Channel, error)
}

// Chat writes messages to the channels of accounts, and describes who asks for
// something there.
type Chat struct {
	client *Client
	of     Connections
	keys   Keys
}

// NewChat writes with c to the channels of answers. The buttons it makes hold
// proofs by keys.
func NewChat(c *Client, of Connections, keys Keys) *Chat {
	return &Chat{client: c, of: of, keys: keys}
}

// about is ctx for calls that tell whether account's integration works.
func about(ctx context.Context, account kernel.AccountID) context.Context {
	return outbound.About(ctx, outbound.Subject{Account: account, Kind: internalerror.TeamsIntegration, ID: account.ULID})
}

func (c *Chat) reach(ctx context.Context, account kernel.AccountID, channel string) (joining.App, string, error) {
	app, team, ok, err := c.of.Reach(ctx, account, channel)
	if err == nil && !ok {
		err = posting.ErrNoChannel
	}
	return app, team.Address, err //nolint:wrapcheck // the store names the read
}

// Post implements posting.Chat.
func (c *Chat) Post(ctx context.Context, to posting.Destination, content posting.Content) (string, error) {
	app, address, err := c.reach(ctx, to.Account, to.Channel)
	if err != nil {
		return "", err
	}
	m, err := c.lay(about(ctx, to.Account), app, address, to, content)
	if err != nil {
		return "", err
	}
	return c.client.post(about(ctx, to.Account), app, address, to.Channel, to.Thread, m)
}

// Edit implements posting.Chat.
func (c *Chat) Edit(ctx context.Context, to posting.Destination, id string, content posting.Content) error {
	app, address, err := c.reach(ctx, to.Account, to.Channel)
	if err != nil {
		return err
	}
	m, err := c.lay(about(ctx, to.Account), app, address, to, content)
	if err != nil {
		return err
	}
	err = c.client.call(about(ctx, to.Account), app, address, request{
		name: "a change of a message", method: http.MethodPut,
		path: "conversations/" + url.PathEscape(to.Channel) + "/activities/" + url.PathEscape(id), body: m,
	}, nil)
	if refusal, ok := errors.AsType[*port.ChatError](err); ok && refusal.Code == "ActivityNotFoundInConversation" {
		return posting.ErrDeleted
	}
	return err
}

// lay is content as Teams shows it. Only what a policy's author wrote is
// Markdown. All else is a card that shows its text as it is.
func (c *Chat) lay(ctx context.Context, app joining.App, address string, to posting.Destination, content posting.Content) (message, error) {
	if content.Written {
		text := content.Text
		if room := longest - units(message{Type: "message", Text: ellipsis, Format: markdown}); units(text) > room {
			text = cut(text, room)
		}
		return message{Type: "message", Text: text, Format: markdown}, nil
	}
	words, entities := make([]string, 0, len(content.Mentions.Users)), make([]entity, 0, len(content.Mentions.Users))
	for _, id := range content.Mentions.Users {
		name, err := c.name(ctx, app, address, to.Channel, id)
		if err != nil {
			return message{}, err
		}
		if name == "" {
			words = append(words, unmarked(id))
			continue
		}
		mention := entity{Type: "mention", Text: "<at>" + name + "</at>", Mentioned: mentioned{ID: id, Name: name}}
		words, entities = append(words, mention.Text), append(entities, mention)
	}
	m := message{Type: "message", Attachments: []attachment{{ContentType: cardType}}}
	called := element{Type: "TextBlock", Wrap: true, Text: strings.Join(words, " ")}
	// A character takes at most six units in JSON, and the summary has a name and
	// quotes besides.
	room := longest - units(m) - units(called) - units(entities) - 7*clipped
	var shown card
	if content.Run != nil {
		buttons, err := c.buttons(to.Account, *content.Run)
		if err != nil {
			return message{}, err
		}
		m.Summary, shown = clip(content.Run.Title), runCard(*content.Run, buttons, room)
	} else {
		m.Summary, shown = clip(content.Text), textCard(content.Text, room)
	}
	shown.Teams.Entities = entities
	if len(words) > 0 {
		shown.Body = append([]element{called}, shown.Body...)
	}
	m.Attachments[0].Content = shown
	return m, nil
}

// name is what the person id is called in channel, "" for one who is not in it:
// Teams could refuse a message that mentions them.
func (c *Chat) name(ctx context.Context, app joining.App, address, channel, id string) (string, error) {
	person, err := c.client.person(ctx, app, address, channel, id)
	if refusal, ok := errors.AsType[*port.ChatError](err); ok && !refusal.Later {
		return "", nil
	}
	return cmp.Or(unmarked(person.Name), unmarked(id)), err
}

// unmarked is s without what a TextBlock would take for Markdown or a tag. The
// text of a mention has to be the same in the card and in its entity, so it can't
// be escaped.
func unmarked(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune("<>[]()*_`\\\r\n", r) }), "")
}

var _ posting.Chat = (*Chat)(nil)
