package events

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

// The apps the fake knows, by the name a scenario uses.
var slackApps = map[string]slackapi.App{
	"installation": {ClientID: "installation-client", ClientSecret: "installation-client-secret", SigningSecret: "installation-signing-secret"},
	"first":        {ClientID: "first-client", ClientSecret: "first-client-secret", SigningSecret: "first-signing-secret"},
	"second":       {ClientID: "second-client", ClientSecret: "second-client-secret", SigningSecret: "second-signing-secret"},
}

// slack is the fake Slack of a scenario and what its admins have open there.
type slack struct {
	w      *harness.World
	fake   *slackapi.Server
	states map[string]string
	// asked is the last command or button, and answered what the last
	// request was answered with.
	asked    request
	answered string
	channels channels
}

func registerSlack(sc *godog.ScenarioContext, w *harness.World) {
	s := &slack{w: w, states: map[string]string{}}
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if s.fake != nil {
			_ = s.fake.Close()
		}
		return ctx, nil
	})
	s.registerMessages(sc)
	s.registerActions(sc)
	harness.ProcessOnly(sc, `^Slack and two infraweave servers, A and B, with (an|no) app of the installation's$`, s.start)
	harness.ProcessOnly(sc, `^token "(\w+)" enters the Slack app "(\w+)" through ([AB])$`, func(ctx context.Context, token, app, replica string) error {
		a := slackApps[app]
		_, err := w.Do(ctx, replica, token, http.MethodPost, "/api/v1/slack-app-config/set",
			api.SlackAppConfigInput{ClientId: a.ClientID, ClientSecret: a.ClientSecret, SigningSecret: a.SigningSecret})
		return expect(w, http.StatusOK, err)
	})
	harness.ProcessOnly(sc, `^token "(\w+)" makes a Slack app from its manifest through ([AB]), whose address is kept as "(\w+)"$`, s.manifest)
	harness.ProcessOnly(sc, `^token "(\w+)" goes to Slack to accept the app "(\w+)" through ([AB])$`, s.leave)
	harness.ProcessOnly(sc, `^token "(\w+)" comes back from Slack with what "(\w+)" was sent with and the workspace "(\w+)" through ([AB])$`, s.back)
	harness.ProcessOnly(sc, `^token "(\w+)" connects the Slack workspace "(\w+)" with the app "(\w+)" through ([AB])$`,
		func(ctx context.Context, token, team, app, replica string) error {
			if err := s.leave(ctx, token, app, replica); err != nil {
				return err
			}
			return expect(w, http.StatusOK, s.back(ctx, token, token, team, replica))
		})
	harness.ProcessOnly(sc, `^the page says "([^"]+)"$`, func(text string) error {
		if page := string(w.Last().Body); !strings.Contains(page, text) {
			return fmt.Errorf("%w: the page is %s", harness.ErrStep, page)
		}
		return nil
	})
	harness.ProcessOnly(sc,
		`^Slack tells the address "([^"]+)" that "(\w+)" (app_uninstalled|tokens_revoked), signed by the app "(\w+)" (now|\d+ minutes ago), through ([AB]), and is answered (\d+)$`,
		s.event)
}

func expect(w *harness.World, status int, err error) error {
	if err != nil && w.Last().Status == 0 {
		return err
	}
	if got := w.Last(); got.Status != status {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, got.Status, got.Body)
	}
	return nil
}

func (s *slack) start(ctx context.Context, installation string) (err error) {
	apps := make([]slackapi.App, 0, len(slackApps))
	for _, app := range slackApps {
		apps = append(apps, app)
	}
	if s.fake, err = slackapi.New(ctx, apps...); err != nil {
		return err
	}
	settings := map[string]any{"url": s.fake.URL, "answers_url": s.fake.URL}
	if installation == "an" {
		app := slackApps["installation"]
		settings["client_id"], settings["client_secret"], settings["signing_secret"] = app.ClientID, app.ClientSecret, app.SigningSecret
	}
	s.w.Settings["slack"] = settings
	return s.w.TwoReplicas(ctx)
}

