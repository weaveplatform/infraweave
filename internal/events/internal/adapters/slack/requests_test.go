package slack_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

// inbox keeps what the receiver hands on.
type inbox struct {
	app    string
	digest []string
	got    []chatting.Request
	answer string
	err    error
}

func (i *inbox) Receive(_ context.Context, app, digest string, r chatting.Request) (string, error) {
	i.app, i.digest, i.got = app, append(i.digest, digest), append(i.got, r)
	return i.answer, i.err
}

func requests(i *inbox, now time.Time) http.Handler {
	r := chi.NewRouter()
	r.Method(http.MethodPost, connecting.InboundPattern, slack.NewReceiver(slack.ReceiverDeps{
		Apps: &apps{}, Requests: i, Now: func() time.Time { return now },
		Hosts: slack.Hosts{connecting.Commercial: {Answers: "https://hooks.slack.com"}, connecting.GovSlack: {}},
	}))
	return r
}

func typed(text string, change ...string) string {
	form := url.Values{
		"command": {"/infraweave"}, "text": {text}, "team_id": {"T1"}, "team_domain": {"acme"}, "channel_id": {"C1"}, "channel_name": {"ops"},
		"user_id": {"U1"}, "user_name": {"grace"}, "trigger_id": {"1.2"}, "response_url": {"https://hooks.slack.com/commands/T1/2"},
	}
	for i := 0; i < len(change); i += 2 {
		form.Set(change[i], change[i+1])
	}
	return form.Encode()
}

