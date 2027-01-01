package events

import (
	"context"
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
	"github.com/weaveplatform/infraweave/test/slackapi"
)

// request is the last command or button of a scenario. A second press of a
// button is another request, with another trigger.
type request struct {
	body     string
	at       time.Time
	triggers int
}

func (s *slack) registerActions(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^Slack knows "(\w+)" of the workspace "(\w+)" as "([^"]+)"$`, func(id, team, name string) error {
		user, err := json.Marshal(map[string]any{
			"id":                  id,
			"team_id":             team,
			"is_stranger":         false,
			"deleted":             false,
			"real_name":           name,
			"tz":                  "Europe/London",
			"is_admin":            false,
			"is_owner":            false,
			"is_primary_owner":    false,
			"is_restricted":       false,
			"is_ultra_restricted": false,
			"profile":             map[string]string{"display_name": name},
		})
		s.fake.User(id, user)
		return err //nolint:wrapcheck // a map of plain values encodes
	})
	harness.ProcessOnly(sc, `^"(\w+)" of the workspace "(\w+)" sends "/infraweave([^"]*)" in the channel "(\w+)" through ([AB])$`, s.command)
	harness.ProcessOnly(sc, `^"(\w+)" of the workspace "(\w+)" presses "([\w.]+)" on message (\d+) of the channel "(\w+)" through ([AB])$`,
		func(ctx context.Context, user, team, action string, n int, channel, replica string) error {
			return s.press(ctx, user, team, action, n, channel, replica, "")
		})
	harness.ProcessOnly(sc, `^"(\w+)" of the workspace "(\w+)" presses "([\w.]+)" for the run "([^"]+)" on message (\d+) of the channel "(\w+)" through ([AB])$`,
		func(ctx context.Context, user, team, action, run string, n int, channel, replica string) error {
			return s.press(ctx, user, team, action, n, channel, replica, s.w.Resolve(run))
		})
	harness.ProcessOnly(sc, `^Slack sends the same request again through ([AB])$`, func(ctx context.Context, replica string) error {
		return s.send(ctx, "default", "installation", slackapi.Form, []byte(s.asked.body), s.asked.at, replica, http.StatusOK)
	})
	harness.ProcessOnly(sc, `^the person is told at once:$`, func(lines *godog.Table) error {
		for _, row := range lines.Rows {
			if text := row.Cells[0].Value; !strings.Contains(s.answered, text) {
				return fmt.Errorf("%w: saying %q is false: %s", harness.ErrStep, text, s.answered)
			}
		}
		return nil
	})
	harness.ProcessOnly(sc, `^the answer lists the managed user "(\w+)", kept as "(\w+)"$`, func(username, name string) error {
		var page struct {
			Items []api.ManagedUser `json:"items"`
		}
		if err := json.Unmarshal(s.w.Last().Body, &page); err != nil {
			return fmt.Errorf("decode the managed users: %w", err)
		}
		i := slices.IndexFunc(page.Items, func(u api.ManagedUser) bool { return u.Username == username })
		if i < 0 {
			return fmt.Errorf("%w: answered %s", harness.ErrStep, s.w.Last().Body)
		}
		s.w.IDs[name] = page.Items[i].Id
		return nil
	})
	harness.ProcessOnly(sc, `^the (person|channel) is told '([^']+)' as answer (\d+)$`, s.told)
	harness.ProcessOnly(sc, `^every Slack request is done and (\d+) (?:was|were) answered$`, s.done)
	harness.ProcessOnly(
		sc,
		`^the accountAdmin account's audit trail holds "([a-z_.]+)" by "([^"]+)", shown as "([^"]+)"$`,
		func(ctx context.Context, action, who, name string) error {
			return deps.Eventually(ctx, action+" by "+who+" in the trail", func(ctx context.Context) (bool, error) {
				var met bool
				err := s.w.Row(
					ctx,
					`SELECT count(*) = 1 AND bool_and(actor_username = $2 AND body::jsonb->>'displayName' = $3) FROM audit_trail_entries WHERE action = $1`,
					[]any{action, who, name},
					&met,
				)
				return met, err
			})
		},
	)
	harness.ProcessOnly(sc, `^token "(\w+)" reads through ([AB]) that "([^"]+)" changed the run "(\w+)" to "([A-Z_]+)"$`, s.changedBy)
}

func (s *slack) ask(ctx context.Context, form url.Values, replica string) error {
	s.asked = request{body: form.Encode(), at: time.Now(), triggers: s.asked.triggers + 1}
	return s.send(ctx, "default", "installation", slackapi.Form, []byte(s.asked.body), s.asked.at, replica, http.StatusOK)
}

func (s *slack) trigger() string { return fmt.Sprintf("trigger-%d", s.asked.triggers) }

func (s *slack) command(ctx context.Context, user, team, text, channel, replica string) error {
	return s.ask(ctx, commandForm(strings.TrimSpace(s.w.Resolve(text)), team, channel, user, s.trigger(), s.fake.URL+"/commands/"+s.trigger()), replica)
}

// commandForm is what Slack sends for the command with text; answers is the
// address it can be answered at.
func commandForm(text, team, channel, user, trigger, answers string) url.Values {
	return url.Values{
		"command": {"/infraweave"}, "text": {text}, "team_id": {team}, "channel_id": {channel}, "channel_name": {"directmessage"},
		"user_id": {user}, "user_name": {"someone"}, "trigger_id": {trigger}, "response_url": {answers},
	}
}

