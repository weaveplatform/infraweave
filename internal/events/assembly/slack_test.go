package assembly

import (
	"crypto/fips140"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
)

func TestUnitSlackSettingsRefuseHalfAnApp(t *testing.T) {
	if err := DefaultSlack().Validate(); err != nil {
		t.Errorf("no app at all: %v", err)
	}
	whole := DefaultSlack()
	whole.ClientID, whole.ClientSecret, whole.SigningSecret = "client", "client-secret", "signing-secret"
	whole.GovSlack.ClientID, whole.GovSlack.ClientSecret, whole.GovSlack.SigningSecret = "gov", "gov-client-secret", "gov-signing-secret"
	if err := whole.Validate(); err != nil {
		t.Errorf("both apps: %v", err)
	}
	if c := whole.credentials(); c == nil || c.ClientID != "client" || string(c.SigningSecret.Reveal()) != "signing-secret" {
		t.Errorf("the app's credentials are %+v", c)
	}
	if c := DefaultSlack().GovSlack.credentials(); c != nil {
		t.Errorf("an app nobody set has credentials %+v", c)
	}
	for name, tc := range map[string]struct {
		change func(*SlackSettings)
		want   string
	}{
		"no signing secret":  {func(s *SlackSettings) { s.SigningSecret = "" }, "slack.signing_secret must be set together"},
		"no GovSlack client": {func(s *SlackSettings) { s.GovSlack.ClientID = "" }, "slack.govslack.signing_secret must be set together"},
		"no address":         {func(s *SlackSettings) { s.URL = "" }, "slack.url must be an origin"},
		"a path":             {func(s *SlackSettings) { s.GovSlack.AnswersURL = "https://hooks.example.com/actions" }, "slack.govslack.answers_url must be an origin"},
		"another scheme":     {func(s *SlackSettings) { s.URL = "ftp://slack.example.com" }, "slack.url must be an origin"},
	} {
		s := whole
		tc.change(&s)
		if err := s.Validate(); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "client-secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitTheChatRoutesAreServed(t *testing.T) {
	for name, d := range map[string]*Domain{"no domain": nil, "a domain": {fromSlack: slack.NewReceiver(slack.ReceiverDeps{}), fromTeams: teams.NewReceiver(teams.ReceiverDeps{})}} {
		r := chi.NewRouter()
		d.Routes(r)
		for _, system := range []string{"slack", "teams"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/webhooks/"+system+"/default", nil))
			if w.Code != http.StatusServiceUnavailable {
				t.Errorf("%s without apps answers %s %d", name, system, w.Code)
			}
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/slack_oauth", nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s answers a browser without a session %d", name, w.Code)
		}
	}
}

// TestUnitAShortSigningSecretIsRefusedUnderFIPS has a secret that no request
// could be checked with.
func TestUnitAShortSigningSecretIsRefusedUnderFIPS(t *testing.T) {
	for _, prefix := range []string{"slack", "slack.govslack"} {
		s := DefaultSlack()
		app := &s.SlackApp
		if prefix != "slack" {
			app = &s.GovSlack
		}
		app.ClientID, app.ClientSecret, app.SigningSecret = "client", "client-secret", "thirteen-byte"
		err := s.Validate()
		if !fips140.Enforced() {
			if err != nil {
				t.Errorf("%s without FIPS: %v", prefix, err)
			}
			continue
		}
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), prefix+".signing_secret must hold at least 14 bytes") ||
			strings.Contains(err.Error(), "thirteen-byte") {
			t.Errorf("%s under FIPS: %v", prefix, err)
		}
	}
}
