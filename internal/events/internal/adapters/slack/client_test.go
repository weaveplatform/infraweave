package slack_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

var credentials = connecting.Credentials{ClientID: "client-one", ClientSecret: crypt.NewValue([]byte("client-secret-one"))}

func fake(t *testing.T) (*slackapi.Server, *slack.Client) {
	t.Helper()
	s, err := slackapi.New(t.Context(), slackapi.App{ClientID: "client-one", ClientSecret: "client-secret-one"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	// GovSlack is on another path of the fake that serves nothing, so a call
	// to the wrong environment fails.
	return s, slack.New(slack.Hosts{
		connecting.Commercial: {API: s.URL + "/", Answers: s.URL},
		connecting.GovSlack:   {API: s.URL + "/gov", Answers: s.URL + "/gov"},
	})
}

func refusal(t *testing.T, err error) *port.ChatError {
	t.Helper()
	out, ok := errors.AsType[*port.ChatError](err)
	if !ok {
		t.Fatalf("%v is no refusal of Slack's", err)
	}
	return out
}

func TestUnitAnAdminAcceptsTheAppInItsOwnEnvironment(t *testing.T) {
	c := slack.New(slack.Hosts{
		connecting.Commercial: {API: "https://slack.com"}, connecting.GovSlack: {API: "https://slack-gov.com"},
	})
	for environment, host := range map[connecting.Environment]string{connecting.Commercial: "slack.com", connecting.GovSlack: "slack-gov.com"} {
		u, err := url.Parse(c.AuthorizeURL(environment, "client-one", []string{"commands", "chat:write"}, "https://iw.example.com/slack_oauth", "a state&more"))
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if u.Scheme != "https" || u.Host != host || u.Path != "/oauth/v2/authorize" || q.Get("client_id") != "client-one" ||
			q.Get("scope") != "commands,chat:write" || q.Get("redirect_uri") != "https://iw.example.com/slack_oauth" || q.Get("state") != "a state&more" {
			t.Errorf("%s accepts the app at %s", environment, u)
		}
	}
}

func TestUnitACodeIsExchangedForTheWorkspacesToken(t *testing.T) {
	s, c := fake(t)
	s.Accept("code-one", slackapi.Team{ID: "T0ONE", Name: "One", Token: "bot-token-one"})
	got, err := c.Exchange(t.Context(), connecting.Commercial, credentials, "code-one", "https://iw.example.com/slack_oauth")
	if err != nil || got.TeamID != "T0ONE" || got.TeamName != "One" || string(got.Token.Reveal()) != "bot-token-one" {
		t.Fatalf("Exchange = %+v, %v", got, err)
	}
	_, err = c.Exchange(t.Context(), connecting.Commercial, credentials, "code-one", "")
	if e := refusal(t, err); e.Code != "invalid_code" || e.Later || e.Call != "oauth.v2.access" {
		t.Errorf("a used code: %+v", e)
	}
	s.Accept("code-org", slackapi.Team{Token: "bot-token-org"})
	if got, err = c.Exchange(t.Context(), connecting.Commercial, credentials, "code-org", ""); err != nil || got.TeamID != "" {
		t.Errorf("an installation to an organization: %+v, %v", got, err)
	}
	other := credentials
	other.ClientSecret = crypt.NewValue([]byte("wrong-secret"))
	_, err = c.Exchange(t.Context(), connecting.Commercial, other, "code", "")
	if e := refusal(t, err); e.Code != "bad_client_secret" || strings.Contains(err.Error(), "wrong-secret") {
		t.Errorf("a wrong secret: %v", err)
	}
	if _, err = c.Exchange(t.Context(), connecting.GovSlack, credentials, "code", ""); refusal(t, err).Code != "HTTP 404" {
		t.Errorf("another environment's host: %v", err)
	}
}

func TestUnitSlacksRefusalsAreKeptInItsWords(t *testing.T) {
	s, c := fake(t)
	exchange := func() *port.ChatError {
		_, err := c.Exchange(t.Context(), connecting.Commercial, credentials, "code", "")
		return refusal(t, err)
	}
	s.Fail("oauth.v2.access",
		slackapi.Failure{Error: "invalid_arguments", Details: []string{"[ERROR] missing field: code", "[WARN] charset"}},
		slackapi.Failure{Status: http.StatusTooManyRequests, RetryAfter: 7},
		slackapi.Failure{Status: http.StatusBadGateway},
		slackapi.Failure{Error: "ratelimited"},
		slackapi.Failure{Error: "internal_error"},
	)
	for _, want := range []port.ChatError{
		{Code: "invalid_arguments", Detail: "[ERROR] missing field: code; [WARN] charset"},
		{Code: "HTTP 429", Later: true, After: 7 * time.Second},
		{Code: "HTTP 502", Later: true},
		{Code: "ratelimited", Later: true},
		{Code: "internal_error", Later: true},
	} {
		want.System, want.Call = "Slack", "oauth.v2.access"
		if got := exchange(); *got != want {
			t.Errorf("Slack's answer is read as %+v, want %+v", *got, want)
		}
	}
}

func TestUnitAnswersThatAreNoneOfSlacks(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"no JSON":    func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"a redirect": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) },
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(handler)
			defer server.Close()
			c := slack.New(slack.Hosts{connecting.Commercial: {API: server.URL}})
			if _, err := c.Exchange(t.Context(), connecting.Commercial, credentials, "code", ""); err == nil {
				t.Error("the answer is taken for Slack's")
			}
		})
	}
	c := slack.New(slack.Hosts{connecting.Commercial: {API: "http://127.0.0.1:1"}})
	if _, err := c.Exchange(t.Context(), connecting.Commercial, credentials, "code", ""); err == nil || strings.Contains(err.Error(), "client-secret-one") {
		t.Errorf("without Slack: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Exchange(ctx, connecting.Commercial, credentials, "code", ""); !errors.Is(err, context.Canceled) {
		t.Errorf("a call that ended: %v", err)
	}
	if _, err := c.Exchange(t.Context(), connecting.GovSlack, credentials, "code", ""); !errors.Is(err, slack.ErrEnvironment) {
		t.Errorf("an environment without a host: %v", err)
	}
}
