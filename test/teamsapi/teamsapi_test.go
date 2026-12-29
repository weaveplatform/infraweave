package teamsapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// start starts a fake with a team of two channels, whose only bot is app and
// whose tenant has a second one, stopped when the test ends.
func start(t *testing.T) *Server {
	t.Helper()
	s, err := New(t.Context(), App{"tenant", "app", "secret"}, App{"tenant", "absent", "secret"}, App{"elsewhere", "foreign", "secret"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	name := "deploys"
	s.Team(Team{Tenant: "tenant", ID: "T1", Name: "old"})
	s.Team(Team{Tenant: "tenant", ID: "T1", Name: "Platform", Channels: []Place{{ID: "T1"}, {ID: "C1", Name: &name}}, Bots: []string{"app"}})
	s.Member("29:ada", json.RawMessage(`{"id":"29:ada","tenantId":"tenant"}`))
	return s
}

func do(t *testing.T, method, address, token, body string) (int, http.Header, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, address, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if token == "form" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, string(raw)
}

func login(t *testing.T, s *Server, tenant, app, secret string) (int, string) {
	t.Helper()
	status, _, body := do(t, http.MethodPost, s.URL+"/"+tenant+"/oauth2/v2.0/token", "form", url.Values{
		"grant_type": {"client_credentials"}, "client_id": {app}, "client_secret": {secret}, "scope": {Issuer + "/.default"},
	}.Encode())
	//nolint:tagliatelle // OAuth's names
	var out struct {
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if status == http.StatusOK && out.Expires != 60 {
		t.Errorf("the token counts for %d s", out.Expires)
	}
	return status, out.Token
}

func TestUnitABotReachesOnlyItsOwnTeams(t *testing.T) {
	s := start(t)
	s.TokenLife(time.Minute)
	if status, _ := login(t, s, "tenant", "app", "wrong"); status != http.StatusUnauthorized {
		t.Errorf("a wrong secret is answered %d", status)
	}
	if status, _ := login(t, s, "elsewhere", "app", "secret"); status != http.StatusUnauthorized {
		t.Errorf("another tenant is answered %d", status)
	}
	at := s.ServiceURL() + "v3/"
	for _, tc := range []struct {
		tenant, app string
		want        int
		code        string
	}{{"tenant", "app", http.StatusOK, ""}, {"tenant", "absent", http.StatusForbidden, "BotNotInConversationRoster"}, {"elsewhere", "foreign", http.StatusNotFound, "ConversationNotFound"}} {
		_, token := login(t, s, tc.tenant, tc.app, "secret")
		for method, paths := range map[string][]string{
			http.MethodGet:  {"teams/T1", "teams/T1/conversations", "conversations/C1/members/29:ada"},
			http.MethodPost: {"conversations/C1/activities", "conversations/C1/replyChains/1"},
			http.MethodPut:  {"conversations/C1/activities/1"},
		} {
			for _, path := range paths {
				status, _, body := do(t, method, at+path, token, `{}`)
				if status/100*100 != tc.want && status != tc.want && (tc.want != http.StatusOK || method != http.MethodPut) || !strings.Contains(body, tc.code) {
					t.Errorf("%s %s of %s is answered %d %s", method, path, tc.app, status, body)
				}
			}
		}
	}
	if status, _, body := do(t, http.MethodGet, at+"teams/T1", "nobody's", ""); status != http.StatusUnauthorized || !strings.Contains(body, "BotNotRegistered") {
		t.Errorf("an unknown token is answered %d %s", status, body)
	}
	if status, _, _ := do(t, http.MethodGet, at+"teams/T1", "", ""); status != http.StatusUnauthorized {
		t.Errorf("no token is answered %d", status)
	}
	_, token := login(t, s, "tenant", "app", "secret")
	if _, _, body := do(t, http.MethodGet, at+"teams/T1/conversations", token, ""); body != `{"conversations":[{"id":"T1","name":null},{"id":"C1","name":"deploys"}]}`+"\n" {
		t.Errorf("the channels are %s", body)
	}
	if _, _, body := do(t, http.MethodGet, at+"teams/T1", token, ""); !strings.Contains(body, `"Platform"`) {
		t.Errorf("the team is %s", body)
	}
	if status, _, body := do(
		t,
		http.MethodGet,
		at+"conversations/C1/members/29:bob",
		token,
		"",
	); status != http.StatusNotFound ||
		!strings.Contains(body, "MemberNotFoundInConversation") {
		t.Errorf("a stranger is answered %d %s", status, body)
	}
}

func TestUnitMessagesAreKeptByChannel(t *testing.T) {
	s := start(t)
	s.TokenLife(time.Minute)
	_, token := login(t, s, "tenant", "app", "secret")
	at := s.ServiceURL() + "v3/conversations/C1/"
	send := func(want int, method, path, body string) {
		t.Helper()
		if status, _, answer := do(t, method, at+path, token, body); status != want {
			t.Errorf("%s %s is answered %d %s, want %d", method, path, status, answer, want)
		}
	}
	send(http.StatusCreated, http.MethodPost, "activities", `{"text":"one"}`)
	root := s.Messages("C1")[0].ID
	send(http.StatusCreated, http.MethodPost, "replyChains/"+root, `{"text":"two"}`)
	send(http.StatusCreated, http.MethodPost, "replyChains/"+root+"?isTargetedActivity=true", `{"text":"three","recipient":{"id":"29:ada"}}`)
	send(http.StatusBadRequest, http.MethodPost, "activities?isTargetedActivity=true", `{"recipient":{"id":"29:bob"}}`)
	send(http.StatusOK, http.MethodPut, "activities/"+root, `{"text":"changed"}`)
	send(http.StatusNotFound, http.MethodPut, "activities/1", `{}`)
	send(http.StatusBadRequest, http.MethodPost, "activities", `{`)
	send(http.StatusBadRequest, http.MethodPost, "replyChains/"+root, `{`)
	send(http.StatusBadRequest, http.MethodPut, "activities/"+root, `{`)
	send(http.StatusRequestEntityTooLarge, http.MethodPost, "activities", `"`+strings.Repeat("x", MaxMessage/2)+`"`)
	got := s.Messages("C1")
	if len(got) != 3 || got[0].Edits != 1 || string(got[0].Body) != `{"text":"changed"}` || got[1].Root != root || got[1].Recipient != "" || got[2].Recipient != "29:ada" ||
		got[0].App != "app" {
		t.Errorf("the channel holds %+v", got)
	}
	status, _, _ := do(
		t,
		http.MethodPost,
		s.ServiceURL()+"v3/conversations/C1;messageid="+root+"/activities?isTargetedActivity=true",
		token,
		`{"text":"four","recipient":{"id":"29:ada"}}`,
	)
	if got = s.Messages("C1"); status != http.StatusCreated || len(got) != 4 || got[3].Root != root || got[3].Recipient != "29:ada" {
		t.Errorf("a private message in a thread is answered %d and kept as %+v", status, got)
	}
	if len(s.Messages("T1")) != 0 {
		t.Error("another channel holds a message")
	}
	if calls := s.Calls(); !slices.Contains(calls, Private) || calls[0] != Login {
		t.Errorf("the calls are %v", calls)
	}
}

func TestUnitAScriptedFailureIsAnsweredOnce(t *testing.T) {
	s := start(t)
	s.TokenLife(time.Minute)
	s.Fail(Login, Failure{Status: http.StatusBadGateway, Body: "{}"})
	if status, _ := login(t, s, "tenant", "app", "secret"); status != http.StatusBadGateway {
		t.Errorf("the login is answered %d", status)
	}
	_, token := login(t, s, "tenant", "app", "secret")
	s.Fail(Post, Failure{Status: http.StatusTooManyRequests, RetryAfter: "7", Code: "Throttled", Message: "Slow down."})
	status, header, body := do(t, http.MethodPost, s.ServiceURL()+"v3/conversations/C1/activities", token, `{}`)
	if status != http.StatusTooManyRequests || header.Get("Retry-After") != "7" || body != `{"error":{"code":"Throttled","message":"Slow down."}}`+"\n" {
		t.Errorf("the failure is %d %v %s", status, header, body)
	}
	if status, _, _ := do(t, http.MethodPost, s.ServiceURL()+"v3/conversations/C1/activities", token, `{}`); status != http.StatusCreated {
		t.Errorf("the next call is answered %d", status)
	}
	s.Fail(Keys, Failure{Status: http.StatusServiceUnavailable})
	for _, want := range []int{http.StatusServiceUnavailable, http.StatusOK} {
		if status, _, _ := do(t, http.MethodGet, s.URL+"/v1/.well-known/keys", "", ""); status != want {
			t.Errorf("the keys are answered %d, want %d", status, want)
		}
	}
}

func TestUnitRequestsAreSignedByAKey(t *testing.T) {
	s := start(t)
	if err := s.AddKey("second", "telephony"); err != nil {
		t.Fatal(err)
	}
	s.HideKey(FirstKey)
	if _, _, body := do(t, http.MethodGet, s.Metadata(), "", ""); !strings.Contains(body, `"jwks_uri":"`+s.URL+`/v1/.well-known/keys"`) {
		t.Errorf("the metadata is %s", body)
	}
	if _, _, body := do(t, http.MethodGet, s.URL+"/v1/.well-known/keys", "", ""); strings.Contains(body, `"first"`) || !strings.Contains(body, `"endorsements":["telephony"]`) {
		t.Errorf("the keys are %s", body)
	}
	r, err := s.Signed(t.Context(), "https://iw.example.com/webhooks/teams/default", Token{Audience: "app"}, map[string]any{"type": "message"})
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.Parse(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), func(*jwt.Token) (any, error) { return s.keys[0].private.Public(), nil },
		jwt.WithIssuer(Issuer), jwt.WithAudience("app"), jwt.WithExpirationRequired())
	if err != nil || token.Header["kid"] != FirstKey || token.Claims.(jwt.MapClaims)["serviceurl"] != s.ServiceURL() {
		t.Errorf("the token is %+v, %v", token, err)
	}
	if body, err := io.ReadAll(r.Body); err != nil || string(body) != `{"type":"message"}` {
		t.Errorf("the body is %s, %v", body, err)
	}
	if _, err := s.Bearer(Token{Method: jwt.SigningMethodHS256, Secret: []byte("a secret of enough bytes")}); err != nil {
		t.Errorf("a token with a secret: %v", err)
	}
	for name, sign := range map[string]func() error{
		"an unknown key":     func() error { _, err := s.Bearer(Token{Key: "none"}); return err },
		"a request with one": func() error { _, err := s.Signed(t.Context(), "/", Token{Key: "none"}, nil); return err },
		"no JSON":            func() error { _, err := s.Signed(t.Context(), "/", Token{}, func() {}); return err },
		"no address":         func() error { _, err := s.Signed(t.Context(), ":", Token{}, nil); return err },
	} {
		if sign() == nil {
			t.Errorf("%s signs", name)
		}
	}
}
