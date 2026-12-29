package slackapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// start starts a fake with one app, stopped when the test ends.
func start(t *testing.T) *Server {
	t.Helper()
	s, err := New(t.Context(), App{ClientID: "app", ClientSecret: "app-secret"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// call posts body to method with authorize applied, and returns the error the
// fake answers with, which is empty when it accepts the call.
func call(t *testing.T, s *Server, method, body string, authorize func(*http.Request)) string {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/api/"+method, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	authorize(r)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.OK != (out.Error == "") {
		t.Errorf("%s answers ok %t with the error %q", method, out.OK, out.Error)
	}
	return out.Error
}

func bot(r *http.Request)         { r.Header.Set("Authorization", "Bearer bot-token") }
func nobody(*http.Request)        {}
func app(r *http.Request)         { r.SetBasicAuth("app", "app-secret") }
func wrongSecret(r *http.Request) { r.SetBasicAuth("app", "another") }

func TestUnitCallsAreRefusedAsSlackRefusesThem(t *testing.T) {
	s := start(t)
	s.Channel("C1", "deploys")
	for name, c := range map[string]struct {
		method, body string
		authorize    func(*http.Request)
		want         string
	}{
		"no token":                    {"chat.postMessage", `{"channel":"C1"}`, nobody, "not_authed"},
		"a method Slack lacks":        {"chat.shout", `{}`, bot, "unknown_method"},
		"a message that is no JSON":   {"chat.postMessage", `{`, bot, "invalid_json"},
		"a message to no channel":     {"chat.postMessage", `{"channel":"C2"}`, bot, "channel_not_found"},
		"an edit of no message":       {"chat.update", `{"channel":"C1","ts":"1"}`, bot, "message_not_found"},
		"an unknown channel":          {"conversations.info", "channel=C2", bot, "channel_not_found"},
		"an unknown person":           {"users.info", "user=U2", bot, "user_not_found"},
		"an exchange that is no form": {"oauth.v2.access", "%zz", app, "invalid_form_data"},
		"another app's secret":        {"oauth.v2.access", "code=c", wrongSecret, "bad_client_secret"},
		"an unknown code":             {"oauth.v2.access", "code=c", app, "invalid_code"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := call(t, s, c.method, c.body, c.authorize); got != c.want {
				t.Errorf("answers %q, want %q", got, c.want)
			}
		})
	}
}

func TestUnitACodeIsExchangedOnce(t *testing.T) {
	s := start(t)
	s.Accept("c", Team{ID: "T1", Name: "Team", Token: "bot-token"})
	if got := call(t, s, "oauth.v2.access", "code=c", app); got != "" {
		t.Errorf("the first exchange answers %q", got)
	}
	if got := call(t, s, "oauth.v2.access", "code=c", app); got != "invalid_code" {
		t.Errorf("the second exchange answers %q, want invalid_code", got)
	}
}

func TestUnitARemovedChannelTakesNoMessages(t *testing.T) {
	s := start(t)
	s.Channel("C1", "deploys")
	if got := call(t, s, "chat.postMessage", `{"channel":"C1"}`, bot); got != "" {
		t.Errorf("the channel answers %q", got)
	}
	s.RemoveChannel("C1")
	if got := call(t, s, "chat.postMessage", `{"channel":"C1"}`, bot); got != "channel_not_found" {
		t.Errorf("the removed channel answers %q, want channel_not_found", got)
	}
	if n := len(s.Messages("C1")); n != 1 {
		t.Errorf("the channel has %d messages, want 1", n)
	}
	if want := []string{"chat.postMessage", "chat.postMessage"}; !slices.Equal(s.Calls(), want) {
		t.Errorf("the calls are %v, want %v", s.Calls(), want)
	}
}

func TestUnitAnAnswerCanBeMadeToFail(t *testing.T) {
	s := start(t)
	s.Fail("answer", Failure{Status: http.StatusBadGateway})
	for _, want := range []int{http.StatusBadGateway, http.StatusOK} {
		r, err := Signed(t.Context(), s.URL+"/commands/1", "secret-of-the-app", JSON, []byte(`{}`), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("answers %d, want %d", resp.StatusCode, want)
		}
	}
	if n := len(s.Answers()); n != 1 {
		t.Errorf("%d answers were kept, want 1", n)
	}
}

func TestUnitARequestToNoAddressIsRefused(t *testing.T) {
	if _, err := Signed(t.Context(), "://", "secret-of-the-app", Form, nil, time.Now()); err == nil {
		t.Error("a request was made to no address")
	}
}
