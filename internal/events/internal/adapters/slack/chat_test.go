package slack_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

type connection struct {
	team string
	err  error
}

func (c connection) Connection(context.Context, kernel.AccountID) (connecting.Connected, error) {
	return connecting.Connected{Workspace: connecting.Workspace{Environment: connecting.Commercial, TeamID: c.team}, Token: crypt.NewValue([]byte("bot-token"))}, c.err
}

func chat(t *testing.T) (*slackapi.Server, *slack.Chat) {
	t.Helper()
	s, c := fake(t)
	s.Channel("C1", "ops")
	return s, slack.NewChat(c, connection{team: "T1"})
}

func body(t *testing.T, s *slackapi.Server) string {
	t.Helper()
	all := s.Messages("C1")
	if len(all) == 0 {
		t.Fatal("nothing was posted")
	}
	last := all[len(all)-1]
	if last.Token != "bot-token" {
		t.Errorf("posted with the token %q", last.Token)
	}
	return string(last.Body)
}

// same compares JSON documents, so that a failure shows the layout.
func same(t *testing.T, got, want string) {
	t.Helper()
	var a, b any
	if err := errors.Join(json.Unmarshal([]byte(got), &a), json.Unmarshal([]byte(want), &b)); err != nil {
		t.Fatal(err)
	}
	x, _ := json.MarshalIndent(a, "", " ") //nolint:errchkjson // it was decoded from JSON
	y, _ := json.MarshalIndent(b, "", " ") //nolint:errchkjson // as above
	if string(x) != string(y) {
		t.Errorf("sent\n%s\nwant\n%s", x, y)
	}
}

func TestUnitARunsMessageIsLaidOut(t *testing.T) {
	s, c := chat(t)
	run := kernel.NewULID()
	to := posting.Destination{Channel: "C1"}
	m := runmessage.Message{
		Run:     run,
		Title:   "Tracked change triggered by <!channel>",
		Colour:  runmessage.Yellow,
		State:   "UNCONFIRMED",
		Decide:  true,
		Planned: runmessage.Shown,
		Commit: runmessage.Link{
			Text: "Fix <https://evil.example|this> & that",
			URL:  "https://iw.example.com/run/1",
		},
		Stack:     runmessage.Link{Text: "Net>work", URL: "https://iw.example.com/stack/n"},
		Delta:     "3 to add, 0 to change, 0 to destroy",
		Resources: runmessage.Resources{Summary: "Resources +3", Lines: []string{"+ a.b", "+ c[\"<@U1>```\"]"}, More: 1},
	}
	id, err := c.Post(t.Context(), to, posting.Content{Run: &m, Mentions: posting.Mentions{Users: []string{"U1"}, Groups: []string{"S1>"}}})
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	same(
		t,
		body(t, s),
		`{"channel":"C1","text":"<@U1> <!subteam^S1&gt;>","parse":"none","unfurl_links":false,"unfurl_media":false,"attachments":[{"color":"#ECB22E","fallback":"Tracked change triggered by &lt;!channel&gt;","blocks":[
		{"type":"section","text":{"type":"mrkdwn","verbatim":true,"text":"*Tracked change triggered by &lt;!channel&gt;*\n<https://iw.example.com/run/1|Fix &lt;https://evil.example|this&gt; &amp; that>"}},
		{"type":"section","fields":[
			{"type":"mrkdwn","verbatim":true,"text":"*Current state*\nUNCONFIRMED"},
			{"type":"mrkdwn","verbatim":true,"text":"*Delta*\n3 to add, 0 to change, 0 to destroy"},
			{"type":"mrkdwn","verbatim":true,"text":"*Stack*\n<https://iw.example.com/stack/n|Net&gt;work>"}]},
		{"type":"section","text":{"type":"mrkdwn","verbatim":true,"text":"*Resources +3*\n`+"```"+`\n+ a.b\n+ c[\"&lt;@U1&gt;'''\"]\n`+"```"+`\nand 1 more"}},
		{"type":"actions","elements":[
			{"type":"button","action_id":"run.confirm","style":"primary","value":"`+run.String()+`","text":{"type":"plain_text","text":"Confirm"}},
			{"type":"button","action_id":"run.discard","style":"danger","value":"`+run.String()+`","text":{"type":"plain_text","text":"Discard"}},
			{"type":"button","action_id":"run.hide_changes","value":"`+run.String()+`","text":{"type":"plain_text","text":"Hide planned changes"}}]}]}]}`,
	)

	m = runmessage.Message{Run: run, Title: "Module test", Colour: runmessage.Red, State: "FAILED", IsModule: true, Planned: runmessage.Hidden, Commit: m.Commit, Stack: m.Stack}
	if err := c.Edit(t.Context(), to, id, posting.Content{Run: &m}); err != nil {
		t.Fatal(err)
	}
	got := body(t, s)
	for _, want := range []string{`"text":""`, `"ts":"` + id + `"`, `"#E01E5A"`, `*Module*`, `Show planned changes`, `run.show_changes`} {
		if !strings.Contains(got, want) {
			t.Errorf("the edit %s misses %s", got, want)
		}
	}
	for _, not := range []string{"Confirm", "*Delta*", "Resources"} {
		if strings.Contains(got, not) {
			t.Errorf("the edit %s shows %s", got, not)
		}
	}
	m.Planned, m.Colour = runmessage.None, runmessage.Blue
	if err := c.Edit(t.Context(), to, id, posting.Content{Run: &m}); err != nil || strings.Contains(body(t, s), "actions") || !strings.Contains(body(t, s), "#36C5F0") {
		t.Errorf("%v: a message without a button is %s", err, body(t, s))
	}
}

