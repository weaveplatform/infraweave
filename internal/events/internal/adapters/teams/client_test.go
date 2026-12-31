package teams_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

const (
	general = "19:general@thread.tacv2"
	deploys = "19:deploys@thread.tacv2"
)

func bot() joining.App {
	return joining.App{ID: "default", Credentials: joining.Credentials{Tenant: tenant, AppID: botID, Secret: crypt.NewValue([]byte(secret))}}
}

func platform(s *teamsapi.Server) {
	name := "deploys"
	s.Team(teamsapi.Team{
		Tenant: tenant, ID: general, Name: "Platform", Bots: []string{botID},
		Channels: []teamsapi.Place{{ID: general}, {ID: deploys, Name: &name}},
	})
}

func logins(s *teamsapi.Server) int {
	return len(slices.DeleteFunc(s.Calls(), func(c string) bool { return c != teamsapi.Login }))
}

func TestUnitTheBotReadsATeamWithOneToken(t *testing.T) {
	s, at := microsoft(t), time.Now()
	platform(s)
	c := teams.New(hosts(s), func() time.Time { return at })
	name, err := c.TeamName(t.Context(), bot(), s.ServiceURL(), general)
	if err != nil || name != "Platform" {
		t.Errorf("the team is %q, %v", name, err)
	}
	channels, err := c.Channels(t.Context(), bot(), s.ServiceURL(), general)
	if want := []joining.Channel{{ID: general, Name: "General"}, {ID: deploys, Name: "deploys"}}; err != nil || !slices.Equal(channels, want) {
		t.Errorf("the channels are %v, %v", channels, err)
	}
	if n := logins(s); n != 1 {
		t.Errorf("two calls logged in %d times", n)
	}
	at = at.Add(time.Hour - 30*time.Second)
	if _, err := c.TeamName(t.Context(), bot(), s.ServiceURL(), general); err != nil || logins(s) != 2 {
		t.Errorf("a token about to end: %v after %d logins", err, logins(s))
	}
	other := bot()
	other.Secret = crypt.NewValue([]byte("another"))
	_, err = c.TeamName(t.Context(), other, s.ServiceURL(), general)
	refused, ok := errors.AsType[*port.ChatError](err)
	if !ok || refused.Code != "invalid_client" || !strings.Contains(refused.Detail, "AADSTS7000215") || refused.Later || strings.Contains(err.Error(), "another") {
		t.Errorf("a wrong secret: %v", err)
	}
}

func TestUnitATokenMicrosoftNoLongerTakesIsReplaced(t *testing.T) {
	s := microsoft(t)
	platform(s)
	c := teams.New(hosts(s), nil)
	if _, err := c.TeamName(t.Context(), bot(), s.ServiceURL(), general); err != nil {
		t.Fatal(err)
	}
	unauthorized := teamsapi.Failure{Status: http.StatusUnauthorized, Code: "BotNotRegistered", Message: "No registration found for this bot."}
	s.Fail(teamsapi.TeamRead, unauthorized)
	if _, err := c.TeamName(t.Context(), bot(), s.ServiceURL(), general); err != nil || logins(s) != 2 {
		t.Errorf("a token that was withdrawn: %v after %d logins", err, logins(s))
	}
	s.Fail(teamsapi.TeamRead, unauthorized, unauthorized, unauthorized)
	_, err := c.TeamName(t.Context(), bot(), s.ServiceURL(), general)
	if refused, ok := errors.AsType[*port.ChatError](err); !ok || refused.Code != "BotNotRegistered" || refused.Later || logins(s) != 3 {
		t.Errorf("a bot that is not registered: %v after %d logins", err, logins(s))
	}
}

