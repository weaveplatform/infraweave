package http

import (
	"context"
	"errors"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/chat"
	managed "github.com/weaveplatform/infraweave/internal/access/internal/core/user"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
)

// chatGrantsList is the grant list's cursor name.
const chatGrantsList = "managed-user-group-integrations"

func grantError(err error) error {
	if errors.Is(err, chat.ErrTaken) {
		taken, _ := errors.AsType[*chat.Taken](err)
		return problem.AlreadyExists.Error(taken.Error()) //nolint:wrapcheck // a problem, answered as it is
	}
	return managedError(err, "managed user group integration")
}

func grantView(g chat.Grant, held []binding.Listed) api.ManagedUserGroupIntegration {
	out := api.ManagedUserGroupIntegration{
		AccessRules: rules(held), Id: g.ID.String(), IntegrationName: g.Name,
		IntegrationType: api.ManagedUserGroupIntegrationType(g.System),
	}
	if g.System == accessapi.MicrosoftTeams {
		out.TeamsChannelID = &g.Channel
	} else {
		out.SlackChannelID = &g.Channel
	}
	return out
}

func (s Server) viewGrant(ctx context.Context, g chat.Grant) (api.ManagedUserGroupIntegration, error) {
	held, err := s.bindings.Held(ctx, g.Account, binding.ActorChatChannel, g.ID)
	return grantView(g, held), err //nolint:wrapcheck // the store names the read
}

// ManagedUserGroupIntegrations lists the account's grants to chat channels,
// oldest first.
func (s Server) ManagedUserGroupIntegrations(ctx context.Context, req api.ManagedUserGroupIntegrationsRequestObject) (api.ManagedUserGroupIntegrationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	system := accessapi.ChatSystem(deref(req.Params.IntegrationType))
	gs, next, err := listPage(chatGrantsList, req.Params.Cursor, req.Params.Limit, parseULID,
		func(after kernel.ULID, n int) ([]chat.Grant, error) {
			return s.chat.Grants(ctx, p, system, after, n)
		}, func(g chat.Grant) string { return g.ID.String() })
	if err != nil {
		return nil, err
	}
	body := api.ManagedUserGroupIntegrationPage{Items: make([]api.ManagedUserGroupIntegration, 0, len(gs)), NextCursor: next}
	for _, g := range gs {
		v, err := s.viewGrant(ctx, g)
		if err != nil {
			return nil, err
		}
		body.Items = append(body.Items, v)
	}
	return api.ManagedUserGroupIntegrations200JSONResponse{Body: body}, nil
}

// ManagedUserGroupIntegration reads one grant, tagged with its version.
func (s Server) ManagedUserGroupIntegration(ctx context.Context, req api.ManagedUserGroupIntegrationRequestObject) (api.ManagedUserGroupIntegrationResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	g, err := s.chat.Grant(ctx, p, req.ManagedUserGroupIntegrationId)
	if err != nil {
		return nil, grantError(err)
	}
	v, err := s.viewGrant(ctx, g)
	if err != nil {
		return nil, err
	}
	return api.ManagedUserGroupIntegration200JSONResponse{
		Body: v, Headers: api.ManagedUserGroupIntegration200ResponseHeaders{ETag: new(strict.ETag(g.Version))},
	}, nil
}

// ManagedUserGroupIntegrationCreate creates a grant with its access rules,
// all or none.
func (s Server) ManagedUserGroupIntegrationCreate(
	ctx context.Context,
	req api.ManagedUserGroupIntegrationCreateRequestObject,
) (api.ManagedUserGroupIntegrationCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	bs, err := s.prepare(ctx, p, binding.ActorChatChannel, legacy{rules: ruleRequests(req.Body.AccessRules)})
	if err != nil {
		return nil, err
	}
	var g chat.Grant
	if err := s.atomic(ctx, func(ctx context.Context) error {
		if g, err = s.chat.Create(ctx, p, from(ctx).addr, accessapi.ChatSystem(req.Body.IntegrationType), chat.Input{
			Name: req.Body.IntegrationName, SlackChannel: req.Body.SlackChannelID, TeamsChannel: req.Body.TeamsChannelID,
		}); err != nil {
			return grantError(err)
		}
		return bindingError(s.bindings.ReplaceRules(ctx, p.AccountID, binding.ActorChatChannel, g.ID, bs.rules), "", "")
	}); err != nil {
		return nil, err //nolint:wrapcheck // each write in the transaction answers its own problem
	}
	v, err := s.viewGrant(ctx, g)
	if err != nil {
		return nil, err
	}
	return api.ManagedUserGroupIntegrationCreate201JSONResponse{Body: v}, nil
}

