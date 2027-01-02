package http

import (
	"bytes"
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apihealth"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
)

// Teams is what the Teams operations call; *joining.Service is one.
type Teams interface {
	Config(ctx context.Context, account kernel.AccountID) (joining.Config, error)
	SetApp(ctx context.Context, p kernel.Principal, in joining.Input) (joining.Config, error)
	DeleteApp(ctx context.Context, p kernel.Principal) (joining.Config, error)
	Package(ctx context.Context, account kernel.AccountID) ([]byte, error)
	Teams(ctx context.Context, account kernel.AccountID) ([]joining.Team, error)
	CreateCode(ctx context.Context, p kernel.Principal) (joining.Code, error)
}

func teamsApp(c joining.Config) api.TeamsAppConfig {
	out := api.TeamsAppConfig{CanUpdate: c.CanUpdate, CanDelete: c.CanDelete, MessagingEndpoint: c.Endpoint}
	if c.AppID != "" {
		cloud := string(c.Cloud)
		out.TenantID, out.AppID, out.Cloud = &c.Tenant, &c.AppID, &cloud
	}
	return out
}

// TeamsAppConfig answers the bot the caller's account connects with.
func (s Server) TeamsAppConfig(ctx context.Context, _ api.TeamsAppConfigRequestObject) (api.TeamsAppConfigResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.teams.Config(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	return api.TeamsAppConfig200JSONResponse{Body: teamsApp(c)}, nil
}

// TeamsAppConfigSet enters the account's own bot.
func (s Server) TeamsAppConfigSet(ctx context.Context, req api.TeamsAppConfigSetRequestObject) (api.TeamsAppConfigSetResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in := joining.Input{Tenant: req.Body.TenantID, AppID: req.Body.AppID, Secret: req.Body.ClientSecret}
	if req.Body.Cloud != nil {
		in.Cloud = string(*req.Body.Cloud)
	}
	c, err := s.teams.SetApp(ctx, p, in)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the refused fields, or the write
	}
	return api.TeamsAppConfigSet200JSONResponse{Body: teamsApp(c)}, nil
}

// TeamsAppConfigDelete removes the account's own bot.
func (s Server) TeamsAppConfigDelete(ctx context.Context, _ api.TeamsAppConfigDeleteRequestObject) (api.TeamsAppConfigDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.teams.DeleteApp(ctx, p)
	if errors.Is(err, joining.ErrNoApp) {
		return nil, problem.NotFound.Error("The account has no Teams bot of its own.") //nolint:wrapcheck // a problem, answered as it is
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the write
	}
	return api.TeamsAppConfigDelete200JSONResponse{Body: teamsApp(c)}, nil
}

// noBot is the answer to what needs a bot.
func noBot() error {
	//nolint:wrapcheck // a problem, answered as it is
	return problem.InvalidState.Error("Neither the account nor the installation has a Teams bot. Register one in Entra and enter its credentials first.")
}

// TeamsAppPackage answers the file that offers the bot in Teams.
func (s Server) TeamsAppPackage(ctx context.Context, _ api.TeamsAppPackageRequestObject) (api.TeamsAppPackageResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	packed, err := s.teams.Package(ctx, p.AccountID)
	if errors.Is(err, joining.ErrNoApp) {
		return nil, noBot()
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // names the step
	}
	return api.TeamsAppPackage200ApplicationzipResponse{Body: bytes.NewReader(packed), ContentLength: int64(len(packed))}, nil
}

// TeamsIntegration answers the teams the account is connected to.
func (s Server) TeamsIntegration(ctx context.Context, _ api.TeamsIntegrationRequestObject) (api.TeamsIntegrationResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	teams, err := s.teams.Teams(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	if len(teams) == 0 {
		return nil, problem.NotFound.Error("The account is connected to no team in Microsoft Teams.") //nolint:wrapcheck // a problem, answered as it is
	}
	kept, err := s.health.Of(ctx, p.AccountID, internalerror.TeamsIntegration, p.AccountID.ULID)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the read
	}
	out := api.TeamsIntegration{Health: apihealth.View(kept[p.AccountID.ULID]), Teams: make([]api.TeamsTeam, len(teams))}
	for i, t := range teams {
		out.Teams[i] = api.TeamsTeam{TeamID: t.ID, TeamName: t.Name, Channels: make([]api.TeamsChannel, len(t.Channels))}
		for n, c := range t.Channels {
			out.Teams[i].Channels[n] = api.TeamsChannel{Id: c.ID, Name: c.Name}
		}
	}
	return api.TeamsIntegration200JSONResponse{Body: out}, nil
}

// TeamsConnectCodeCreate makes a code that connects a team of the installation's bot.
func (s Server) TeamsConnectCodeCreate(ctx context.Context, _ api.TeamsConnectCodeCreateRequestObject) (api.TeamsConnectCodeCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	code, err := s.teams.CreateCode(ctx, p)
	switch {
	case errors.Is(err, joining.ErrNoApp):
		return nil, noBot()
	case errors.Is(err, joining.ErrOwnApp):
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.InvalidState.Error("The account has its own Teams bot, which connects each team it is added to without a code.")
	case err != nil:
		return nil, err //nolint:wrapcheck // the store names the write
	}
	return api.TeamsConnectCodeCreate200JSONResponse{Body: api.TeamsConnectCode{
		Code: code.Text, Command: code.Command(), ExpiresAt: int32(code.Expires.Unix()), //nolint:gosec // the contract's 32-bit seconds
	}}, nil
}
