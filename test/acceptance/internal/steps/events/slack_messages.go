package events

import (
	"context"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

func postedTo(all []slackapi.Message) []posted {
	out := make([]posted, len(all))
	for i, m := range all {
		out[i] = posted{id: m.Timestamp, root: m.Thread, edits: m.Edits, body: m.Body}
	}
	return out
}

func (s *slack) registerMessages(sc *godog.ScenarioContext) {
	s.channels = channels{w: s.w, read: func(_ context.Context, channel string) ([]posted, error) {
		return postedTo(s.fake.Messages(channel)), nil
	}}
	s.channels.register(sc, "the channel")
	harness.ProcessOnly(sc, `^Slack has the channel "(\w+)" named "([^"]+)"$`, func(id, name string) { s.fake.Channel(id, name) })
	harness.ProcessOnly(sc, `^every Slack delivery was skipped because "([^"]+)"$`, func(ctx context.Context, reason string) error {
		return skipped(ctx, s.w, "slack", reason)
	})
	harness.ProcessOnly(sc, `^the channel "(\w+)" is deleted in Slack$`, func(id string) { s.fake.RemoveChannel(id) })
	harness.ProcessOnly(sc, `^Slack answers the next "([\w.]+)" with the error "(\w+)"$`, func(method, code string) {
		s.fake.Fail(method, slackapi.Failure{Error: code})
	})
	harness.ProcessOnly(sc, `^Slack answers the next "([\w.]+)" with 429 and asks to wait (\d+) seconds?$`, func(method string, seconds int) {
		s.fake.Fail(method, slackapi.Failure{Status: 429, RetryAfter: seconds})
	})
}
