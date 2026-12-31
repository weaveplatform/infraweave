package msgraph

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	kiotaazure "github.com/microsoft/kiota-authentication-azure-go"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
	"github.com/microsoftgraph/msgraph-sdk-go/models"
	"github.com/microsoftgraph/msgraph-sdk-go/models/odataerrors"
	"github.com/microsoftgraph/msgraph-sdk-go/teams"

	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

// Origin is Microsoft Graph's address.
const Origin = "https://graph.microsoft.com"

// Refusal is an answer of Graph's that is no success.
type Refusal struct {
	Doing         string
	Status        int
	Code, Message string
}

func (r *Refusal) Error() string {
	return strings.TrimSpace(fmt.Sprintf("Microsoft Graph answered %d %s to %s: %s", r.Status, r.Code, r.Doing, r.Message))
}

// Refused reports whether err is Graph's refusal with one of the statuses.
func Refused(err error, statuses ...int) bool {
	r, ok := errors.AsType[*Refusal](err)
	return ok && slices.Contains(statuses, r.Status)
}

func failed(doing string, err error) error {
	if err == nil {
		return nil
	}
	refusal, ok := errors.AsType[*odataerrors.ODataError](err)
	if !ok {
		return fmt.Errorf("ask Microsoft Graph to %s: %w", doing, err)
	}
	r := &Refusal{Doing: doing, Status: refusal.ResponseStatusCode}
	if e := refusal.GetErrorEscaped(); e != nil {
		r.Code, r.Message = text(e.GetCode()), text(e.GetMessage())
	}
	return r
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Client reaches one team as the bot's app.
type Client struct {
	graph     *msgraphsdk.GraphServiceClient
	team, app string
}

// New returns the client of the team whose app is called app in the
// organisation's app list. origin is Origin but in a test.
func New(credential azcore.TokenCredential, origin, team, app string) (*Client, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return nil, fmt.Errorf("parse Microsoft Graph's address: %w", err)
	}
	auth, err := kiotaazure.NewAzureIdentityAuthenticationProviderWithScopesAndValidHosts(credential, []string{Origin + "/.default"}, []string{u.Hostname()})
	if err != nil {
		return nil, fmt.Errorf("sign in to Microsoft Graph: %w", err)
	}
	adapter, err := msgraphsdk.NewGraphRequestAdapter(auth)
	if err != nil {
		return nil, fmt.Errorf("reach Microsoft Graph: %w", err)
	}
	adapter.SetBaseUrl(origin + "/v1.0")
	return &Client{graph: msgraphsdk.NewGraphServiceClient(adapter), team: team, app: app}, nil
}

// plan is the part of a subscription that is Teams.
//
// ref: https://learn.microsoft.com/en-us/entra/identity/users/licensing-service-plan-reference
const plan = "TEAMS1"

// Unlicensed is why the organisation cannot use Teams, "" when it can: a
// subscription with Teams is enabled, or in the grace period after its end,
// and somebody has a licence of it.
//
// ref: https://learn.microsoft.com/en-us/graph/api/resources/subscribedsku
func (c *Client) Unlicensed(ctx context.Context) (string, error) {
	in, err := c.graph.SubscribedSkus().Get(ctx, nil)
	if err != nil {
		return "", failed("list the organisation's subscriptions", err)
	}
	why := "the organisation has no subscription with Microsoft Teams"
	for _, s := range in.GetValue() {
		if !slices.ContainsFunc(s.GetServicePlans(), func(p models.ServicePlanInfoable) bool { return text(p.GetServicePlanName()) == plan }) {
			continue
		}
		state := text(s.GetCapabilityStatus())
		if state != "Enabled" && state != "Warning" {
			why = "the organisation's subscription with Microsoft Teams is " + cmp.Or(state, "in no state")
			continue
		}
		if used := s.GetConsumedUnits(); used != nil && *used > 0 {
			return "", nil
		}
		why = "nobody in the organisation has a licence for Microsoft Teams"
	}
	return why, nil
}

func (c *Client) at() *teams.TeamItemRequestBuilder { return c.graph.Teams().ByTeamId(c.team) }

// installation is the ID of the app's installation in the team, "" without
// one.
func (c *Client) installation(ctx context.Context) (string, error) {
	in, err := c.at().InstalledApps().Get(ctx, &teams.ItemInstalledAppsRequestBuilderGetRequestConfiguration{
		QueryParameters: &teams.ItemInstalledAppsRequestBuilderGetQueryParameters{Expand: []string{"teamsApp"}},
	})
	if err != nil {
		return "", failed("list the apps of the team", err)
	}
	for _, i := range in.GetValue() {
		if app := i.GetTeamsApp(); app != nil && text(app.GetId()) == c.app {
			return text(i.GetId()), nil
		}
	}
	return "", nil
}

// Installed reports whether the app is in the team.
func (c *Client) Installed(ctx context.Context) (bool, error) {
	id, err := c.installation(ctx)
	return id != "", err
}

