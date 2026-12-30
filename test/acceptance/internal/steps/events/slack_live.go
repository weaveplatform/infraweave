package events

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

// slackLive is the run's own Slack workspace, behind its relay. What Slack
// itself would send, a command, a button and the return of an admin who
// accepted the app, the scenario sends and signs as the app it made up.
type slackLive struct {
	w         *harness.World
	relay     *chatlive.Relay
	workspace chatlive.Workspace
	// scenario starts the paths of what this scenario is answered.
	scenario string
	// app is the account's own, whose secrets Slack never sees.
	app slackapi.App
	// before are the messages earlier scenarios of the run left.
	before   []string
	requests int
	kept     map[string]string
	channels channels
}

func registerSlackLive(sc *godog.ScenarioContext, w *harness.World) {
	s := &slackLive{w: w, scenario: rand.Text(), kept: map[string]string{}}
	s.channels = channels{w: w, read: s.read}
	s.channels.register(sc, "the live channel")
	harness.ProcessOnly(sc, `^the run's Slack workspace and two infraweave servers, A and B$`, s.start)
	harness.ProcessOnly(sc, `^token "(\w+)" connects the run's Slack workspace with an app of the account's own through ([AB])$`, s.connect)
	harness.ProcessOnly(sc, `^message (\d+) of the live channel "(\w+)" is kept as "(\w+)"$`, func(ctx context.Context, n int, channel, name string) error {
		m, err := s.message(ctx, n, channel)
		s.kept[name] = m.id
		return err
	})
	harness.ProcessOnly(sc, `^message (\d+) of the live channel "(\w+)" is still the message "(\w+)"$`, func(ctx context.Context, n int, channel, name string) error {
		m, err := s.message(ctx, n, channel)
		if err == nil && m.id != s.kept[name] {
			err = fmt.Errorf("%w: message %d is another than %s", harness.ErrStep, n, name)
		}
		return err
	})
	harness.ProcessOnly(sc, `^the run's member sends "/infraweave ([^"]*)" in the live channel through ([AB])$`, func(ctx context.Context, text, replica string) error {
		trigger, answers := s.next()
		return s.send(ctx, commandForm(text, s.workspace.ID, w.IDs["channel"], w.IDs["member"], trigger, answers), replica)
	})
	harness.ProcessOnly(sc, `^the run's member presses "([\w.]+)" on message (\d+) of the live channel "(\w+)" through ([AB])$`, s.press)
	harness.ProcessOnly(sc, `^the (person|channel) is told '([^']+)' through Slack as answer (\d+)$`, s.told)
}

func (s *slackLive) start(ctx context.Context) error {
	m := s.w.Suite.Deployment
	if m == nil || m.Chat == nil || m.Chat.Service != "slack" {
		return fmt.Errorf("%w: the run has no Slack workspace; infraweave-lab run --chat-service slack gives it one", harness.ErrStep)
	}
	s.relay = chatlive.New(m.Chat.RelayURL)
	var err error
	if s.workspace, err = s.relay.Workspace(ctx); err != nil {
		return err //nolint:wrapcheck // the relay names itself
	}
	left, err := s.relay.Messages(ctx)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	for _, one := range left {
		s.before = append(s.before, one.ID)
	}
	s.w.IDs["workspace"], s.w.IDs["channel"], s.w.IDs["member"] = s.workspace.ID, m.Chat.Channel, m.Chat.Member
	s.w.Settings["slack"] = map[string]any{"url": m.Chat.RelayURL, "answers_url": m.Chat.RelayURL}
	return s.w.TwoReplicas(ctx)
}

// connect enters an app made up for the scenario and comes back from Slack
// as the admin who accepted it does. The relay takes any code.
func (s *slackLive) connect(ctx context.Context, token, replica string) error {
	s.app = slackapi.App{ClientID: "client-" + rand.Text(), ClientSecret: "client-secret-" + rand.Text(), SigningSecret: "signing-secret-" + rand.Text()}
	_, err := s.w.Do(ctx, replica, token, http.MethodPost, "/api/v1/slack-app-config/set",
		api.SlackAppConfigInput{ClientId: s.app.ClientID, ClientSecret: s.app.ClientSecret, SigningSecret: s.app.SigningSecret})
	if err := expect(s.w, http.StatusOK, err); err != nil {
		return err
	}
	if err := (&slack{w: s.w}).manifest(ctx, token, replica, "app"); err != nil {
		return err
	}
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
	_, err = s.w.Do(ctx, replica, token, http.MethodGet, "/slack_oauth?"+url.Values{"code": {rand.Text()}, "state": {u.Query().Get("state")}}.Encode(), nil)
	return expect(s.w, http.StatusOK, err)
}

// read are the messages of this scenario. The run has one channel, whatever
// a scenario calls it.
func (s *slackLive) read(ctx context.Context, _ string) ([]posted, error) {
	all, err := s.relay.Messages(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	var out []posted
	for _, m := range all {
		if slices.Contains(s.before, m.ID) {
			continue
		}
		one := posted{id: m.ID, root: m.Thread, body: m.Body}
		if m.Edited {
			one.edits = 1
		}
		out = append(out, one)
	}
	return out, nil
}

func (s *slackLive) message(ctx context.Context, n int, channel string) (posted, error) {
	all, err := s.read(ctx, channel)
	if err != nil {
		return posted{}, err
	}
	if len(all) < n {
		return posted{}, fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(all))
	}
	return all[n-1], nil
}

// next is the trigger of the next command or button, and where it can be
// answered.
func (s *slackLive) next() (trigger, answers string) {
	s.requests++
	trigger = fmt.Sprintf("%s-%d", s.scenario, s.requests)
	return trigger, s.relay.AnswerURL(trigger)
}

func (s *slackLive) send(ctx context.Context, form url.Values, replica string) error {
	_, err := slackSends(ctx, s.w, "{app}", s.app.SigningSecret, slackapi.Form, []byte(form.Encode()), time.Now(), replica, http.StatusOK)
	return err
}

// press sends what Slack sends for a button of message n, with the data the
// button has in Slack.
func (s *slackLive) press(ctx context.Context, action string, n int, channel, replica string) error {
	m, err := s.message(ctx, n, channel)
	if err != nil {
		return err
	}
	value, ok := valueOf(m.body, action)
	if !ok {
		return fmt.Errorf("%w: no button %s in %s", harness.ErrStep, action, m.body)
	}
	trigger, answers := s.next()
	form, err := press{
		user: s.w.IDs["member"], team: s.workspace.ID, channel: s.w.IDs["channel"], message: m.id, action: action, value: value,
		trigger: trigger, answers: answers,
	}.form()
	if err != nil {
		return err
	}
	return s.send(ctx, form, replica)
}

func (s *slackLive) told(ctx context.Context, who, text string, n int) error {
	var mine []chatlive.Answer
	err := deps.Eventually(ctx, "an answer through Slack", func(ctx context.Context) (bool, error) {
		all, err := s.relay.Answers(ctx)
		mine = slices.DeleteFunc(all, func(a chatlive.Answer) bool { return !strings.HasPrefix(a.Path, chatlive.AnswerPrefix+s.scenario) })
		return len(mine) >= n, err //nolint:wrapcheck // as above
	})
	if err != nil {
		return err
	}
	return tells(mine[n-1].Body, who, text)
}
