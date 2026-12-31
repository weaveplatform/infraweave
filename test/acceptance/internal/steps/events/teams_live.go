package events

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

// teamsLive is the run's own Microsoft Teams team, behind its relay. Everything
// infraweave hears of the team comes from Microsoft, signed by it; the
// scenario only changes the team.
type teamsLive struct {
	w     *harness.World
	relay *chatlive.Relay
	// before are the messages earlier scenarios of the run left.
	before []string
	// made are the scenario's channels, by the name it gives them.
	made map[string]chatlive.Channel
}

func registerTeamsLive(sc *godog.ScenarioContext, w *harness.World) {
	s := &teamsLive{w: w, made: map[string]chatlive.Channel{}}
	// The run has one channel, whatever a scenario calls it.
	channels{w: w, read: func(ctx context.Context, _ string) ([]posted, error) { return since(ctx, s.relay, s.before) }}.register(sc, "the live Teams channel")
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		// The scenario's server ends, and the next one's is not there yet.
		if s.relay != nil {
			_ = s.relay.Attach(ctx, "")
		}
		return ctx, err
	})
	harness.ProcessOnly(sc, `^the run's Teams team and two infraweave servers, A and B$`, s.start)
	harness.ProcessOnly(sc, `^token "(\w+)" enters the run's Teams bot through ([AB]), which is then added to the team$`, s.connect)
	harness.ProcessOnly(sc, `^the run's bot is removed from the team$`, func(ctx context.Context) error {
		return s.relay.RemoveApp(ctx) //nolint:wrapcheck // the relay names itself
	})
	harness.ProcessOnly(sc, `^the channel "(\w+)" is made in the run's team$`, func(ctx context.Context, name string) (err error) {
		s.made[name], err = s.relay.CreateChannel(ctx, name)
		return err //nolint:wrapcheck // as above
	})
	harness.ProcessOnly(sc, `^the channel "(\w+)" is deleted from the run's team$`, func(ctx context.Context, name string) error {
		return s.relay.DeleteChannel(ctx, s.made[name].ID) //nolint:wrapcheck // as above
	})
	harness.ProcessOnly(sc, `^token "(\w+)" eventually has the run's team with the run's channel through ([AB])$`, func(ctx context.Context, token, replica string) error {
		return s.eventually(ctx, token, replica, "the run's channel", func(all []api.TeamsTeam) bool {
			return len(all) == 1 && has(all, chatlive.Channel{ID: w.IDs["channel"]})
		})
	})
	harness.ProcessOnly(
		sc,
		`^token "(\w+)" eventually has (the|no) channel "(\w+)" of the run's team through ([AB])$`,
		func(ctx context.Context, token, want, name, replica string) error {
			return s.eventually(ctx, token, replica, want+" channel "+name, func(all []api.TeamsTeam) bool { return len(all) == 1 && has(all, s.made[name]) == (want == "the") })
		},
	)
	harness.ProcessOnly(sc, `^token "(\w+)" eventually has no team through ([AB])$`, func(ctx context.Context, token, replica string) error {
		return s.eventually(ctx, token, replica, "no team", func(all []api.TeamsTeam) bool { return len(all) == 0 })
	})
}

// has is whether a team has c, with its name when c has one.
func has(all []api.TeamsTeam, c chatlive.Channel) bool {
	return slices.ContainsFunc(all, func(t api.TeamsTeam) bool {
		return slices.ContainsFunc(t.Channels, func(one api.TeamsChannel) bool { return one.Id == c.ID && (c.Name == "" || one.Name == c.Name) })
	})
}

func (s *teamsLive) start(ctx context.Context) error {
	m := s.w.Suite.Deployment
	if m == nil || m.Chat == nil || m.Chat.Service != "teams" {
		return fmt.Errorf("%w: the run has no Teams team; infraweave-lab run --chat-service teams gives it one", harness.ErrStep)
	}
	s.relay = chatlive.New(m.Chat.RelayURL)
	s.w.IDs["channel"] = m.Chat.Channel
	// The keys of what Teams sends are Microsoft's own. Only the bot's sign-in
	// goes through the relay, which holds its client secret.
	s.w.Settings["teams"] = object{"login_url": m.Chat.RelayURL}
	return s.w.TwoReplicas(ctx)
}

// connect has Microsoft tell infraweave of the team. The app may still be in
// it from the scenario before, and adding it then would tell nothing. The
// channel can be read only while the app is in the team.
func (s *teamsLive) connect(ctx context.Context, token, replica string) error {
	bot, err := s.relay.Bot(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the relay names itself
	}
	id, err := enterBot(ctx, s.w, token, replica, teamsapi.App{Tenant: bot.Tenant, ID: bot.App, Secret: bot.Secret})
	if err != nil {
		return err
	}
	if err := s.relay.RemoveApp(ctx); err != nil {
		return err //nolint:wrapcheck // as above
	}
	if err := s.relay.Attach(ctx, s.w.Base(replica)+teamsEndpoints+id); err != nil {
		return err //nolint:wrapcheck // as above
	}
	if err := s.relay.AddApp(ctx); err != nil {
		return err //nolint:wrapcheck // as above
	}
	s.before, err = before(ctx, s.relay)
	return err
}

func (s *teamsLive) eventually(ctx context.Context, token, replica, what string, met func([]api.TeamsTeam) bool) error {
	var last []api.TeamsTeam
	err := deps.Eventually(ctx, what, func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/teams-integration", nil)
		var in api.TeamsIntegration
		switch {
		case r.Status == http.StatusNotFound:
		case err != nil:
			return false, err
		default:
			if err := json.Unmarshal(r.Body, &in); err != nil {
				return false, fmt.Errorf("decode the teams: %w", err)
			}
		}
		last = in.Teams
		return met(last), nil
	})
	if err != nil {
		return fmt.Errorf("%w; the account has %+v", err, last)
	}
	return nil
}
