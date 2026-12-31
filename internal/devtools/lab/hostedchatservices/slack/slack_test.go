package slack_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices/slack"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

const realToken = "xoxb-the-real-token"

// workspace is a fake Slack whose app is installed, in its channel and able to
// do all the test's manifest asks for, and a host that reaches it.
type workspace struct {
	fake    *slackapi.Server
	service slack.Service
	bot     slackapi.Bot
	env     map[string]string
	waits   []time.Duration
	secrets []string
}

func newWorkspace(t *testing.T) *workspace {
	t.Helper()
	fake, err := slackapi.New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fake.Close() })
	w := &workspace{
		fake: fake, service: slack.Service{Origin: fake.URL},
		bot: slackapi.Bot{Token: realToken, Team: "T0TEST", TeamName: "Test workspace", User: "U0BOT", ID: "B0BOT", Scopes: chatlive.SlackScopes()},
		env: map[string]string{"LAB_SLACK_BOT_TOKEN": realToken, "LAB_SLACK_CHANNEL_ID": "C0LIVE", "LAB_SLACK_MEMBER_ID": "U0ADA"},
	}
	fake.Channel("C0LIVE", "live")
	fake.User("U0ADA", []byte(`{"id":"U0ADA","team_id":"T0TEST","name":"ada","real_name":"Ada Example","profile":{"display_name":"countess"}}`))
	return w
}

func (w *workspace) host() hostedchatservices.Host {
	return hostedchatservices.Host{
		Getenv: func(k string) string { return w.env[k] },
		Client: http.DefaultClient,
		Now:    time.Now,
		Wait: func(ctx context.Context, d time.Duration) error {
			w.waits = append(w.waits, d)
			return ctx.Err()
		},
		Secret: func(value string) { w.secrets = append(w.secrets, value) },
	}
}

func (w *workspace) check(t *testing.T) (hostedchatservices.Target, error) {
	t.Helper()
	w.fake.Install(w.bot)
	return w.service.Check(t.Context(), w.host())
}

func TestUnitAMissingSlackPrerequisiteFails(t *testing.T) {
	for name, c := range map[string]struct {
		change func(w *workspace)
		want   []string
	}{
		"no token":           {func(w *workspace) { w.env["LAB_SLACK_BOT_TOKEN"] = "" }, []string{"CHAT_SLACK_BOT_TOKEN", "is not set"}},
		"no channel":         {func(w *workspace) { w.env["LAB_SLACK_CHANNEL_ID"] = " " }, []string{"CHAT_SLACK_CHANNEL_ID", "is not set"}},
		"no member":          {func(w *workspace) { delete(w.env, "LAB_SLACK_MEMBER_ID") }, []string{"CHAT_SLACK_MEMBER_ID", "is not set"}},
		"a refused token":    {func(w *workspace) { w.bot.Token = "xoxb-another" }, []string{"CHAT_SLACK_BOT_TOKEN", "Slack answered invalid_auth to auth.test"}},
		"a missing scope":    {func(w *workspace) { w.bot.Scopes = without(w.bot.Scopes, "channels:history") }, []string{"CHAT_SLACK_BOT_TOKEN", "channels:history"}},
		"an unknown member":  {func(w *workspace) { w.env["LAB_SLACK_MEMBER_ID"] = "U0NOBODY" }, []string{"CHAT_SLACK_MEMBER_ID", "Slack answered user_not_found to users.info"}},
		"a member elsewhere": {func(w *workspace) { w.fake.User("U0ADA", []byte(`{"id":"U0ADA","team_id":"T0OTHER"}`)) }, []string{"CHAT_SLACK_MEMBER_ID", "another workspace"}},
		"a bot as a member":  {func(w *workspace) { w.fake.User("U0ADA", []byte(`{"id":"U0ADA","team_id":"T0TEST","is_bot":true}`)) }, []string{"CHAT_SLACK_MEMBER_ID", "a bot"}},
		"a member who left":  {func(w *workspace) { w.fake.User("U0ADA", []byte(`{"id":"U0ADA","team_id":"T0TEST","deleted":true}`)) }, []string{"CHAT_SLACK_MEMBER_ID", "deactivated"}},
		"an unknown channel": {func(w *workspace) { w.fake.RemoveChannel("C0LIVE") }, []string{"CHAT_SLACK_CHANNEL_ID", "Slack answered channel_not_found to conversations.info"}},
		"a bot outside":      {func(w *workspace) { w.fake.Leave("C0LIVE") }, []string{"CHAT_SLACK_CHANNEL_ID", "invite"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorkspace(t)
			c.change(w)
			err := hostedchatservices.Admit(w.service, w.host())
			if err == nil {
				_, err = w.check(t)
			}
			if !errors.Is(err, hostedchatservices.ErrPrerequisite) {
				t.Fatalf("admitted with %v", err)
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q does not say %q", err, want)
				}
			}
			for _, private := range []string{realToken, "T0TEST", "T0OTHER", "C0LIVE", "U0ADA"} {
				if strings.Contains(err.Error(), private) {
					t.Errorf("the refusal %q holds %s", err, private)
				}
			}
		})
	}
}