// Install adds the app to the team and grants it there what the test's app
// package asks for.
//
// ref: https://learn.microsoft.com/en-us/graph/api/team-post-installedapps
func (c *Client) Install(ctx context.Context) error {
	permissions := chatlive.TeamsPermissions()
	grants := make([]models.TeamsAppResourceSpecificPermissionable, 0, len(permissions))
	for _, name := range permissions {
		kind := models.APPLICATION_TEAMSAPPRESOURCESPECIFICPERMISSIONTYPE
		p := models.NewTeamsAppResourceSpecificPermission()
		p.SetPermissionValue(&name)
		p.SetPermissionType(&kind)
		grants = append(grants, p)
	}
	set := models.NewTeamsAppPermissionSet()
	set.SetResourceSpecificPermissions(grants)
	in := models.NewTeamsAppInstallation()
	in.SetConsentedPermissionSet(set)
	in.SetAdditionalData(map[string]any{"teamsApp@odata.bind": Origin + "/v1.0/appCatalogs/teamsApps/" + c.app})
	_, err := c.at().InstalledApps().Post(ctx, in, nil)
	return failed("add the app to the team", err)
}

// Uninstall removes the app from the team, and does nothing when it is not
// there.
func (c *Client) Uninstall(ctx context.Context) error {
	id, err := c.installation(ctx)
	if err != nil || id == "" {
		return err
	}
	return failed("remove the app from the team", c.at().InstalledApps().ByTeamsAppInstallationId(id).Delete(ctx, nil))
}

// Channel is a channel of the team.
type Channel struct{ ID, Name string }

// Channels are the team's channels.
func (c *Client) Channels(ctx context.Context) ([]Channel, error) {
	in, err := c.at().Channels().Get(ctx, nil)
	if err != nil {
		return nil, failed("list the channels of the team", err)
	}
	out := make([]Channel, 0, len(in.GetValue()))
	for _, one := range in.GetValue() {
		out = append(out, Channel{ID: text(one.GetId()), Name: text(one.GetDisplayName())})
	}
	return out, nil
}

// CreateChannel makes a channel that everybody in the team sees.
func (c *Client) CreateChannel(ctx context.Context, name string) (string, error) {
	in := models.NewChannel()
	in.SetDisplayName(&name)
	kind := models.STANDARD_CHANNELMEMBERSHIPTYPE
	in.SetMembershipType(&kind)
	made, err := c.at().Channels().Post(ctx, in, nil)
	if err != nil {
		return "", failed("create a channel", err)
	}
	return text(made.GetId()), nil
}

// DeleteChannel deletes a channel.
func (c *Client) DeleteChannel(ctx context.Context, id string) error {
	return failed("delete a channel", c.at().Channels().ByChannelId(id).Delete(ctx, nil))
}

// Messages are the messages of a channel, replies among them, oldest first.
//
// ref: https://learn.microsoft.com/en-us/graph/api/channel-list-messages
func (c *Client) Messages(ctx context.Context, channel string) ([]chatlive.Message, error) {
	const doing = "read the messages of the channel"
	var out []chatlive.Message
	page := c.at().Channels().ByChannelId(channel).Messages()
	size := int32(50)
	config := &teams.ItemChannelsItemMessagesRequestBuilderGetRequestConfiguration{
		QueryParameters: &teams.ItemChannelsItemMessagesRequestBuilderGetQueryParameters{Expand: []string{"replies"}, Top: &size},
	}
	for {
		in, err := page.Get(ctx, config)
		if err != nil {
			return nil, failed(doing, err)
		}
		for _, m := range in.GetValue() {
			for _, one := range append([]models.ChatMessageable{m}, m.GetReplies()...) {
				// A note of Teams', such as that a channel was made, is no message.
				if kind := one.GetMessageType(); kind == nil || *kind != models.MESSAGE_CHATMESSAGETYPE || one.GetDeletedDateTime() != nil {
					continue
				}
				shown, err := message(one)
				if err != nil {
					return nil, err
				}
				out = append(out, shown)
			}
		}
		next := text(in.GetOdataNextLink())
		if next == "" {
			break
		}
		page, config = page.WithUrl(next), nil
	}
	slices.SortFunc(out, func(a, b chatlive.Message) int {
		return cmp.Or(cmp.Compare(len(a.ID), len(b.ID)), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// message is m with its words and its cards, which Graph has as text, as the
// JSON they are.
func message(m models.ChatMessageable) (chatlive.Message, error) {
	var body struct {
		Text  string            `json:"text"`
		Cards []json.RawMessage `json:"cards,omitempty"`
	}
	if b := m.GetBody(); b != nil {
		body.Text = text(b.GetContent())
	}
	for _, a := range m.GetAttachments() {
		if card := text(a.GetContent()); json.Valid([]byte(card)) {
			body.Cards = append(body.Cards, json.RawMessage(card))
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return chatlive.Message{}, fmt.Errorf("encode a message: %w", err)
	}
	return chatlive.Message{ID: text(m.GetId()), Thread: text(m.GetReplyToId()), Edited: m.GetLastEditedDateTime() != nil, Body: raw}, nil
}
