package events

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

// teamsPeople are the Entra IDs of who acts in Teams, by the names scenarios
// give them.
var teamsPeople = map[string]string{
	"Grace": teamsPerson, "Ada": "77777777-7777-4777-8777-777777777777", "Eve": "88888888-8888-4888-8888-888888888888",
}

func (s *teams) registerActions(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^Teams knows "(\w+)" as (a member|a guest|somebody of another tenant)$`, func(name, as string) error {
		id, ok := teamsPeople[name]
		if !ok {
			return fmt.Errorf("%w: nobody is called %s", harness.ErrStep, name)
		}
		about := object{"id": "29:" + name, "name": name, "userPrincipalName": name}
		switch as {
		case "a guest":
			about["userRole"], about["userPrincipalName"] = "guest", name+"_other#EXT#"
		case "somebody of another tenant":
			about["tenantId"] = teamsBots["foreign"].Tenant
		}
		s.person(id, about)
		s.person("29:"+name, about)
		return nil
	})
	harness.ProcessOnly(
		sc,
		`^"(\w+)" says "@infraweave([^"]*)" in the Teams channel "(\w+)" through ([AB])$`,
		func(ctx context.Context, name, text, channel, replica string) error {
			return s.ask(ctx, name, s.said("installation", "Platform", channel, s.w.Resolve(text)), replica)
		},
	)
	harness.ProcessOnly(sc, `^"(\w+)" presses "([\w.]+)" on message (\d+) of the Teams channel "(\w+)" through ([AB])$`,
		func(ctx context.Context, name, verb string, n int, channel, replica string) error {
			return s.press(ctx, name, verb, n, channel, channel, nil, replica)
		})
	harness.ProcessOnly(sc, `^"(\w+)" presses "([\w.]+)" on a copy in "(\w+)" of message (\d+) of the Teams channel "(\w+)" through ([AB])$`,
		func(ctx context.Context, name, verb, channel string, n int, original, replica string) error {
			return s.press(ctx, name, verb, n, original, channel, nil, replica)
		})
	harness.ProcessOnly(sc, `^"(\w+)" presses "([\w.]+)" on message (\d+) of the Teams channel "(\w+)" with the (\w+) "([^"]+)" through ([AB])$`,
		func(ctx context.Context, name, verb string, n int, channel, member, value, replica string) error {
			return s.press(ctx, name, verb, n, channel, channel, object{member: s.w.Resolve(value)}, replica)
		})
	harness.ProcessOnly(sc, `^"(\w+)" presses "([\w.]+)" on the first card of message (\d+) of the Teams channel "(\w+)" through ([AB])$`,
		func(ctx context.Context, name, verb string, n int, channel, replica string) error {
			return s.press(ctx, name, verb, n, channel, channel, s.first, replica)
		})
	harness.ProcessOnly(sc, `^Teams does not support private messages for "(\w+)"$`, func(string) {
		s.fake.Fail(teamsapi.Private, teamsapi.Failure{Status: http.StatusBadRequest, Code: "BadArgument", Message: "Targeted messages are not supported."})
	})
	harness.ProcessOnly(sc, `^the team "(\w+)" has a channel "(\w+)" that Teams told nobody about$`, func(team, channel string) {
		t := s.teams[team]
		t.Channels = append(t.Channels, teamsapi.Place{ID: teamsID(channel), Name: &channel})
		s.fake.Team(*t)
	})
	harness.ProcessOnly(sc, `^Teams sends the same request again through ([AB])$`, func(ctx context.Context, replica string) error {
		return s.send(ctx, "default", replica, "installation", teamsapi.Token{}, s.asked, http.StatusOK)
	})
	harness.ProcessOnly(sc, `^the press is answered with a card that says:$`, func(lines *godog.Table) error {
		text := textOf(posted{body: []byte(s.answered)})
		for _, row := range append([]string{"application/vnd.microsoft.card.adaptive"}, cells(lines)...) {
			if !strings.Contains(text, s.w.Resolve(row)) {
				return fmt.Errorf("%w: the press is answered %s", harness.ErrStep, s.answered)
			}
		}
		return nil
	})
	harness.ProcessOnly(sc, `^the press is answered '([^']+)'$`, func(text string) error {
		var got struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		}
		if json.Unmarshal([]byte(s.answered), &got) != nil || got.Type != "application/vnd.microsoft.activity.message" || got.Value != text {
			return fmt.Errorf("%w: the press is answered %s", harness.ErrStep, s.answered)
		}
		return nil
	})
	harness.ProcessOnly(sc, `^in Teams the (person|channel) is told '([^']+)' as answer (\d+) in "(\w+)"$`, s.told)
	harness.ProcessOnly(sc, `^in Teams the person is told as answer (\d+) in "(\w+)":$`, func(ctx context.Context, n int, channel string, lines *godog.Table) error {
		got, err := s.answer(ctx, n, channel)
		if err != nil {
			return err
		}
		want, shown := cells(lines), strings.Split(got.Shown(), "\n")
		if got.Recipient == "" || len(shown) != len(want) {
			return fmt.Errorf("%w: answered %s", harness.ErrStep, got.Body)
		}
		for i, line := range want {
			if !strings.Contains(shown[i], line) {
				return fmt.Errorf("%w: line %d of the answer is %q", harness.ErrStep, i+1, shown[i])
			}
		}
		return nil
	})
	harness.ProcessOnly(sc, `^every Teams request is done and (\d+) (?:was|were) answered in "(\w+)"$`, func(ctx context.Context, want int, channel string) error {
		if err := deps.Eventually(ctx, "every Teams request to be done", func(ctx context.Context) (bool, error) {
			var done bool
			err := s.w.Row(ctx, `SELECT NOT EXISTS (SELECT FROM jobs WHERE kind = 'events.teams.act' AND state IN ('pending', 'running'))
				AND count(*) > 0 AND bool_and(done) FROM teams_requests`, nil, &done)
			return done, err
		}); err != nil {
			return err
		}
		if got := s.answers(channel); len(got) != want {
			return fmt.Errorf("%w: answered %+v", harness.ErrStep, got)
		}
		return nil
	})
}