// press sends what Slack sends for a button that message n of channel has,
// with the data of the button or, as someone who makes up requests could,
// with run.
func (s *slack) press(ctx context.Context, user, team, action string, n int, channel, replica, run string) error {
	all := s.fake.Messages(channel)
	if len(all) < n {
		return fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(postedTo(all)))
	}
	value, ok := valueOf(all[n-1].Body, action)
	if run != "" {
		value = run
	} else if !ok {
		return fmt.Errorf("%w: no button %s in %s", harness.ErrStep, action, all[n-1].Body)
	}
	form, err := press{
		user: user, team: team, channel: channel, message: all[n-1].Timestamp, action: action, value: value,
		trigger: s.trigger(), answers: s.fake.URL + "/actions/" + s.trigger(),
	}.form()
	if err != nil {
		return err
	}
	return s.ask(ctx, form, replica)
}

// press is what Slack says of a pressed button; answers is the address it
// can be answered at.
type press struct{ user, team, channel, message, action, value, trigger, answers string }

func (p press) form() (url.Values, error) {
	payload, err := json.Marshal(map[string]any{
		"type": "block_actions", "trigger_id": p.trigger, "team": map[string]string{"id": p.team}, "channel": map[string]string{"id": p.channel},
		"user": map[string]string{"id": p.user, "username": "someone"}, "message": map[string]string{"ts": p.message},
		"response_url": p.answers, "actions": []map[string]string{{"action_id": p.action, "value": p.value}},
	})
	if err != nil {
		return nil, fmt.Errorf("encode a press: %w", err)
	}
	return url.Values{"payload": {string(payload)}}, nil
}

// valueOf is the data of the button action in a message.
func valueOf(body json.RawMessage, action string) (string, bool) {
	var in any
	if json.Unmarshal(body, &in) != nil {
		return "", false
	}
	var find func(any) (string, bool)
	find = func(v any) (string, bool) {
		switch v := v.(type) {
		case []any:
			for _, one := range v {
				if value, ok := find(one); ok {
					return value, true
				}
			}
		case map[string]any:
			if value, ok := v["value"].(string); ok && v["action_id"] == action {
				return value, true
			}
			for _, one := range v {
				if value, ok := find(one); ok {
					return value, true
				}
			}
		}
		return "", false
	}
	return find(in)
}

func (s *slack) told(ctx context.Context, who, text string, n int) error {
	if err := deps.Eventually(ctx, "an answer in Slack", func(context.Context) (bool, error) { return len(s.fake.Answers()) >= n, nil }); err != nil {
		return fmt.Errorf("%w; answered %s", err, s.answers())
	}
	return tells(s.fake.Answers()[n-1].Body, who, text)
}

// tells checks that body tells text to the person alone or to the channel,
// and leaves the message that was pressed as it is.
func tells(body json.RawMessage, who, text string) error {
	kind := map[string]string{"person": "ephemeral", "channel": "in_channel"}[who]
	//nolint:tagliatelle // Slack's names
	var got struct {
		Type    string `json:"response_type"`
		Replace bool   `json:"replace_original"`
		Text    string `json:"text"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		return fmt.Errorf("decode an answer: %w", err)
	}
	if got.Type != kind || got.Replace || got.Text != text {
		return fmt.Errorf("%w: answered %s", harness.ErrStep, body)
	}
	return nil
}

func (s *slack) answers() string {
	var out strings.Builder
	for _, a := range s.fake.Answers() {
		fmt.Fprintf(&out, "\n%s: %s", a.Path, a.Body)
	}
	return out.String()
}

func (s *slack) done(ctx context.Context, want int) error {
	if err := deps.Eventually(ctx, "every Slack request to be done", func(ctx context.Context) (bool, error) {
		var done bool
		err := s.w.Row(ctx, `SELECT NOT EXISTS (SELECT FROM jobs WHERE kind = 'events.chat.act' AND state IN ('pending', 'running'))
			AND count(*) > 0 AND bool_and(done) FROM slack_requests`, nil, &done)
		return done, err
	}); err != nil {
		return fmt.Errorf("%w; answered %s", err, s.answers())
	}
	if got := len(s.fake.Answers()); got != want {
		return fmt.Errorf("%w: answered %s", harness.ErrStep, s.answers())
	}
	return nil
}

func (s *slack) changedBy(ctx context.Context, token, replica, who, run, state string) error {
	var last api.RunStateTransition
	err := deps.Eventually(ctx, "the run "+run+" to be "+state, func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/runs/"+s.w.IDs[run], nil)
		if err := expect(s.w, http.StatusOK, err); err != nil {
			return false, err
		}
		var got api.Run
		if err := json.Unmarshal(r.Body, &got); err != nil {
			return false, fmt.Errorf("decode a run: %w", err)
		}
		i := slices.IndexFunc(got.History, func(t api.RunStateTransition) bool { return string(t.State) == state })
		if i >= 0 {
			last = got.History[i]
		}
		return i >= 0, nil
	})
	if err != nil {
		return fmt.Errorf("%w; the change is %+v", err, last)
	}
	if last.Username == nil || *last.Username != who {
		return fmt.Errorf("%w: the change is %+v", harness.ErrStep, last)
	}
	return nil
}