func TestUnitALongListOfResourcesFitsAMessage(t *testing.T) {
	s, c := chat(t)
	m := runmessage.Message{Planned: runmessage.Shown, Resources: runmessage.Resources{Summary: "Resources +30", More: 5}}
	for range 30 {
		m.Resources.Lines = append(m.Resources.Lines, "+ "+strings.Repeat("&", 100))
	}
	if _, err := c.Post(t.Context(), posting.Destination{Channel: "C1"}, posting.Content{Run: &m}); err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Attachments []struct {
			Blocks []struct {
				Text struct {
					Text string `json:"text"`
				} `json:"text"`
			} `json:"blocks"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(body(t, s)), &sent); err != nil {
		t.Fatal(err)
	}
	text := sent.Attachments[0].Blocks[2].Text.Text
	if len(text) > 3000 || strings.Count(text, "\n+ ") != 5 || !strings.HasSuffix(text, "\nand 30 more") {
		t.Errorf("%d characters: %s", len(text), text)
	}
	m.Resources = runmessage.Resources{Summary: "Resources", Lines: []string{strings.Repeat("x", 4000)}}
	if _, err := c.Post(t.Context(), posting.Destination{Channel: "C1"}, posting.Content{Run: &m}); err != nil || !strings.Contains(body(t, s), "*Resources*\\nand 1 more") {
		t.Errorf("%v: %s", err, body(t, s))
	}
}

func TestUnitATextIsSentAsWrittenOrEscaped(t *testing.T) {
	s, c := chat(t)
	to := posting.Destination{Channel: "C1", Thread: "1.2"}
	if _, err := c.Post(t.Context(), to, posting.Content{Text: "<!here> look", Written: true}); err != nil {
		t.Fatal(err)
	}
	same(t, body(t, s), `{"channel":"C1","thread_ts":"1.2","text":"<!here> look"}`)
	if _, err := c.Post(t.Context(), to, posting.Content{Text: "failed: <!here>", Mentions: posting.Mentions{Users: []string{"U1"}}}); err != nil {
		t.Fatal(err)
	}
	same(t, body(t, s), `{"channel":"C1","thread_ts":"1.2","text":"<@U1> failed: &lt;!here&gt;","parse":"none","unfurl_links":false,"unfurl_media":false}`)
}

func TestUnitAnEscapedValueMakesNoMentionOrLink(t *testing.T) {
	_, c := chat(t)
	if got := c.Escape("<!channel> & <https://evil.example|link>"); got != "&lt;!channel&gt; &amp; &lt;https://evil.example|link&gt;" {
		t.Errorf("escaped to %q", got)
	}
}

func TestUnitSlacksRefusalOfAMessage(t *testing.T) {
	s, c := chat(t)
	gone := posting.Destination{Channel: "C404"}
	_, err := c.Post(t.Context(), gone, posting.Content{Text: "x"})
	if got := refusal(t, err); got.Code != "channel_not_found" || got.Call != "chat.postMessage" || got.Later {
		t.Errorf("a deleted channel: %+v", got)
	}
	if err := c.Edit(t.Context(), posting.Destination{Channel: "C1"}, "9.9", posting.Content{Text: "x"}); !errors.Is(err, posting.ErrDeleted) {
		t.Errorf("a deleted message: %v", err)
	}
	s.Fail("chat.update", slackapi.Failure{Error: "token_revoked"})
	if got := refusal(t, c.Edit(t.Context(), posting.Destination{Channel: "C1"}, "9.9", posting.Content{Text: "x"})); got.Code != "token_revoked" || got.Later {
		t.Errorf("a withdrawn token: %+v", got)
	}
	s.Fail("chat.postMessage", slackapi.Failure{Status: 429, RetryAfter: 7})
	_, err = c.Post(t.Context(), posting.Destination{Channel: "C1"}, posting.Content{Text: "x"})
	if got := refusal(t, err); !got.Later || got.After != 7*time.Second {
		t.Errorf("a limit: %+v", got)
	}
	_, client := fake(t)
	for want, from := range map[error]error{posting.ErrNotConnected: connecting.ErrNotConnected, context.Canceled: context.Canceled} {
		if _, err := slack.NewChat(client, connection{err: from}).Post(t.Context(), gone, posting.Content{}); !errors.Is(err, want) {
			t.Errorf("%v: %v", from, err)
		}
	}
}