func cells(lines *godog.Table) []string {
	out := make([]string, len(lines.Rows))
	for i, row := range lines.Rows {
		out[i] = row.Cells[0].Value
	}
	return out
}

func (s *teams) ask(ctx context.Context, name string, a object, replica string) error {
	a["from"] = object{"id": "29:" + name, "aadObjectId": teamsPeople[name], "name": name}
	s.asked = a
	return s.send(ctx, "default", replica, "installation", teamsapi.Token{}, a, http.StatusOK)
}

// press sends what Teams sends for a button that message n of original has,
// pressed in channel, with changes to the data of the button.
func (s *teams) press(ctx context.Context, name, verb string, n int, original, channel string, changes object, replica string) error {
	all, err := s.channels.read(ctx, original)
	if err != nil {
		return err
	}
	if len(all) < n {
		return fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(all))
	}
	// The verb goes with any button's data, as somebody could send it who writes
	// cards.
	data := object{}
	for _, action := range actionsOf(all[n-1].body) {
		for key, value := range action.Data {
			data[key] = value
		}
	}
	if len(data) == 0 {
		data = s.first
	}
	if len(data) == 0 {
		return fmt.Errorf("%w: no button in %s", harness.ErrStep, texts(all))
	}
	if s.first == nil {
		s.first = maps.Clone(data)
	}
	for key, value := range changes {
		data[key] = value
	}
	a := s.said("installation", "Platform", channel, "")
	delete(a, "text")
	delete(a, "entities")
	id := all[n-1].id
	if channel != original {
		id = "1700000000000"
	}
	a["type"], a["name"], a["replyToId"] = "invoke", "adaptiveCard/action", id
	a["value"] = object{"trigger": "manual", "action": object{"type": "Action.Execute", "verb": verb, "data": data}}
	return s.ask(ctx, name, a, replica)
}

type cardAction struct {
	Verb string            `json:"verb"`
	Data map[string]string `json:"data"`
}

func actionsOf(body json.RawMessage) (out []cardAction) {
	var m struct {
		Attachments []struct {
			Content struct {
				Actions []cardAction `json:"actions"`
			} `json:"content"`
		} `json:"attachments"`
	}
	_ = json.Unmarshal(body, &m) //nolint:errcheck // a message without buttons has none
	for _, a := range m.Attachments {
		out = append(out, a.Content.Actions...)
	}
	return out
}

// spoken reports whether the bot said m to somebody, which is plain text, or
// XML when it has several lines, and did not post it about a run or for a
// policy.
func spoken(m teamsapi.Message) bool {
	var in struct {
		Format string `json:"textFormat"` //nolint:tagliatelle // Microsoft's name
	}
	return json.Unmarshal(m.Body, &in) == nil && (in.Format == "plain" || in.Format == "xml")
}

func (s *teams) answers(channel string) (out []teamsapi.Message) {
	for _, m := range s.fake.Messages(teamsID(channel)) {
		if spoken(m) {
			out = append(out, m)
		}
	}
	return out
}

func (s *teams) answer(ctx context.Context, n int, channel string) (teamsapi.Message, error) {
	err := deps.Eventually(ctx, "an answer in Teams", func(context.Context) (bool, error) { return len(s.answers(channel)) >= n, nil })
	if err != nil {
		return teamsapi.Message{}, fmt.Errorf("%w; answered %+v", err, s.answers(channel))
	}
	return s.answers(channel)[n-1], nil
}

func (s *teams) told(ctx context.Context, who, text string, n int, channel string) error {
	got, err := s.answer(ctx, n, channel)
	if err != nil {
		return err
	}
	var said struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(got.Body, &said); err != nil {
		return fmt.Errorf("decode an answer: %w", err)
	}
	if (got.Recipient != "") != (who == "person") || got.Root == "" || said.Text != text {
		return fmt.Errorf("%w: answered %+v %s", harness.ErrStep, got, got.Body)
	}
	return nil
}