func without(all []string, one string) []string {
	return strings.Fields(strings.ReplaceAll(strings.Join(all, " "), one, ""))
}

func TestUnitAReadyWorkspaceIsAdmitted(t *testing.T) {
	w := newWorkspace(t)
	if err := hostedchatservices.Admit(w.service, w.host()); err != nil {
		t.Fatal(err)
	}
	got, err := w.check(t)
	if err != nil || got.Channel != "C0LIVE" || got.Member != "U0ADA" || got.Workspace != (chatlive.Workspace{ID: "T0TEST", Name: "Test workspace"}) {
		t.Fatalf("Check = %+v, %v", got, err)
	}
	text := ""
	for _, i := range append(got.Identifiers, got.Names...) {
		text += i.Value + "\n"
	}
	for _, want := range []string{"T0TEST", "U0BOT", "B0BOT", "C0LIVE", "U0ADA", "Test workspace", "countess", "Ada Example"} {
		if !strings.Contains(text, want+"\n") {
			t.Errorf("%s is not kept out of what the run publishes: %q", want, text)
		}
	}
}

// serve starts the relay of w's service.
func (w *workspace) serve(t *testing.T) *httptest.Server {
	t.Helper()
	target, err := w.check(t)
	if err != nil {
		t.Fatal(err)
	}
	session, err := w.service.Open(t.Context(), w.host(), target)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(session.Relay)
	t.Cleanup(s.Close)
	return s
}

func ask(t *testing.T, address, contentType, body string, authorize func(*http.Request)) (int, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, address, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", contentType)
	if authorize != nil {
		authorize(r)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

func bearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

// connect exchanges a code as infraweave does and returns the token it gets.
func connect(t *testing.T, relay string) (string, string) {
	t.Helper()
	status, body := ask(t, relay+"/api/oauth.v2.access", slackapi.Form, url.Values{"code": {"c"}}.Encode(), func(r *http.Request) { r.SetBasicAuth("client", "secret") })
	_, rest, ok := strings.Cut(body, `"access_token":"`)
	token, _, _ := strings.Cut(rest, `"`)
	if status != http.StatusOK || !ok || token == "" {
		t.Fatalf("the exchange answered %d %s", status, body)
	}
	return token, body
}

func TestUnitTheSlackRelayKeepsTheRealToken(t *testing.T) {
	w := newWorkspace(t)
	relay := w.serve(t).URL
	token, exchanged := connect(t, relay)
	if token == realToken || !strings.Contains(exchanged, `"id":"T0TEST"`) || !strings.Contains(exchanged, `"name":"Test workspace"`) {
		t.Fatalf("the exchange answered %s", exchanged)
	}
	seen := exchanged
	for name, c := range map[string]struct {
		method, contentType, body, token string
		status                           int
		want                             string
	}{
		"a post":                  {"chat.postMessage", slackapi.JSON, `{"channel":"C0LIVE","text":"hello"}`, token, 200, `"ok":true`},
		"a refusal of Slack's":    {"chat.postMessage", slackapi.JSON, `{"channel":"C0GONE","text":"hello"}`, token, 200, `channel_not_found`},
		"a channel":               {"conversations.info", slackapi.Form, `channel=C0LIVE`, token, 200, `"name":"live"`},
		"a person":                {"users.info", slackapi.Form, `user=U0ADA`, token, 200, `"team_id":"T0TEST"`},
		"the real token":          {"chat.postMessage", slackapi.JSON, `{"channel":"C0LIVE"}`, realToken, 200, `invalid_auth`},
		"no token":                {"chat.postMessage", slackapi.JSON, `{"channel":"C0LIVE"}`, "", 200, `invalid_auth`},
		"a method it never calls": {"chat.delete", slackapi.Form, `channel=C0LIVE&ts=1`, token, 403, `unknown_method`},
		"who the token is of":     {"auth.test", slackapi.Form, ``, token, 403, `unknown_method`},
	} {
		status, body := ask(t, relay+"/api/"+c.method, c.contentType, c.body, bearer(c.token))
		if status != c.status || !strings.Contains(body, c.want) {
			t.Errorf("%s is answered %d %s, want %d and %s", name, status, body, c.status, c.want)
		}
		seen += body
	}
	if strings.Contains(seen, realToken) {
		t.Errorf("the relay answered the real token: %s", seen)
	}
	posted := w.fake.Messages("C0LIVE")
	if len(posted) != 1 || posted[0].Token != realToken {
		t.Errorf("Slack was sent %+v", posted)
	}
	for _, method := range w.fake.Calls() {
		if method == "chat.delete" || method == "oauth.v2.access" {
			t.Errorf("Slack was asked %s", method)
		}
	}
	if status, body := ask(t, relay+"/api/oauth.v2.access", slackapi.Form, "code=c", nil); status != http.StatusOK || !strings.Contains(body, "bad_client_secret") {
		t.Errorf("an exchange without a client is answered %d %s", status, body)
	}
}

// echo answers every call with the token it was called with, as an error page
// of a proxy could.
func TestUnitTheSlackRelayTakesTheRealTokenOutOfAnAnswer(t *testing.T) {
	w := newWorkspace(t)
	target, err := w.check(t)
	if err != nil {
		t.Fatal(err)
	}
	echo := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Retry-After", "7")
		rw.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(rw, r.Header.Get("Authorization"))
	}))
	session, err := slack.Service{Origin: echo.URL}.Open(t.Context(), w.host(), target)
	if err != nil {
		t.Fatal(err)
	}
	relay := httptest.NewServer(session.Relay)
	defer relay.Close()
	token, _ := connect(t, relay.URL)
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, relay.URL+"/api/chat.postMessage", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	bearer(token)(r)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "7" || strings.Contains(string(body), realToken) {
		t.Errorf("the relay answered %d, Retry-After %q, %s", resp.StatusCode, resp.Header.Get("Retry-After"), body)
	}
	echo.Close()
	if status, body := ask(t, relay.URL+"/api/chat.postMessage", slackapi.JSON, "{}", bearer(token)); status != http.StatusBadGateway || strings.Contains(body, realToken) {
		t.Errorf("without Slack the relay answers %d %s", status, body)
	}
}