// manifest keeps the ID in the manifest's addresses, after checking that
// they are all the same.
func (s *slack) manifest(ctx context.Context, token, replica, name string) error {
	r, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/slack-app-manifest", nil)
	if err := expect(s.w, http.StatusOK, err); err != nil {
		return err
	}
	var text string
	//nolint:tagliatelle // Slack's names
	var m struct {
		Features struct {
			Commands []struct {
				URL string `json:"url"`
			} `json:"slash_commands"`
		} `json:"features"`
		Settings struct {
			Events struct {
				URL string `json:"request_url"`
			} `json:"event_subscriptions"`
			Interactivity struct {
				URL string `json:"request_url"`
			} `json:"interactivity"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(r.Body, &text); err != nil {
		return fmt.Errorf("decode the manifest's answer: %w", err)
	}
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return fmt.Errorf("decode the manifest: %w", err)
	}
	address := s.w.Origin() + "/webhooks/slack/"
	id, ok := strings.CutPrefix(m.Settings.Events.URL, address)
	if !ok || id == "" || m.Settings.Interactivity.URL != m.Settings.Events.URL || len(m.Features.Commands) != 1 || m.Features.Commands[0].URL != m.Settings.Events.URL {
		return fmt.Errorf("%w: the manifest is %s", harness.ErrStep, text)
	}
	s.w.IDs[name] = id
	return nil
}

func (s *slack) leave(ctx context.Context, token, app, replica string) error {
	r, err := s.w.Do(ctx, replica, token, http.MethodPost, "/api/v1/slack-integration/oauth/redirect", nil)
	if err := expect(s.w, http.StatusOK, err); err != nil {
		return err
	}
	var to api.OAuthRedirect
	if err := json.Unmarshal(r.Body, &to); err != nil {
		return fmt.Errorf("decode Slack's address: %w", err)
	}
	u, err := url.Parse(to.ProviderUrl)
	if err != nil {
		return fmt.Errorf("parse Slack's address: %w", err)
	}
	if !strings.HasPrefix(to.ProviderUrl, s.fake.URL+"/oauth/v2/authorize?") || u.Query().Get("client_id") != slackApps[app].ClientID {
		return fmt.Errorf("%w: the app is accepted at %s", harness.ErrStep, to.ProviderUrl)
	}
	s.states[token] = u.Query().Get("state")
	return nil
}

func (s *slack) back(ctx context.Context, token, started, team, replica string) error {
	code := "code-" + started
	s.fake.Accept(code, slackapi.Team{ID: team, Name: "Team " + team, Token: "bot-token-of-" + team})
	_, err := s.w.Do(ctx, replica, token, http.MethodGet, "/slack_oauth?"+url.Values{"code": {code}, "state": {s.states[started]}}.Encode(), nil)
	if s.w.Last().Status != 0 {
		return nil
	}
	return err
}

func (s *slack) event(ctx context.Context, address, team, kind, app, age, replica string, want int) error {
	at := time.Now()
	var minutes int
	if _, err := fmt.Sscanf(age, "%d", &minutes); err == nil {
		at = at.Add(-time.Duration(minutes) * time.Minute)
	}
	body := fmt.Sprintf(`{"type":"event_callback","team_id":%q,"event_time":%d,"event":{"type":%q,"tokens":{"bot":["U0BOT"]}}}`, team, at.Unix(), kind)
	return s.send(ctx, address, app, slackapi.JSON, []byte(body), at, replica, want)
}

// send sends body to address as the app signs it and checks the answer.
func (s *slack) send(ctx context.Context, address, app, contentType string, body []byte, at time.Time, replica string, want int) error {
	answered, err := slackSends(ctx, s.w, address, slackApps[app].SigningSecret, contentType, body, at, replica, want)
	s.answered = answered
	return err
}

// slackSends sends body to address, signed with secret, and returns the
// answer, whose status it checks.
func slackSends(ctx context.Context, w *harness.World, address, secret, contentType string, body []byte, at time.Time, replica string, want int) (string, error) {
	r, err := slackapi.Signed(ctx, w.Base(replica)+"/webhooks/slack/"+w.Resolve(address), secret, contentType, body, at)
	if err != nil {
		return "", err //nolint:wrapcheck // it names the request
	}
	ctx, cancel := context.WithTimeout(ctx, deps.WaitLimit)
	defer cancel()
	res, err := http.DefaultClient.Do(r.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("send Slack's request: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err = io.ReadAll(res.Body)
	if err != nil {
		return "", fmt.Errorf("read the answer to Slack: %w", err)
	}
	if res.StatusCode != want {
		return "", fmt.Errorf("%w: Slack was answered %d %s", harness.ErrStep, res.StatusCode, body)
	}
	return string(body), nil
}
