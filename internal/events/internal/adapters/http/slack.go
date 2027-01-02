package http

import (
	"context"
	"errors"
	"html/template"
	"net/http"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apihealth"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
)

// Slack is what the Slack operations call; *connecting.Service is one.
type Slack interface {
	Gov() bool
	Config(ctx context.Context, account kernel.AccountID) (connecting.Config, error)
	Manifest(ctx context.Context, account kernel.AccountID) (string, error)
	SetApp(ctx context.Context, p kernel.Principal, in connecting.Input) (connecting.Config, error)
	DeleteApp(ctx context.Context, p kernel.Principal) (connecting.Config, error)
	Redirect(ctx context.Context, p kernel.Principal, e connecting.Environment) (string, error)
	Connect(ctx context.Context, p kernel.Principal, in connecting.Callback) (connecting.Workspace, error)
	Workspace(ctx context.Context, account kernel.AccountID) (connecting.Workspace, error)
}

func slackApp(c connecting.Config) api.SlackAppConfig {
	out := api.SlackAppConfig{CanUpdate: c.CanUpdate, CanDelete: c.CanDelete, IsGovSlackAvailable: c.Gov}
	if c.ClientID != "" {
		out.ClientId = &c.ClientID
	}
	return out
}

// SlackAppConfig answers the app the caller's account connects with.
func (s Server) SlackAppConfig(ctx context.Context, _ api.SlackAppConfigRequestObject) (api.SlackAppConfigResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.slack.Config(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	return api.SlackAppConfig200JSONResponse{Body: slackApp(c)}, nil
}

// SlackAppConfigSet enters the account's own app.
func (s Server) SlackAppConfigSet(ctx context.Context, req api.SlackAppConfigSetRequestObject) (api.SlackAppConfigSetResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.slack.SetApp(ctx, p, connecting.Input{
		ClientID: req.Body.ClientId, ClientSecret: req.Body.ClientSecret, SigningSecret: req.Body.SigningSecret,
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // names the refused fields, or the write
	}
	return api.SlackAppConfigSet200JSONResponse{Body: slackApp(c)}, nil
}

// SlackAppConfigDelete removes the account's own app.
func (s Server) SlackAppConfigDelete(ctx context.Context, _ api.SlackAppConfigDeleteRequestObject) (api.SlackAppConfigDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.slack.DeleteApp(ctx, p)
	if errors.Is(err, connecting.ErrNoApp) {
		return nil, problem.NotFound.Error("The account has no Slack app of its own.") //nolint:wrapcheck // a problem, answered as it is
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the write
	}
	return api.SlackAppConfigDelete200JSONResponse{Body: slackApp(c)}, nil
}

// SlackAppManifest answers what Slack makes the account's own app from.
func (s Server) SlackAppManifest(ctx context.Context, _ api.SlackAppManifestRequestObject) (api.SlackAppManifestResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	manifest, err := s.slack.Manifest(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the write
	}
	return api.SlackAppManifest200JSONResponse{Body: manifest}, nil
}

// IsGovSlackAvailable answers whether the installation has a GovSlack app.
func (s Server) IsGovSlackAvailable(context.Context, api.IsGovSlackAvailableRequestObject) (api.IsGovSlackAvailableResponseObject, error) {
	return api.IsGovSlackAvailable200JSONResponse{Body: s.slack.Gov()}, nil
}

// SlackIntegration answers the workspace the account is connected to.
func (s Server) SlackIntegration(ctx context.Context, _ api.SlackIntegrationRequestObject) (api.SlackIntegrationResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.slack.Workspace(ctx, p.AccountID)
	if errors.Is(err, connecting.ErrNotConnected) {
		return nil, problem.NotFound.Error("The account is connected to no Slack workspace.") //nolint:wrapcheck // a problem, answered as it is
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	kept, err := s.health.Of(ctx, p.AccountID, internalerror.SlackIntegration, p.AccountID.ULID)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the read
	}
	return api.SlackIntegration200JSONResponse{Body: api.SlackIntegration{
		Health: apihealth.View(kept[p.AccountID.ULID]),
		TeamID: w.TeamID, TeamName: w.TeamName, SlackEnvironment: api.SlackEnvironment(w.Environment),
	}}, nil
}

// SlackOauthRedirect starts connecting a workspace.
func (s Server) SlackOauthRedirect(ctx context.Context, req api.SlackOauthRedirectRequestObject) (api.SlackOauthRedirectResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	environment := connecting.Commercial
	if req.Body != nil && req.Body.SlackEnvironment != nil {
		environment = connecting.Environment(*req.Body.SlackEnvironment)
	}
	to, err := s.slack.Redirect(ctx, p, environment)
	if errors.Is(err, connecting.ErrNoApp) {
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.InvalidState.Error("Neither the account nor the installation has a Slack app to connect this kind of workspace with. " +
			"Make an app from the manifest and enter its credentials first.")
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the write
	}
	return api.SlackOauthRedirect200JSONResponse{Body: api.OAuthRedirect{Enabled: true, ProviderUrl: to}}, nil
}

var slackPage = template.Must(template.New("slack").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title></head>
<body>
<h1>{{.Title}}</h1>
<p id="message">{{.Message}}</p>
</body>
</html>
`))

// SlackCallback finishes connecting a workspace when Slack sends the browser
// back, and answers a page.
func (s Server) SlackCallback() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := kernel.PrincipalFrom(r.Context())
		if !ok {
			problem.Write(w, problem.Unauthenticated.New("The request carries no valid credential."))
			return
		}
		q := r.URL.Query()
		connected, err := s.slack.Connect(r.Context(), p, connecting.Callback{State: q.Get("state"), Code: q.Get("code"), Error: q.Get("error")})
		page := struct{ Title, Message string }{"Slack is connected", "The account is connected to the Slack workspace " + connected.TeamName + ". You can close this page."}
		code := http.StatusOK
		if err != nil {
			page.Title = "Slack is not connected"
			code, page.Message = s.slackRefusal(r.Context(), err)
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(code)
		_ = slackPage.Execute(w, page)
	})
}

// slackRefusal is why no workspace was connected, for the person who tried.
func (s Server) slackRefusal(ctx context.Context, err error) (int, string) {
	switch {
	case errors.Is(err, connecting.ErrState), errors.Is(err, connecting.ErrDeclined):
		return http.StatusBadRequest, "It failed: " + err.Error() + ". Start again from infraweave."
	case errors.Is(err, connecting.ErrNoTeam):
		return http.StatusBadRequest, "It failed: " + err.Error() + ". Install it to one workspace."
	case errors.Is(err, connecting.ErrTaken):
		return http.StatusConflict, "It failed: " + err.Error() + ". This account needs an app of its own to connect to it."
	case errors.Is(err, connecting.ErrNoApp):
		return http.StatusConflict, "It failed: " + err.Error() + ". Enter an app's credentials and start again."
	}
	if refused, ok := errors.AsType[*port.ChatError](err); ok {
		return http.StatusBadGateway, refused.Error() + "."
	}
	s.log.ErrorContext(ctx, "a Slack workspace was not connected", "error", err)
	return http.StatusServiceUnavailable, "Something went wrong here. Try again in a moment."
}
