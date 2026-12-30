package events

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

func (s *teams) registerMessages(sc *godog.ScenarioContext) {
	s.channels = channels{w: s.w, read: func(_ context.Context, channel string) ([]posted, error) {
		var out []posted
		for _, m := range s.fake.Messages(teamsID(channel)) {
			if !spoken(m) {
				out = append(out, posted{id: m.ID, root: m.Root, edits: m.Edits, body: m.Body})
			}
		}
		return out, nil
	}}
	s.channels.register(sc, "the Teams channel")
	harness.ProcessOnly(sc, `^token "(\w+)" connects the team "(\w+)" with the channels "([^"]+)" to the installation's bot$`, s.connect)
	harness.ProcessOnly(sc, `^Teams knows the person "([^"]+)"$`, func(name string) { s.person(teamsPerson, object{"name": name}) })
	harness.ProcessOnly(sc, `^the bot "(\w+)" is removed from the team "(\w+)" and Teams tells nobody$`, func(bot, team string) {
		t := s.teams[team]
		t.Bots = slices.DeleteFunc(t.Bots, func(id string) bool { return id == teamsBots[bot].ID })
		s.fake.Team(*t)
	})
	harness.ProcessOnly(sc, `^Teams answers the next (\w+) with (\d+) and the wait "(\d*)"$`, func(call string, status int, wait string) {
		s.fake.Fail(call, teamsapi.Failure{Status: status, RetryAfter: wait, Code: "TryAgain", Message: "Try again later."})
	})
	harness.ProcessOnly(sc, `^every Teams delivery was skipped because "([^"]+)"$`, func(ctx context.Context, reason string) error {
		return skipped(ctx, s.w, "teams", reason)
	})
}

// person makes id a member of the bot's tenant, whom changes describe.
func (s *teams) person(id string, changes object) {
	described := object{
		"id": "29:person", "aadObjectId": id, "name": "Ada", "userRole": "user", "tenantId": teamsBots["installation"].Tenant,
		"userPrincipalName": "ada", "email": "ada",
	}
	for name, value := range changes {
		described[name] = value
	}
	raw, _ := json.Marshal(described) //nolint:errchkjson // strings always encode
	s.fake.Member(id, raw)
}

// connect adds the installation's bot to a team of its tenant and connects the
// team to the account of token with a code.
func (s *teams) connect(ctx context.Context, token, team, names string) error {
	const bot, address = "installation", "default"
	s.team(bot, team, names)
	t := s.teams[team]
	t.Bots = append(t.Bots, teamsBots[bot].ID)
	s.fake.Team(*t)
	if err := s.send(ctx, address, "A", bot, teamsapi.Token{}, s.activity(bot, team, "conversationUpdate", object{"membersAdded": s.bot(bot)}), http.StatusOK); err != nil {
		return err
	}
	if err := s.code(ctx, token, "A"); err != nil {
		return err
	}
	if err := s.send(ctx, address, "B", bot, teamsapi.Token{}, s.said(bot, team, team, "connect "+s.w.IDs["code"]), http.StatusOK); err != nil {
		return err
	}
	channels := append(strings.Split(names, ", "), "General")
	slices.SortFunc(channels, func(a, b string) int { return cmp.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return s.are(ctx, token, team+": "+strings.Join(channels, ", "))
}
