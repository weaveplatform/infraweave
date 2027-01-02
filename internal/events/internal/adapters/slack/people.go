package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

var _ chatting.System = (*Chat)(nil)

func (c *Chat) ask(ctx context.Context, account kernel.AccountID, method string, form url.Values, out any) (connecting.Connected, error) {
	w, err := c.connection(ctx, account)
	if err != nil {
		return w, err
	}
	return w, c.client.call(about(ctx, account), w.Environment, method, formType, []byte(form.Encode()), out, bearer(w))
}

// Person is what Slack says of who sent r. They are in the team when the
// connected workspace is the one they belong to, or one of those they belong to
// in their Enterprise organization. Slack's is_stranger does not tell: it is
// false for a person of another company in a channel shared with the app.
//
// ref: https://docs.slack.dev/apis/slack-connect#external
// ref: https://docs.slack.dev/enterprise/developing-for-enterprise-orgs#user_object_changes
// ref: https://docs.slack.dev/reference/objects/user-object
func (c *Chat) Person(ctx context.Context, r accessapi.ChatRequest) (accessapi.ChatUser, error) {
	id := r.User.ID
	//nolint:tagliatelle // Slack's names
	var out struct {
		User struct {
			Team       string `json:"team_id"`
			Deleted    *bool  `json:"deleted"`
			TZ         string `json:"tz"`
			RealName   string `json:"real_name"`
			TwoFactor  *bool  `json:"has_2fa"`
			Admin      *bool  `json:"is_admin"`
			Owner      *bool  `json:"is_owner"`
			Primary    *bool  `json:"is_primary_owner"`
			Restricted *bool  `json:"is_restricted"`
			Ultra      *bool  `json:"is_ultra_restricted"`
			Stranger   *bool  `json:"is_stranger"`
			Profile    struct {
				DisplayName string `json:"display_name"`
			} `json:"profile"`
			Enterprise *struct {
				ID             string   `json:"id"`
				EnterpriseID   string   `json:"enterprise_id"`
				EnterpriseName string   `json:"enterprise_name"`
				Admin          *bool    `json:"is_admin"`
				Owner          *bool    `json:"is_owner"`
				Teams          []string `json:"teams"`
			} `json:"enterprise_user"`
		} `json:"user"`
	}
	w, err := c.ask(ctx, r.Account, "users.info", url.Values{"user": {id}}, &out)
	if err != nil {
		return accessapi.ChatUser{}, err
	}
	u := out.User
	user := accessapi.ChatUser{
		ID: id, DisplayName: u.Profile.DisplayName, RealName: u.RealName, TimeZone: u.TZ, Deleted: u.Deleted, HasTwoFactor: u.TwoFactor,
		Admin: u.Admin, Owner: u.Owner, PrimaryOwner: u.Primary, Restricted: u.Restricted, UltraRestricted: u.Ultra, Stranger: u.Stranger,
		Team: u.Team, InTeam: w.TeamID != "" && u.Team == w.TeamID,
	}
	if e := u.Enterprise; e != nil {
		user.InTeam = user.InTeam || w.TeamID != "" && slices.Contains(e.Teams, w.TeamID)
		user.Enterprise = &accessapi.ChatEnterprise{ID: e.ID, EnterpriseID: e.EnterpriseID, EnterpriseName: e.EnterpriseName, Admin: e.Admin, Owner: e.Owner, Teams: e.Teams}
	}
	return user, nil
}

// Channel is where r was sent, chatting.ErrNoChannel when it is a private one
// the app is not in.
func (c *Chat) Channel(ctx context.Context, r accessapi.ChatRequest) (posting.Channel, error) {
	id := r.Channel.ID
	var out struct {
		Channel struct {
			Name string `json:"name"`
		} `json:"channel"`
	}
	_, err := c.ask(ctx, r.Account, "conversations.info", url.Values{"channel": {id}}, &out)
	if refusal, ok := errors.AsType[*port.ChatError](err); ok && refusal.Code == "channel_not_found" {
		return posting.Channel{}, chatting.ErrNoChannel
	}
	return posting.Channel{ID: id, Name: out.Channel.Name}, err
}

// Answer sends a to the path of an address Slack gave for it.
func (c *Chat) Answer(ctx context.Context, account kernel.AccountID, address string, a chatting.Answer) error {
	w, err := c.connection(ctx, account)
	if err != nil {
		return err
	}
	kind := "ephemeral"
	if a.Public {
		kind = "in_channel"
	}
	body, err := json.Marshal(map[string]any{"response_type": kind, "replace_original": false, "text": escape(a.Text)})
	if err != nil {
		return fmt.Errorf("encode an answer to Slack: %w", err)
	}
	host := strings.TrimSuffix(c.client.hosts[w.Environment].Answers, "/")
	_, err = c.client.post(about(ctx, account), host+address, "the answer's address", jsonType, body, nil)
	return err
}

func bearer(w connecting.Connected) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+string(w.Token.Reveal())) }
}
