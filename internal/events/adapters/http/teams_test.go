package eventshttp_test

import (
	"context"
	"errors"
	"io"
	nethttp "net/http"
	"reflect"
	"testing"
	"time"

	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/joining"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// teamsService answers every call with err, and keeps what it was asked.
type teamsService struct {
	err    error
	config joining.Config
	teams  []joining.Team
	input  *joining.Input
}

func (s teamsService) Config(context.Context, kernel.AccountID) (joining.Config, error) {
	return s.config, s.err
}

func (s teamsService) SetApp(_ context.Context, _ kernel.Principal, in joining.Input) (joining.Config, error) {
	if s.input != nil {
		*s.input = in
	}
	return s.config, s.err
}

func (s teamsService) DeleteApp(context.Context, kernel.Principal) (joining.Config, error) {
	return s.config, s.err
}

func (s teamsService) Package(context.Context, kernel.AccountID) ([]byte, error) {
	return []byte("PK"), s.err
}

func (s teamsService) Teams(context.Context, kernel.AccountID) ([]joining.Team, error) {
	return s.teams, s.err
}

func (s teamsService) CreateCode(context.Context, kernel.Principal) (joining.Code, error) {
	return joining.Code{Text: "ABC", Expires: time.Unix(1_800_000_000, 0)}, s.err
}

func TestUnitTheTeamsOperationsAnswerWhatTheServiceSays(t *testing.T) {
	ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account})
	var input joining.Input
	s := eventshttp.New(eventshttp.Deps{Teams: teamsService{
		config: joining.Config{Tenant: "tenant", AppID: "app", Cloud: joining.GCC, Endpoint: "https://iw.example.com/webhooks/teams/1", CanUpdate: true, CanDelete: true},
		teams:  []joining.Team{{ID: "T1", Name: "One", Channels: []joining.Channel{{ID: "C1", Name: "General"}}}, {ID: "T2", Name: "Two"}},
		input:  &input,
	}})
	tenant, app, cloud, gcc := "tenant", "app", "GCC", api.TeamsCloud("GCC")
	want := api.TeamsAppConfig{TenantID: &tenant, AppID: &app, Cloud: &cloud, MessagingEndpoint: "https://iw.example.com/webhooks/teams/1", CanDelete: true, CanUpdate: true}
	if res, err := s.TeamsAppConfig(ctx, api.TeamsAppConfigRequestObject{}); err != nil || !reflect.DeepEqual(res.(api.TeamsAppConfig200JSONResponse).Body, want) {
		t.Errorf("TeamsAppConfig = %+v, %v", res, err)
	}
	for cloud, given := range map[string]*api.TeamsCloud{"": nil, "GCC": &gcc} {
		res, err := s.TeamsAppConfigSet(ctx, api.TeamsAppConfigSetRequestObject{Body: &api.TeamsAppConfigInput{TenantID: "t", AppID: "a", ClientSecret: "s", Cloud: given}})
		if err != nil || !reflect.DeepEqual(res.(api.TeamsAppConfigSet200JSONResponse).Body, want) || input != (joining.Input{Tenant: "t", AppID: "a", Secret: "s", Cloud: cloud}) {
			t.Errorf("TeamsAppConfigSet = %+v, %v with %+v", res, err, input)
		}
	}
	if res, err := s.TeamsAppConfigDelete(
		ctx,
		api.TeamsAppConfigDeleteRequestObject{},
	); err != nil ||
		!reflect.DeepEqual(res.(api.TeamsAppConfigDelete200JSONResponse).Body, want) {
		t.Errorf("TeamsAppConfigDelete = %+v, %v", res, err)
	}
	res, err := s.TeamsAppPackage(ctx, api.TeamsAppPackageRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	packed := res.(api.TeamsAppPackage200ApplicationzipResponse)
	if raw, err := io.ReadAll(packed.Body); err != nil || string(raw) != "PK" || packed.ContentLength != 2 {
		t.Errorf("the package is %q of %d bytes, %v", raw, packed.ContentLength, err)
	}
	teams := []api.TeamsTeam{
		{TeamID: "T1", TeamName: "One", Channels: []api.TeamsChannel{{Id: "C1", Name: "General"}}}, {TeamID: "T2", TeamName: "Two", Channels: []api.TeamsChannel{}},
	}
	if res, err := s.TeamsIntegration(ctx, api.TeamsIntegrationRequestObject{}); err != nil || !reflect.DeepEqual(res.(api.TeamsIntegration200JSONResponse).Body.Teams, teams) {
		t.Errorf("TeamsIntegration = %+v, %v", res, err)
	}
	if res, err := s.TeamsConnectCodeCreate(ctx, api.TeamsConnectCodeCreateRequestObject{}); err != nil ||
		res.(api.TeamsConnectCodeCreate200JSONResponse).Body != (api.TeamsConnectCode{Code: "ABC", Command: "@infraweave connect ABC", ExpiresAt: 1_800_000_000}) {
		t.Errorf("TeamsConnectCodeCreate = %+v, %v", res, err)
	}
	none := eventshttp.New(eventshttp.Deps{Teams: teamsService{}})
	if res, err := none.TeamsAppConfig(ctx, api.TeamsAppConfigRequestObject{}); err != nil || res.(api.TeamsAppConfig200JSONResponse).Body.AppID != nil {
		t.Errorf("without a bot the app ID is %+v, %v", res, err)
	}
	if _, err := none.TeamsIntegration(ctx, api.TeamsIntegrationRequestObject{}); status(err) != nethttp.StatusNotFound {
		t.Errorf("without a team: %v", err)
	}
}

func TestUnitTheTeamsOperationsRefuse(t *testing.T) {
	signedIn := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account})
	calls := map[string]func(context.Context, eventshttp.Server) error{
		"config": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.TeamsAppConfig(ctx, api.TeamsAppConfigRequestObject{})
			return err
		},
		"set": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.TeamsAppConfigSet(ctx, api.TeamsAppConfigSetRequestObject{Body: &api.TeamsAppConfigInput{}})
			return err
		},
		"delete": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.TeamsAppConfigDelete(ctx, api.TeamsAppConfigDeleteRequestObject{})
			return err
		},
		"package": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.TeamsAppPackage(ctx, api.TeamsAppPackageRequestObject{})
			return err
		},
		"integration": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.TeamsIntegration(ctx, api.TeamsIntegrationRequestObject{})
			return err
		},
		"code": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.TeamsConnectCodeCreate(ctx, api.TeamsConnectCodeCreateRequestObject{})
			return err
		},
	}
	for name, call := range calls {
		if err := call(t.Context(), eventshttp.New(eventshttp.Deps{Teams: teamsService{}})); status(err) != nethttp.StatusUnauthorized {
			t.Errorf("%s without a caller: %v", name, err)
		}
		if err := call(signedIn, eventshttp.New(eventshttp.Deps{Teams: teamsService{err: errDown}})); !errors.Is(err, errDown) {
			t.Errorf("%s without a database: %v", name, err)
		}
	}
	for _, tc := range []struct {
		call string
		err  error
		want int
	}{
		{"delete", joining.ErrNoApp, nethttp.StatusNotFound},
		{"package", joining.ErrNoApp, nethttp.StatusConflict},
		{"code", joining.ErrNoApp, nethttp.StatusConflict},
		{"code", joining.ErrOwnApp, nethttp.StatusConflict},
	} {
		if err := calls[tc.call](signedIn, eventshttp.New(eventshttp.Deps{Teams: teamsService{err: tc.err}})); status(err) != tc.want {
			t.Errorf("%s: %v", tc.call, err)
		}
	}
}
