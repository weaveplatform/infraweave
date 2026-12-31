package slack

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

// The variables the run reads, and the settings of the hosted-chat-services
// environment that set them in CI.
const (
	envToken       = "LAB_SLACK_BOT_TOKEN" //nolint:gosec // a variable's name
	envChannel     = "LAB_SLACK_CHANNEL_ID"
	envMember      = "LAB_SLACK_MEMBER_ID"
	settingToken   = "CHAT_SLACK_BOT_TOKEN" //nolint:gosec // as above
	settingChannel = "CHAT_SLACK_CHANNEL_ID"
	settingMember  = "CHAT_SLACK_MEMBER_ID"
)

// Service is Slack.
type Service struct {
	// Origin is where Slack's web API is; empty is Slack's own. Only a test
	// sets it, to a fake.
	Origin string
}

var _ hostedchatservices.Service = Service{}

// Spec is what Slack is to the platform.
func (Service) Spec() hostedchatservices.Spec {
	return hostedchatservices.Spec{Name: "slack", Prerequisites: []hostedchatservices.Prerequisite{
		{Env: envToken, Setting: settingToken},
		{Env: envChannel, Setting: settingChannel},
		{Env: envMember, Setting: settingMember},
	}, Leaves: "messages"}
}

// How a run that publishes nothing else of them calls the app's own IDs.
const (
	appUser = "Slack app's user"
	appBot  = "Slack app's bot"
)

// identity is what auth.test answers of the app.
type identity struct {
	Team   string `json:"team"`
	TeamID string `json:"team_id"` //nolint:tagliatelle // Slack's names
	UserID string `json:"user_id"` //nolint:tagliatelle // as above
	BotID  string `json:"bot_id"`  //nolint:tagliatelle // as above
}

// Check asks Slack who the token is of, whether it carries every permission
// the test's app manifest asks for, whether the member is a person of that
// workspace, and whether the app is in the channel.
func (s Service) Check(ctx context.Context, h hostedchatservices.Host) (hostedchatservices.Target, error) {
	c := s.client(h)
	wrong := func(setting string, err error) (hostedchatservices.Target, error) {
		return hostedchatservices.Target{}, fmt.Errorf("%w: the %s environment's %s: %w", hostedchatservices.ErrPrerequisite, hostedchatservices.Environment, setting, err)
	}
	var app identity
	header, err := c.call(ctx, "auth.test", nil, &app)
	if err != nil {
		return wrong(settingToken, err)
	}
	granted := strings.FieldsFunc(header.Get("X-OAuth-Scopes"), func(r rune) bool { return r == ',' || r == ' ' })
	lacking := slices.DeleteFunc(chatlive.SlackScopes(), func(scope string) bool { return slices.Contains(granted, scope) })
	if len(lacking) > 0 {
		return wrong(settingToken, fmt.Errorf("%w: the app lacks the permission %s; make it from the test's app manifest", ErrSlack, strings.Join(lacking, ", ")))
	}

	channel, member := strings.TrimSpace(h.Getenv(envChannel)), strings.TrimSpace(h.Getenv(envMember))
	person, err := c.member(ctx, member, app.TeamID)
	if err != nil {
		return wrong(settingMember, err)
	}
	//nolint:tagliatelle // Slack's names
	var in struct {
		Channel struct {
			IsMember bool `json:"is_member"`
		} `json:"channel"`
	}
	if _, err := c.call(ctx, "conversations.info", url.Values{"channel": {channel}}, &in); err != nil {
		return wrong(settingChannel, err)
	}
	if !in.Channel.IsMember {
		return wrong(settingChannel, fmt.Errorf("%w: the app is not in the channel; invite it there", ErrSlack))
	}
	return hostedchatservices.Target{
		Workspace: chatlive.Workspace{ID: app.TeamID, Name: app.Team},
		Channel:   channel,
		Member:    member,
		Identifiers: []evidence.Identifier{
			{Key: "Slack workspace", Value: app.TeamID},
			{Key: appUser, Value: app.UserID},
			{Key: appBot, Value: app.BotID},
			{Key: "Slack channel", Value: channel},
			{Key: "Slack member", Value: member},
		},
		Names: append(person, evidence.Identifier{Key: "Slack workspace name", Value: app.Team}),
	}, nil
}

// member checks that id is a person of the workspace team and returns what
// people call them.
func (c client) member(ctx context.Context, id, team string) ([]evidence.Identifier, error) {
	//nolint:tagliatelle // Slack's names
	var in struct {
		User struct {
			TeamID   string `json:"team_id"`
			Name     string `json:"name"`
			RealName string `json:"real_name"`
			Deleted  bool   `json:"deleted"`
			IsBot    bool   `json:"is_bot"`
			Profile  struct {
				DisplayName string `json:"display_name"`
			} `json:"profile"`
		} `json:"user"`
	}
	if _, err := c.call(ctx, "users.info", url.Values{"user": {id}}, &in); err != nil {
		return nil, err
	}
	switch u := in.User; {
	case u.TeamID != team:
		return nil, fmt.Errorf("%w: the member is of another workspace", ErrSlack)
	case u.Deleted:
		return nil, fmt.Errorf("%w: the member's account is deactivated", ErrSlack)
	case u.IsBot:
		return nil, fmt.Errorf("%w: the member is a bot", ErrSlack)
	}
	var names []evidence.Identifier
	for _, name := range []string{in.User.RealName, in.User.Profile.DisplayName, in.User.Name} {
		names = append(names, evidence.Identifier{Key: "Slack member name", Value: name})
	}
	return names, nil
}
