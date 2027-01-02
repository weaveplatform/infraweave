package eventshttp_test

import (
	"context"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// slackService answers every call with err, and keeps what it was asked.
type slackService struct {
	err         error
	config      connecting.Config
	input       *connecting.Input
	environment *connecting.Environment
	callback    *connecting.Callback
}

func (s slackService) Gov() bool { return s.config.Gov }

func (s slackService) Config(context.Context, kernel.AccountID) (connecting.Config, error) {
	return s.config, s.err
}

func (s slackService) Manifest(context.Context, kernel.AccountID) (string, error) {
	return `{"features":{}}`, s.err
}

func (s slackService) SetApp(_ context.Context, _ kernel.Principal, in connecting.Input) (connecting.Config, error) {
	if s.input != nil {
		*s.input = in
	}
	return s.config, s.err
}

func (s slackService) DeleteApp(context.Context, kernel.Principal) (connecting.Config, error) {
	return s.config, s.err
}

func (s slackService) Redirect(_ context.Context, _ kernel.Principal, e connecting.Environment) (string, error) {
	if s.environment != nil {
		*s.environment = e
	}
	return "https://slack.example.com/oauth", s.err
}

func (s slackService) Connect(_ context.Context, _ kernel.Principal, in connecting.Callback) (connecting.Workspace, error) {
	if s.callback != nil {
		*s.callback = in
	}
	return connecting.Workspace{TeamID: "T1", TeamName: "Team <One>"}, s.err
}

func (s slackService) Workspace(context.Context, kernel.AccountID) (connecting.Workspace, error) {
	return connecting.Workspace{TeamID: "T1", TeamName: "One", Environment: connecting.GovSlack}, s.err
}

func TestUnitTheSlackOperationsAnswerWhatTheServiceSays(t *testing.T) {
	ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account})
	var input connecting.Input
	var environment connecting.Environment
	s := eventshttp.New(eventshttp.Deps{Slack: slackService{
		config: connecting.Config{ClientID: "client", CanUpdate: true, CanDelete: true, Gov: true}, input: &input, environment: &environment,
	}})
	client := "client"
	app := api.SlackAppConfig{ClientId: &client, CanDelete: true, CanUpdate: true, IsGovSlackAvailable: true}
	same := func(got api.SlackAppConfig) bool {
		return got.ClientId != nil && *got.ClientId == *app.ClientId && got.CanDelete && got.CanUpdate && got.IsGovSlackAvailable
	}
	if res, err := s.SlackAppConfig(ctx, api.SlackAppConfigRequestObject{}); err != nil || !same(res.(api.SlackAppConfig200JSONResponse).Body) {
		t.Errorf("SlackAppConfig = %+v, %v", res, err)
	}
	if res, err := s.SlackAppConfigSet(ctx, api.SlackAppConfigSetRequestObject{Body: &api.SlackAppConfigInput{ClientId: "c", ClientSecret: "s", SigningSecret: "g"}}); err != nil ||
		!same(res.(api.SlackAppConfigSet200JSONResponse).Body) || input != (connecting.Input{ClientID: "c", ClientSecret: "s", SigningSecret: "g"}) {
		t.Errorf("SlackAppConfigSet = %+v, %v with %+v", res, err, input)
	}
	if res, err := s.SlackAppConfigDelete(ctx, api.SlackAppConfigDeleteRequestObject{}); err != nil || !same(res.(api.SlackAppConfigDelete200JSONResponse).Body) {
		t.Errorf("SlackAppConfigDelete = %+v, %v", res, err)
	}
	if res, err := s.SlackAppManifest(ctx, api.SlackAppManifestRequestObject{}); err != nil || res.(api.SlackAppManifest200JSONResponse).Body != `{"features":{}}` {
		t.Errorf("SlackAppManifest = %+v, %v", res, err)
	}
	if res, err := s.IsGovSlackAvailable(ctx, api.IsGovSlackAvailableRequestObject{}); err != nil || !res.(api.IsGovSlackAvailable200JSONResponse).Body {
		t.Errorf("IsGovSlackAvailable = %+v, %v", res, err)
	}
	if res, err := s.SlackIntegration(ctx, api.SlackIntegrationRequestObject{}); err != nil ||
		res.(api.SlackIntegration200JSONResponse).Body != (api.SlackIntegration{Health: api.IntegrationHealth{Status: api.IntegrationHealthStatusUNKNOWN}, TeamID: "T1", TeamName: "One", SlackEnvironment: api.SlackEnvironmentGOVSLACK}) {
		t.Errorf("SlackIntegration = %+v, %v", res, err)
	}
	gov := api.SlackEnvironmentGOVSLACK
	for want, body := range map[connecting.Environment]*api.SlackOauthRedirectRequest{
		connecting.Commercial: nil, connecting.GovSlack: {SlackEnvironment: &gov},
	} {
		res, err := s.SlackOauthRedirect(ctx, api.SlackOauthRedirectRequestObject{Body: body})
		if err != nil || res.(api.SlackOauthRedirect200JSONResponse).Body != (api.OAuthRedirect{Enabled: true, ProviderUrl: "https://slack.example.com/oauth"}) ||
			environment != want {
			t.Errorf("SlackOauthRedirect = %+v, %v for %s", res, err, environment)
		}
	}
	if _, err := s.SlackOauthRedirect(ctx, api.SlackOauthRedirectRequestObject{Body: &api.SlackOauthRedirectRequest{}}); err != nil || environment != connecting.Commercial {
		t.Errorf("an empty request connects %s, %v", environment, err)
	}
	none := eventshttp.New(eventshttp.Deps{Slack: slackService{}})
	if res, err := none.SlackAppConfig(ctx, api.SlackAppConfigRequestObject{}); err != nil || res.(api.SlackAppConfig200JSONResponse).Body.ClientId != nil {
		t.Errorf("without an app the client ID is %+v, %v", res, err)
	}
}