func TestUnitTheSlackRelayServesWhatTheTestReads(t *testing.T) {
	w := newWorkspace(t)
	relay := w.serve(t).URL
	token, _ := connect(t, relay)
	live := chatlive.New(relay)
	if got, err := live.Workspace(t.Context()); err != nil || got != (chatlive.Workspace{ID: "T0TEST", Name: "Test workspace"}) {
		t.Errorf("Workspace = %+v, %v", got, err)
	}
	w.fake.Say("C0LIVE", "U0ADA", "not infraweave's")
	ask(t, relay+"/api/chat.postMessage", slackapi.JSON, `{"channel":"C0LIVE","text":"first"}`, bearer(token))
	first := w.fake.Messages("C0LIVE")[1].Timestamp
	ask(t, relay+"/api/chat.postMessage", slackapi.JSON, `{"channel":"C0LIVE","text":"second"}`, bearer(token))
	ask(t, relay+"/api/chat.postMessage", slackapi.JSON, `{"channel":"C0LIVE","text":"reply","thread_ts":"`+first+`"}`, bearer(token))
	ask(t, relay+"/api/chat.update", slackapi.JSON, `{"channel":"C0LIVE","ts":"`+first+`","text":"edited"}`, bearer(token))
	got, err := live.Messages(t.Context())
	if err != nil || len(got) != 3 || got[0].ID != first || !got[0].Edited || got[0].Thread != "" || got[1].Edited || got[2].Thread != first ||
		!strings.Contains(string(got[0].Body), "edited") || !strings.Contains(string(got[2].Body), "reply") {
		t.Errorf("the app's own messages, oldest first = %+v, %v", got, err)
	}
	// Slack takes about fifty reads a minute, so the next one waits.
	if _, err := live.Messages(t.Context()); err != nil || len(w.waits) != 1 || w.waits[0] <= 0 || w.waits[0] > 2*time.Second {
		t.Errorf("a second read waited %v, %v", w.waits, err)
	}
	w.fake.Fail("conversations.history", slackapi.Failure{Error: "missing_scope"})
	if _, err := live.Messages(t.Context()); !errors.Is(err, chatlive.ErrRelay) || !strings.Contains(err.Error(), "Slack answered missing_scope to conversations.history") {
		t.Errorf("a refused read = %v", err)
	}

	if got, err := live.Answers(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("before any answer = %+v, %v", got, err)
	}
	for _, body := range []string{`{"text":"one"}`, `not JSON`} {
		if status, text := ask(t, live.AnswerURL("trigger-1"), slackapi.JSON, body, nil); status != http.StatusOK || text != "ok" {
			t.Errorf("an answer is answered %d %s", status, text)
		}
	}
	if got, err := live.Answers(
		t.Context(),
	); err != nil || len(got) != 2 || got[0].Path != "/answers/trigger-1" || string(got[0].Body) != `{"text":"one"}` ||
		string(got[1].Body) != `"not JSON"` {
		t.Errorf("Answers = %+v, %v", got, err)
	}
	for _, answer := range w.fake.Answers() {
		t.Errorf("Slack was sent %s", answer.Body)
	}
}

