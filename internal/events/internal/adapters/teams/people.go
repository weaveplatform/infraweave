package teams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

var _ chatting.System = (*Chat)(nil)

// member is a person in a channel, as Teams describes them.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/get-teams-context
type member struct {
	Name    string `json:"name"`
	Given   string `json:"givenName"`
	Surname string `json:"surname"`
	Entra   string `json:"aadObjectId"`
	Tenant  string `json:"tenantId"`
	Role    string `json:"userRole"`
	Login   string `json:"userPrincipalName"`
}

// external marks the principal name that Entra gives somebody who was invited
// from another organization.
//
// ref: https://learn.microsoft.com/en-us/entra/external-id/user-properties#user-principal-name
const external = "#EXT#"

// invited reports whether m has an account in the tenant whose channel it is in
// without belonging there. Somebody whom Microsoft does not describe enough to
// tell counts as invited.
func (m member) invited() bool {
	return m.Login == "" || strings.Contains(strings.ToUpper(m.Login), external) || m.Role != "" && !strings.EqualFold(m.Role, "user")
}

// person describes the person id in channel, who may be named by the bot's ID
// for them, by Entra's or by their principal name.
func (c *Client) person(ctx context.Context, app joining.App, address, channel, id string) (member, error) {
	var out member
	err := c.call(ctx, app, address, request{
		name: "a person", method: http.MethodGet, path: "conversations/" + url.PathEscape(channel) + "/members/" + url.PathEscape(id),
	}, &out)
	return out, err
}

// away are Microsoft's codes for a channel the bot can't see.
var away = map[string]bool{"BotNotInConversationRoster": true, "ConversationNotFound": true}

// Person is what Teams says of who sent r, by the channel it was sent in: a
// person of another tenant in a shared channel is not in the team. They are in
// the team, as the grants mean it, when Microsoft names the bot's tenant as
// theirs and they were not invited to it. Of a guest, Microsoft states no other
// organization, so none is.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/build-apps-for-shared-private-channels
func (c *Chat) Person(ctx context.Context, r accessapi.ChatRequest) (accessapi.ChatUser, error) {
	app, team, ok, err := c.of.Reach(ctx, r.Account, r.Channel.ID)
	if err == nil && !ok {
		// The channel may be newer than what was last read of the team.
		if _, err = c.of.Read(ctx, joining.Key{Account: r.Account, Team: r.Team.ID}); err == nil {
			app, team, ok, err = c.of.Reach(ctx, r.Account, r.Channel.ID)
		}
	}
	if err != nil {
		return accessapi.ChatUser{}, err //nolint:wrapcheck // the service names the step
	}
	if !ok {
		return accessapi.ChatUser{}, chatting.ErrNoChannel
	}
	m, err := c.client.person(ctx, app, team.Address, r.Channel.ID, r.User.ID)
	if refusal, ok := errors.AsType[*port.ChatError](err); ok && away[refusal.Code] {
		return accessapi.ChatUser{}, chatting.ErrNoChannel
	}
	if err != nil {
		return accessapi.ChatUser{}, err
	}
	if !strings.EqualFold(m.Entra, r.User.ID) {
		return accessapi.ChatUser{}, errPerson
	}
	home := strings.EqualFold(m.Tenant, app.Tenant)
	user := accessapi.ChatUser{ID: r.User.ID, DisplayName: m.Name, RealName: strings.TrimSpace(m.Given + " " + m.Surname), Team: strings.ToLower(m.Tenant)}
	if user.InTeam = home && !m.invited(); home && !user.InTeam {
		user.Team = ""
	}
	return user, nil
}

var errPerson = errors.New("Microsoft described another person than the one who was asked for") //nolint:staticcheck // Microsoft is a name

// Channel is where r was sent. Its name is the one in the list of the team's.
func (c *Chat) Channel(ctx context.Context, r accessapi.ChatRequest) (posting.Channel, error) {
	_, _, err := c.reach(ctx, r.Account, r.Channel.ID)
	if errors.Is(err, posting.ErrNoChannel) {
		return posting.Channel{}, chatting.ErrNoChannel
	}
	return posting.Channel{ID: r.Channel.ID}, err
}

// whereabouts are where a request is answered: the thread it was sent in, and
// the bot's ID for the person.
type whereabouts struct {
	Channel string `json:"channel"`
	Root    string `json:"root"`
	Person  string `json:"person"`
}

func (w whereabouts) address() string {
	raw, _ := json.Marshal(w) //nolint:errchkjson // strings always encode
	return string(raw)
}

// Answer implements chatting.System.
func (c *Chat) Answer(ctx context.Context, account kernel.AccountID, address string, a chatting.Answer) error {
	var to whereabouts
	if err := json.Unmarshal([]byte(address), &to); err != nil {
		return fmt.Errorf("decode where a request of Teams' is answered: %w", err)
	}
	app, at, err := c.reach(ctx, account, to.Channel)
	if err != nil {
		return err
	}
	return c.client.answer(ctx, app, at, to, a)
}

// answer says a in the thread, to the person alone unless it is public. Where
// Teams refuses a private message everybody in the channel sees it.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/agents-in-teams/targeted-messages
func (c *Client) answer(ctx context.Context, app joining.App, address string, to whereabouts, a chatting.Answer) error {
	if !a.Public && to.Person != "" {
		thread := to.Channel
		if to.Root != "" {
			thread += threaded + to.Root
		}
		err := c.call(ctx, app, address, request{
			name: "a private message", method: http.MethodPost, path: "conversations/" + url.PathEscape(thread) + "/activities?isTargetedActivity=true",
			body: message{Type: "message", Text: a.Text, Format: plainText, Recipient: &recipient{ID: to.Person}},
		}, nil)
		if refusal, ok := errors.AsType[*port.ChatError](err); !ok || refusal.Later {
			return err
		}
	}
	return c.Say(ctx, app, address, to.Channel, to.Root, a.Text)
}
