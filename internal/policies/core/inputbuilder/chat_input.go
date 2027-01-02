package inputbuilder

import (
	"reflect"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/inputs"
)

// chatInput sets the member of in that names the chat system request came
// from. A fact the system does not give stays out of the document, so a
// policy that needs it is undefined and refuses.
func chatInput(in *inputs.LoginInput, request accessapi.LoginRequest) error {
	c, u := request.Chat, request.Chat.User
	if !reflect.ValueOf(request.Session).IsZero() || c.Channel.ID == "" || c.Team.ID == "" || u.ID == "" {
		return policyapi.ErrInput
	}
	user := inputs.SlackUser{
		ID: inputs.Value(u.ID), DisplayName: said(u.DisplayName), RealName: said(u.RealName), Tz: said(u.TimeZone),
		Deleted: loginOptional(u.Deleted), Has2fa: loginOptional(u.HasTwoFactor), IsAdmin: loginOptional(u.Admin),
		IsOwner: loginOptional(u.Owner), IsPrimaryOwner: loginOptional(u.PrimaryOwner), IsRestricted: loginOptional(u.Restricted),
		IsUltraRestricted: loginOptional(u.UltraRestricted), IsStranger: loginOptional(u.Stranger),
	}
	if e := u.Enterprise; e != nil {
		user.Enterprise = inputs.Value(inputs.SlackUserEnterprise{
			ID: said(e.ID), EnterpriseID: said(e.EnterpriseID), EnterpriseName: said(e.EnterpriseName),
			IsAdmin: loginOptional(e.Admin), IsOwner: loginOptional(e.Owner), Teams: inputs.Value(slices.Clone(e.Teams)),
		})
	}
	chat := inputs.Value(inputs.Slack{
		Channel: inputs.Value(inputs.SlackChannel{ID: inputs.Value(c.Channel.ID), Name: said(c.Channel.Name)}),
		Team:    inputs.Value(inputs.SlackTeam{ID: inputs.Value(c.Team.ID), Name: said(c.Team.Name)}),
		Command: inputs.Value(c.Command), User: inputs.Value(user),
	})
	switch c.System {
	case accessapi.Slack:
		in.Slack = chat
	case accessapi.MicrosoftTeams:
		in.Teams = chat
	default:
		return policyapi.ErrInput
	}
	return nil
}

func said(value string) inputs.Field[string] {
	if value == "" {
		return inputs.Field[string]{}
	}
	return inputs.Value(value)
}