func TestUnitSlackMessagesOfARunAreDeleted(t *testing.T) {
	w := newWorkspace(t)
	relay := w.serve(t).URL
	token, _ := connect(t, relay)
	post := func(text, thread string) string {
		ask(t, relay+"/api/chat.postMessage", slackapi.JSON, `{"channel":"C0LIVE","text":"`+text+`","thread_ts":"`+thread+`"}`, bearer(token))
		all := w.fake.Messages("C0LIVE")
		return all[len(all)-1].Timestamp
	}
	w.fake.Join("C0LIVE", "U0BOT")
	w.fake.Say("C0LIVE", "U0ADA", "a person's own")
	post("under a person's message", w.fake.Messages("C0LIVE")[1].Timestamp)
	first := post("first", "")
	post("reply", first)
	for range 250 {
		post("more than a page", "")
	}
	w.fake.Fail("chat.delete", slackapi.Failure{Status: http.StatusTooManyRequests, RetryAfter: 3}, slackapi.Failure{Error: "ratelimited"})
	n, err := w.service.Clean(t.Context(), w.host())
	if err != nil || n != 253 {
		t.Errorf("Clean = %d, %v; want 253", n, err)
	}
	if len(w.waits) != 2 || w.waits[0] != 3*time.Second {
		t.Errorf("Clean waited %v; want the 3 seconds Slack asked for, then its own", w.waits)
	}
	if left := w.fake.Messages("C0LIVE"); len(left) != 2 || left[0].User != "U0BOT" || left[1].User != "U0ADA" {
		t.Errorf("the channel has %+v; want the note that the app joined and the person's message", left)
	}
	if n, err := w.service.Clean(t.Context(), w.host()); n != 0 || err != nil {
		t.Errorf("a second Clean = %d, %v", n, err)
	}
}

func TestUnitADeletionSlackRefusesIsReported(t *testing.T) {
	w := newWorkspace(t)
	relay := w.serve(t).URL
	token, _ := connect(t, relay)
	ask(t, relay+"/api/chat.postMessage", slackapi.JSON, `{"channel":"C0LIVE","text":"first"}`, bearer(token))
	w.fake.Fail("chat.delete", slackapi.Failure{Error: "cant_delete_message"})
	if _, err := w.service.Clean(t.Context(), w.host()); !errors.Is(err, slack.ErrSlack) || !strings.Contains(err.Error(), "Slack answered cant_delete_message to chat.delete") {
		t.Errorf("Clean = %v", err)
	}
	limits := make([]slackapi.Failure, 20)
	for i := range limits {
		limits[i] = slackapi.Failure{Status: http.StatusTooManyRequests, RetryAfter: 1}
	}
	w.fake.Fail("conversations.history", limits...)
	if _, err := w.service.Clean(t.Context(), w.host()); err == nil || !strings.Contains(err.Error(), "Slack answered 429 to conversations.history") {
		t.Errorf("Clean of a channel Slack never lets read = %v", err)
	}
	w.env["LAB_SLACK_BOT_TOKEN"] = "xoxb-another"
	if _, err := w.service.Clean(t.Context(), w.host()); err == nil || !strings.Contains(err.Error(), "invalid_auth") {
		t.Errorf("Clean with a refused token = %v", err)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := w.service.Clean(stopped, w.host()); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped Clean = %v", err)
	}
	if spec := w.service.Spec(); spec.Name != "slack" || spec.Validate() != nil {
		t.Errorf("Spec = %+v", spec)
	}
}