func TestUnitWhichRefusalsOfMicrosoftMayPass(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for name, tc := range map[string]struct {
		failure teamsapi.Failure
		want    port.ChatError
	}{
		"429 with seconds": {
			teamsapi.Failure{Status: 429, RetryAfter: "7", Code: "Throttled", Message: "Too many requests."},
			port.ChatError{Code: "Throttled", Detail: "Too many requests.", Later: true, After: 7 * time.Second},
		},
		"429 with a date": {
			teamsapi.Failure{Status: 429, RetryAfter: now.Add(90 * time.Second).UTC().Format(http.TimeFormat), Code: "Throttled"},
			port.ChatError{Code: "Throttled", Later: true, After: 90 * time.Second},
		},
		"412":              {teamsapi.Failure{Status: 412, Code: "PreconditionFailed"}, port.ChatError{Code: "PreconditionFailed", Later: true}},
		"502 without JSON": {teamsapi.Failure{Status: 502, Body: "<html>"}, port.ChatError{Code: "HTTP 502", Later: true}},
		"503":              {teamsapi.Failure{Status: 503, Body: `{"message":"Down."}`}, port.ChatError{Code: "HTTP 503", Detail: "Down.", Later: true}},
		"504":              {teamsapi.Failure{Status: 504, Code: "GatewayTimeout"}, port.ChatError{Code: "GatewayTimeout", Later: true}},
		"500":              {teamsapi.Failure{Status: 500, Code: "ServiceError"}, port.ChatError{Code: "ServiceError"}},
		"403 of a bot that was removed": {
			teamsapi.Failure{Status: 403, Code: "BotNotInConversationRoster", Message: "The bot is not part of the conversation roster."},
			port.ChatError{Code: "BotNotInConversationRoster", Detail: "The bot is not part of the conversation roster."},
		},
		"404": {teamsapi.Failure{Status: 404, Code: "ConversationNotFound"}, port.ChatError{Code: "ConversationNotFound"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := microsoft(t)
			platform(s)
			s.Fail(teamsapi.Post, tc.failure)
			err := teams.New(hosts(s), func() time.Time { return now }).Say(t.Context(), bot(), s.ServiceURL(), deploys, "", "Hello")
			tc.want.System, tc.want.Call = "Microsoft", "a message"
			if got, ok := errors.AsType[*port.ChatError](err); !ok || *got != tc.want {
				t.Errorf("answered %+v, want %+v", err, tc.want)
			}
		})
	}
}

func TestUnitTheBotSpeaksInTheChannelOrAThread(t *testing.T) {
	s := microsoft(t)
	platform(s)
	c := teams.New(hosts(s), nil)
	if err := c.Say(t.Context(), bot(), s.ServiceURL(), deploys, "", "Hello <at>all</at>"); err != nil {
		t.Fatal(err)
	}
	root := s.Messages(deploys)[0].ID
	if err := c.Say(t.Context(), bot(), s.ServiceURL(), deploys, root, "Hello again"); err != nil {
		t.Fatal(err)
	}
	got := s.Messages(deploys)
	if len(got) != 2 || got[0].Root != "" || got[1].Root != root {
		t.Fatalf("the messages are %+v", got)
	}
	//nolint:tagliatelle // Microsoft's names
	var said struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		TextFormat string `json:"textFormat"`
	}
	if err := json.Unmarshal(got[0].Body, &said); err != nil || said.Type != "message" || said.Text != "Hello <at>all</at>" || said.TextFormat != "plain" {
		t.Errorf("the message is %s, %v", got[0].Body, err)
	}
}

func TestUnitTeamsShowsEveryLineOfAnAnswer(t *testing.T) {
	s := microsoft(t)
	platform(s)
	c := teams.New(hosts(s), nil)
	const lines = "subscribe <stack>: *show* its runs\nhelp & more"
	if err := c.Say(t.Context(), bot(), s.ServiceURL(), deploys, "", lines); err != nil {
		t.Fatal(err)
	}
	if got := s.Messages(deploys)[0].Shown(); got != lines {
		t.Errorf("Teams shows %q", got)
	}
}

func TestUnitAnAnswerThatIsNoneIsAnError(t *testing.T) {
	answer := "{"
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
	defer other.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{tenant}/oauth2/v2.0/token", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("tenant") == "moved" {
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte(answer))
	})
	mux.HandleFunc("GET /v3/teams/{team}", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("[]")) })
	s := httptest.NewServer(mux)
	defer s.Close()
	c := teams.New(teams.Hosts{Login: s.URL}, nil)
	app := bot()
	for _, answer = range []string{"{", `{"expires_in":3600}`} {
		if _, err := c.TeamName(t.Context(), app, s.URL, general); err == nil {
			t.Errorf("a login answered %s counts", answer)
		}
	}
	answer = `{"access_token":"x","expires_in":3600}`
	if _, err := c.TeamName(t.Context(), app, s.URL, general); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("a team that is a list: %v", err)
	}
	if _, err := c.TeamName(t.Context(), app, "http://127.0.0.1:1", general); err == nil {
		t.Error("an address nobody listens at answered")
	}
	if _, err := c.TeamName(t.Context(), app, ":", general); err == nil {
		t.Error("an address that is none answered")
	}
	app.Tenant = "moved"
	if _, err := c.TeamName(t.Context(), app, s.URL, general); err == nil || elsewhere != 0 {
		t.Errorf("a login that moved: %v, and %d requests to the new address", err, elsewhere)
	}
	if _, err := teams.New(teams.Hosts{Login: ":"}, nil).TeamName(t.Context(), app, s.URL, general); err == nil {
		t.Error("a login without an address answered")
	}
}