func TestUnitTheSlackOperationsRefuse(t *testing.T) {
	signedIn := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account})
	body := &api.SlackAppConfigInput{}
	calls := map[string]func(context.Context, eventshttp.Server) error{
		"config": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.SlackAppConfig(ctx, api.SlackAppConfigRequestObject{})
			return err
		},
		"set": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.SlackAppConfigSet(ctx, api.SlackAppConfigSetRequestObject{Body: body})
			return err
		},
		"delete": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.SlackAppConfigDelete(ctx, api.SlackAppConfigDeleteRequestObject{})
			return err
		},
		"manifest": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.SlackAppManifest(ctx, api.SlackAppManifestRequestObject{})
			return err
		},
		"integration": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.SlackIntegration(ctx, api.SlackIntegrationRequestObject{})
			return err
		},
		"redirect": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.SlackOauthRedirect(ctx, api.SlackOauthRedirectRequestObject{})
			return err
		},
	}
	for name, call := range calls {
		if err := call(t.Context(), eventshttp.New(eventshttp.Deps{Slack: slackService{}})); status(err) != nethttp.StatusUnauthorized {
			t.Errorf("%s without a caller: %v", name, err)
		}
		if err := call(signedIn, eventshttp.New(eventshttp.Deps{Slack: slackService{err: errDown}})); !errors.Is(err, errDown) {
			t.Errorf("%s without a database: %v", name, err)
		}
	}
	for _, tc := range []struct {
		call string
		err  error
		want int
	}{
		{"delete", connecting.ErrNoApp, nethttp.StatusNotFound},
		{"redirect", connecting.ErrNoApp, nethttp.StatusConflict},
		{"integration", connecting.ErrNotConnected, nethttp.StatusNotFound},
	} {
		if err := calls[tc.call](signedIn, eventshttp.New(eventshttp.Deps{Slack: slackService{err: tc.err}})); status(err) != tc.want {
			t.Errorf("%s: %v", tc.call, err)
		}
	}
}

func status(err error) int {
	if e, ok := errors.AsType[*problem.Error](err); ok {
		return e.Problem.Status
	}
	return 0
}

func TestUnitSlackSendsTheBrowserBackToAPage(t *testing.T) {
	refused := &port.ChatError{System: "Slack", Call: "oauth.v2.access", Code: "invalid_code"}
	for name, tc := range map[string]struct {
		err  error
		code int
		text string
	}{
		"connected":      {nil, nethttp.StatusOK, "Team &lt;One&gt;"},
		"expired":        {connecting.ErrState, nethttp.StatusBadRequest, "expired"},
		"declined":       {connecting.ErrDeclined, nethttp.StatusBadRequest, "not accepted"},
		"an org":         {connecting.ErrNoTeam, nethttp.StatusBadRequest, "one workspace"},
		"no app":         {connecting.ErrNoApp, nethttp.StatusConflict, "no Slack app"},
		"taken":          {connecting.ErrTaken, nethttp.StatusConflict, "an app of its own"},
		"Slack refuses":  {refused, nethttp.StatusBadGateway, "invalid_code"},
		"a lost request": {errDown, nethttp.StatusServiceUnavailable, "Try again"},
	} {
		t.Run(name, func(t *testing.T) {
			var got connecting.Callback
			h := eventshttp.New(eventshttp.Deps{Slack: slackService{err: tc.err, callback: &got}}).SlackCallback()
			r := httptest.NewRequestWithContext(
				kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account}),
				nethttp.MethodGet,
				"/slack_oauth?state=s&code=c&error=e",
				nil,
			)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.text) {
				t.Errorf("answered %d:\n%s", w.Code, w.Body)
			}
			if got != (connecting.Callback{State: "s", Code: "c", Error: "e"}) {
				t.Errorf("finished with %+v", got)
			}
			if strings.Contains(w.Body.String(), errDown.Error()) {
				t.Error("the page shows an internal error")
			}
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" ||
				!strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
				t.Errorf("answered with %v", w.Header())
			}
		})
	}
	w := httptest.NewRecorder()
	eventshttp.New(eventshttp.Deps{}).SlackCallback().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), nethttp.MethodGet, "/slack_oauth", nil))
	if w.Code != nethttp.StatusUnauthorized {
		t.Errorf("without a caller the page answers %d", w.Code)
	}
}
