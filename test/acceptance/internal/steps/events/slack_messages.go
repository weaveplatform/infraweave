package events

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

func (s *slack) registerMessages(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^Slack has the channel "(\w+)" named "([^"]+)"$`, func(id, name string) { s.fake.Channel(id, name) })
	harness.ProcessOnly(sc, `^every Slack delivery was skipped because "([^"]+)"$`, func(ctx context.Context, reason string) error {
		return deps.Eventually(ctx, "skipped Slack deliveries", func(ctx context.Context) (bool, error) {
			var met bool
			err := s.w.Row(ctx, `SELECT count(*) > 0 AND bool_and(state = 'skipped' AND reason = $1) FROM event_deliveries WHERE sink = 'slack'`, []any{reason}, &met)
			return met, err
		})
	})
	harness.ProcessOnly(sc, `^the channel "(\w+)" is deleted in Slack$`, func(id string) { s.fake.RemoveChannel(id) })
	harness.ProcessOnly(sc, `^Slack answers the next "([\w.]+)" with the error "(\w+)"$`, func(method, code string) {
		s.fake.Fail(method, slackapi.Failure{Error: code})
	})
	harness.ProcessOnly(sc, `^Slack answers the next "([\w.]+)" with 429 and asks to wait (\d+) seconds?$`, func(method string, seconds int) {
		s.fake.Fail(method, slackapi.Failure{Status: 429, RetryAfter: seconds})
	})
	harness.ProcessOnly(sc, `^the channel "(\w+)" eventually has (\d+) messages?$`, func(ctx context.Context, channel string, want int) error {
		return s.eventually(ctx, channel, "as many messages", func(all []slackapi.Message) bool { return len(all) == want })
	})
	harness.ProcessOnly(sc, `^the channel "(\w+)" has (\d+) messages?$`, func(channel string, want int) error {
		if got := s.fake.Messages(channel); len(got) != want {
			return fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(got))
		}
		return nil
	})
	harness.ProcessOnly(sc, `^message (\d+) of the channel "(\w+)" eventually says "([^"]+)"$`, func(ctx context.Context, n int, channel, text string) error {
		return s.eventually(ctx, channel, text, func(all []slackapi.Message) bool { return len(all) >= n && strings.Contains(textOf(all[n-1]), text) })
	})
	harness.ProcessOnly(sc, `^message (\d+) of the channel "(\w+)" eventually does not say "([^"]+)"$`, func(ctx context.Context, n int, channel, text string) error {
		return s.eventually(ctx, channel, "no more "+text, func(all []slackapi.Message) bool { return len(all) >= n && !strings.Contains(textOf(all[n-1]), text) })
	})
	harness.ProcessOnly(sc, `^message (\d+) of the channel "(\w+)" says:$`, func(n int, channel string, lines *godog.Table) error {
		return s.says(n, channel, lines, true)
	})
	harness.ProcessOnly(sc, `^message (\d+) of the channel "(\w+)" does not say:$`, func(n int, channel string, lines *godog.Table) error {
		return s.says(n, channel, lines, false)
	})
	harness.ProcessOnly(sc, `^message (\d+) of the channel "(\w+)" replies to message (\d+)$`, func(n int, channel string, first int) error {
		all := s.fake.Messages(channel)
		if len(all) < max(n, first) || all[n-1].Thread != all[first-1].Timestamp {
			return fmt.Errorf("%w: the channel has %+v", harness.ErrStep, all)
		}
		return nil
	})
}

func (s *slack) eventually(ctx context.Context, channel, what string, met func([]slackapi.Message) bool) error {
	err := deps.Eventually(ctx, what+" in the channel "+channel, func(context.Context) (bool, error) { return met(s.fake.Messages(channel)), nil })
	if err != nil {
		return fmt.Errorf("%w; it has %s", err, texts(s.fake.Messages(channel)))
	}
	return nil
}

func (s *slack) says(n int, channel string, lines *godog.Table, want bool) error {
	all := s.fake.Messages(channel)
	if len(all) < n {
		return fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(all))
	}
	text := textOf(all[n-1])
	for _, row := range lines.Rows {
		if line := s.w.Resolve(row.Cells[0].Value); strings.Contains(text, line) != want {
			return fmt.Errorf("%w: saying %q is %t: %s", harness.ErrStep, line, !want, text)
		}
	}
	return nil
}

func texts(all []slackapi.Message) string {
	out := make([]string, len(all))
	for i, m := range all {
		out[i] = fmt.Sprintf("%d (%d edits, reply to %q): %s", i+1, m.Edits, m.Thread, textOf(m))
	}
	return strings.Join(out, "\n")
}

// textOf is every string of what was sent, its colour and its buttons'
// names among them, a line each.
func textOf(m slackapi.Message) string {
	var body any
	if json.Unmarshal(m.Body, &body) != nil {
		return string(m.Body)
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, one := range v {
				walk(one)
			}
		case map[string]any:
			for _, one := range v {
				walk(one)
			}
		}
	}
	walk(body)
	slices.Sort(out)
	return strings.Join(out, "\n")
}