// ManagedUserGroupIntegrationUpdate writes a grant's name, channel and access
// rules, when its If-Match, if any, names the grant's version.
func (s Server) ManagedUserGroupIntegrationUpdate(
	ctx context.Context,
	req api.ManagedUserGroupIntegrationUpdateRequestObject,
) (api.ManagedUserGroupIntegrationUpdateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	g, err := s.updateGrant(ctx, p, req.ManagedUserGroupIntegrationId, strict.IfMatch(req.Params.IfMatch), *req.Body)
	if err != nil {
		return nil, err
	}
	v, err := s.viewGrant(ctx, g)
	if err != nil {
		return nil, err
	}
	return api.ManagedUserGroupIntegrationUpdate200JSONResponse{
		Body: v, Headers: api.ManagedUserGroupIntegrationUpdate200ResponseHeaders{ETag: new(strict.ETag(g.Version))},
	}, nil
}

// ManagedUserGroupIntegrationPatch changes the members its merge patch names
// and keeps the rest, writing the result as
// ManagedUserGroupIntegrationUpdate writes its body.
func (s Server) ManagedUserGroupIntegrationPatch(
	ctx context.Context,
	req api.ManagedUserGroupIntegrationPatchRequestObject,
) (api.ManagedUserGroupIntegrationPatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	read := func() (api.ManagedUserGroupIntegrationUpdateInputBody, int64, error) {
		var in api.ManagedUserGroupIntegrationUpdateInputBody
		g, err := s.chat.Grant(ctx, p, req.ManagedUserGroupIntegrationId)
		if err != nil {
			return in, 0, grantError(err)
		}
		v, err := s.viewGrant(ctx, g)
		in.AccessRules, in.IntegrationName = ruleInputs(v.AccessRules), v.IntegrationName
		in.SlackChannelID, in.TeamsChannelID = v.SlackChannelID, v.TeamsChannelID
		return in, g.Version, err
	}
	write := func(in api.ManagedUserGroupIntegrationUpdateInputBody, expect kernel.Expect) (chat.Grant, error) {
		return s.updateGrant(ctx, p, req.ManagedUserGroupIntegrationId, expect, in)
	}
	g, err := strict.Apply(strict.IfMatch(req.Params.IfMatch), patch, read, write)
	if err != nil {
		return nil, err //nolint:wrapcheck // read and write answer their problems
	}
	v, err := s.viewGrant(ctx, g)
	if err != nil {
		return nil, err
	}
	return api.ManagedUserGroupIntegrationPatch200JSONResponse{
		Body: v, Headers: api.ManagedUserGroupIntegrationPatch200ResponseHeaders{ETag: new(strict.ETag(g.Version))},
	}, nil
}

func (s Server) updateGrant(ctx context.Context, p kernel.Principal, id string, expect kernel.Expect, in api.ManagedUserGroupIntegrationUpdateInputBody) (chat.Grant, error) {
	cur, err := s.chat.Grant(ctx, p, id)
	if err != nil {
		return chat.Grant{}, grantError(err)
	}
	bs, err := s.prepare(ctx, p, binding.ActorChatChannel, legacy{rules: ruleRequests(in.AccessRules)})
	if err == nil {
		err = s.bindings.Releasable(ctx, p, binding.ActorChatChannel, cur.ID, "/accessRules", bs.rules)
	}
	if err != nil {
		return chat.Grant{}, err //nolint:wrapcheck // a refusal, answered as it is
	}
	var g chat.Grant
	err = s.atomic(ctx, func(ctx context.Context) error {
		if g, err = s.chat.Update(ctx, p, from(ctx).addr, id, expect, chat.Input{
			Name: in.IntegrationName, SlackChannel: in.SlackChannelID, TeamsChannel: in.TeamsChannelID,
		}); err != nil {
			return grantError(err)
		}
		return bindingError(s.bindings.ReplaceRules(ctx, p.AccountID, binding.ActorChatChannel, g.ID, bs.rules), "", "")
	})
	return g, err //nolint:wrapcheck // each write in the transaction answers its own problem
}

// ManagedUserGroupIntegrationDelete deletes a grant, when its If-Match, if
// any, names the grant's version, and answers it as it was.
func (s Server) ManagedUserGroupIntegrationDelete(
	ctx context.Context,
	req api.ManagedUserGroupIntegrationDeleteRequestObject,
) (api.ManagedUserGroupIntegrationDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	g, err := s.chat.Grant(ctx, p, req.ManagedUserGroupIntegrationId)
	if err != nil {
		return nil, grantError(err)
	}
	// The deletion takes the grant's bindings, which its answer names.
	v, err := s.viewGrant(ctx, g)
	if err != nil {
		return nil, err
	}
	if _, err := s.chat.Delete(ctx, p, from(ctx).addr, req.ManagedUserGroupIntegrationId, strict.IfMatch(req.Params.IfMatch)); err != nil {
		return nil, grantError(err)
	}
	return api.ManagedUserGroupIntegrationDelete200JSONResponse{Body: v}, nil
}

func chatIDs(slack, teams *string) managed.ChatIDs {
	return managed.ChatIDs{SlackMemberID: deref(slack), TeamsUserID: deref(teams)}
}