func pressed(t *testing.T, kind, action string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"type": kind, "team": map[string]string{"id": "T1", "domain": "acme"}, "channel": map[string]string{"id": "C1", "name": "ops"},
		"user": map[string]string{"id": "U1", "username": "grace"}, "message": map[string]string{"ts": "9.1"},
		"response_url": "https://hooks.slack.com/actions/T1/2", "actions": []map[string]string{{"action_id": action, "value": "run"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return url.Values{"payload": {string(payload)}}.Encode()
}

func TestUnitCommandsAndButtonsAreHandedOn(t *testing.T) {
	now := time.Now()
	from := func(command string) accessapi.ChatRequest {
		return accessapi.ChatRequest{
			System: accessapi.Slack, Command: command, Channel: accessapi.ChatPlace{ID: "C1", Name: "ops"},
			Team: accessapi.ChatPlace{ID: "T1", Name: "acme"}, User: accessapi.ChatUser{ID: "U1", DisplayName: "grace"},
		}
	}
	button := func(verb chatting.Verb, action string) chatting.Request {
		return chatting.Request{Verb: verb, Subject: "run", Message: "9.1", Address: "/actions/T1/2", Chat: from(action)}
	}
	for what, c := range map[string]struct {
		body string
		want chatting.Request
	}{
		"command": {typed("trigger infra"), chatting.Request{Verb: chatting.Trigger, Subject: "infra", Address: "/commands/T1/2", Chat: from("/infraweave trigger infra")}},
		"help":    {typed("what?"), chatting.Request{Verb: chatting.Help, Chat: from("/infraweave")}},
		"confirm": {pressed(t, "block_actions", "run.confirm"), button(chatting.Confirm, "run.confirm")},
		"discard": {pressed(t, "block_actions", "run.discard"), button(chatting.Discard, "run.discard")},
		"show":    {pressed(t, "block_actions", "run.show_changes"), button(chatting.Show, "run.show_changes")},
		"hide":    {pressed(t, "block_actions", "run.hide_changes"), button(chatting.Hide, "run.hide_changes")},
	} {
		in := &inbox{answer: "<stack> & more"}
		h := requests(in, now)
		for range 2 {
			if w := send(t, h, "one", "signing-secret-of-one", slackapi.Form, c.body, now); w.Code != http.StatusOK || w.Body.String() != "&lt;stack&gt; &amp; more" {
				t.Errorf("%s: answered %d %s", what, w.Code, w.Body)
			}
		}
		if len(in.got) != 2 || !reflect.DeepEqual(in.got[0], c.want) || in.app != "one" || in.digest[0] != in.digest[1] {
			t.Errorf("%s: handed on %+v of %s, want %+v", what, in.got, in.app, c.want)
		}
	}
}

func TestUnitARequestThatIsNoneIsNotHandedOn(t *testing.T) {
	now := time.Now()
	for what, c := range map[string]struct {
		body, secret string
		code         int
	}{
		"signed by another app":  {typed("trigger infra"), "signing-secret-of-two", http.StatusUnauthorized},
		"answers elsewhere":      {typed("trigger infra", "response_url", "https://hooks.slack.com.example.com/x"), "signing-secret-of-one", http.StatusBadRequest},
		"answers nowhere":        {typed("trigger infra", "response_url", ""), "signing-secret-of-one", http.StatusBadRequest},
		"nobody":                 {typed("trigger infra", "user_id", ""), "signing-secret-of-one", http.StatusBadRequest},
		"no form":                {"%zz", "signing-secret-of-one", http.StatusBadRequest},
		"no payload":             {"payload=%7B", "signing-secret-of-one", http.StatusBadRequest},
		"another interaction":    {pressed(t, "view_submission", "run.confirm"), "signing-secret-of-one", http.StatusOK},
		"a button of no message": {pressed(t, "block_actions", "run.approve"), "signing-secret-of-one", http.StatusOK},
	} {
		in := &inbox{}
		if w := send(t, requests(in, now), "one", c.secret, slackapi.Form, c.body, now); w.Code != c.code || len(in.got) != 0 {
			t.Errorf("%s: answered %d and handed on %+v", what, w.Code, in.got)
		}
	}
	in := &inbox{err: errDown}
	if w := send(t, requests(in, now), "one", "signing-secret-of-one", slackapi.Form, typed("trigger infra"), now); w.Code != http.StatusServiceUnavailable {
		t.Errorf("a request that was not kept is answered %d", w.Code)
	}
}

func TestUnitSlackDescribesPeopleAndChannels(t *testing.T) {
	s, c := chat(t)
	s.User("U1", json.RawMessage(`{"id":"U1","deleted":false,"tz":"Europe/London","real_name":"Grace Hopper","is_admin":true,"is_restricted":false,
		"profile":{"display_name":"grace"},"enterprise_user":{"id":"W1","enterprise_id":"E1","enterprise_name":"Acme","is_admin":false,"teams":["T1"]}}`))
	s.Channel("C1", "ops")
	want := accessapi.ChatUser{
		ID: "U1", DisplayName: "grace", RealName: "Grace Hopper", TimeZone: "Europe/London", Deleted: new(false), Admin: new(true), Restricted: new(false),
		Enterprise: &accessapi.ChatEnterprise{ID: "W1", EnterpriseID: "E1", EnterpriseName: "Acme", Admin: new(false), Teams: []string{"T1"}},
		InTeam:     true,
	}
	if got, err := c.Person(t.Context(), accessapi.ChatRequest{User: accessapi.ChatUser{ID: "U1"}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("a person = %+v, %v", got, err)
	}
	_, err := c.Person(t.Context(), accessapi.ChatRequest{User: accessapi.ChatUser{ID: "U2"}})
	if r := refusal(t, err); r.Code != "user_not_found" {
		t.Errorf("nobody = %v", err)
	}
	if got, err := c.Channel(t.Context(), accessapi.ChatRequest{Channel: accessapi.ChatPlace{ID: "C1"}}); err != nil || got != (posting.Channel{ID: "C1", Name: "ops"}) {
		t.Errorf("a channel = %+v, %v", got, err)
	}
	if _, err := c.Channel(t.Context(), accessapi.ChatRequest{Channel: accessapi.ChatPlace{ID: "C2"}}); !errors.Is(err, chatting.ErrNoChannel) {
		t.Errorf("a private channel = %v", err)
	}
}

func TestUnitAPersonIsOfTheConnectedWorkspaceWhenSlackSaysSo(t *testing.T) {
	s, c := chat(t)
	for what, one := range map[string]struct {
		user string
		want bool
		team string
	}{
		"of the workspace":                        {`{"team_id":"T1"}`, true, "T1"},
		"of a Grid organization with it":          {`{"team_id":"T9","enterprise_user":{"teams":["T8","T1"]}}`, true, "T9"},
		"of a Grid organization without it":       {`{"team_id":"T9","enterprise_user":{"teams":["T9"]}}`, false, "T9"},
		"of another company in a shared channel":  {`{"team_id":"T9","is_stranger":false}`, false, "T9"},
		"in a profile that names the workspace":   {`{"profile":{"team":"T1"}}`, false, ""},
		"of whom Slack says nothing":              {`{"id":"U1"}`, false, ""},
		"of whom Slack says it with empty values": {`{"team_id":"","enterprise_user":{"teams":[""]}}`, false, ""},
	} {
		s.User("U1", json.RawMessage(one.user))
		if got, err := c.Person(t.Context(), accessapi.ChatRequest{User: accessapi.ChatUser{ID: "U1"}}); err != nil || got.InTeam != one.want || got.Team != one.team {
			t.Errorf("a person %s: %v of %q, %v", what, got.InTeam, got.Team, err)
		}
	}
	s, client := fake(t)
	unnamed := slack.NewChat(client, connection{})
	s.User("U1", json.RawMessage(`{"team_id":"","enterprise_user":{"teams":[""]}}`))
	if got, err := unnamed.Person(t.Context(), accessapi.ChatRequest{User: accessapi.ChatUser{ID: "U1"}}); err != nil || got.InTeam {
		t.Errorf("a connection that names no workspace: %v, %v", got.InTeam, err)
	}
}

func TestUnitAnAnswerGoesToThePersonOrTheChannel(t *testing.T) {
	s, c := chat(t)
	for _, a := range []chatting.Answer{{Text: "Subscribed to <infra>", Public: true}, {Text: "no"}} {
		if err := c.Answer(t.Context(), kernel.NewAccountID(), "/commands/T1/2", a); err != nil {
			t.Fatal(err)
		}
	}
	got := s.Answers()
	if len(got) != 2 || got[0].Path != "/commands/T1/2" {
		t.Fatalf("answers %+v", got)
	}
	same(t, string(got[0].Body), `{"response_type":"in_channel","replace_original":false,"text":"Subscribed to &lt;infra&gt;"}`)
	same(t, string(got[1].Body), `{"response_type":"ephemeral","replace_original":false,"text":"no"}`)
	s.Fail("answer", slackapi.Failure{Status: http.StatusNotFound})
	if err := c.Answer(t.Context(), kernel.NewAccountID(), "/commands/T1/2", chatting.Answer{Text: "no"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("an address that is gone = %v", err)
	}
}
