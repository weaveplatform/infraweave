package slack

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
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

var _ chatting.System = (*Chat)(nil)

func (c *Chat) ask(ctx context.Context, account kernel.AccountID, method string, form url.Values, out any) error {
	w, err := c.connection(ctx, account)
	if err != nil {
		return err
	}
	return c.client.call(ctx, w.Environment, method, formType, []byte(form.Encode()), out, bearer(w))
}

// Person is what Slack says of the person id.
//
// ref: https://docs.slack.dev/reference/objects/user-object
func (c *Chat) Person(ctx context.Context, account kernel.AccountID, id string) (accessapi.ChatUser, error) {
	//nolint:tagliatelle // Slack's names
	var out struct {
		User struct {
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
	if err := c.ask(ctx, account, "users.info", url.Values{"user": {id}}, &out); err != nil {
		return accessapi.ChatUser{}, err
	}
	u := out.User
	user := accessapi.ChatUser{
		ID: id, DisplayName: u.Profile.DisplayName, RealName: u.RealName, TimeZone: u.TZ, Deleted: u.Deleted, HasTwoFactor: u.TwoFactor,
		Admin: u.Admin, Owner: u.Owner, PrimaryOwner: u.Primary, Restricted: u.Restricted, UltraRestricted: u.Ultra, Stranger: u.Stranger,
	}
	if e := u.Enterprise; e != nil {
		user.Enterprise = &accessapi.ChatEnterprise{ID: e.ID, EnterpriseID: e.EnterpriseID, EnterpriseName: e.EnterpriseName, Admin: e.Admin, Owner: e.Owner, Teams: e.Teams}
	}
	return user, nil
}

// Channel is the channel id, chatting.ErrNoChannel when it is a private one
// the app is not in.
func (c *Chat) Channel(ctx context.Context, account kernel.AccountID, id string) (posting.Channel, error) {
	var out struct {
		Channel struct {
			Name string `json:"name"`
		} `json:"channel"`
	}
	err := c.ask(ctx, account, "conversations.info", url.Values{"channel": {id}}, &out)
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
	_, err = c.client.post(ctx, host+address, "the answer's address", jsonType, body, nil)
	return err
}

func bearer(w connecting.Connected) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+string(w.Token.Reveal())) }
}
