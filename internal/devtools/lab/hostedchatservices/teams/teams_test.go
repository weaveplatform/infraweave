package teams_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

var errTunnel = errors.New("no tunnel")

func (m *microsoft) admit() (hostedchatservices.Target, error) {
	h := m.host()
	if err := hostedchatservices.Admit(m.service, h); err != nil {
		return hostedchatservices.Target{}, err
	}
	return m.service.Check(m.t.Context(), h)
}

func (m *microsoft) open(t *testing.T) hostedchatservices.Session {
	t.Helper()
	s, err := m.service.Open(t.Context(), m.host(), hostedchatservices.Target{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.WithoutCancel(t.Context())) })
	return s
}

func TestUnitAMissingTeamsLicenceSkips(t *testing.T) {
	for name, c := range map[string]struct {
		skus []object
		want string
	}{
		"enabled":              {[]object{sku("Enabled", 1, "TEAMS1")}, ""},
		"in its grace period":  {[]object{sku("Warning", 3, "TEAMS1")}, ""},
		"one ended, one not":   {[]object{sku("Suspended", 0, "TEAMS1"), sku("Enabled", 1, "TEAMS1")}, ""},
		"none":                 {nil, "no subscription with Microsoft Teams"},
		"without Teams":        {[]object{sku("Enabled", 5, "EXCHANGE")}, "no subscription with Microsoft Teams"},
		"suspended":            {[]object{sku("Suspended", 1, "TEAMS1")}, "is Suspended"},
		"deleted":              {[]object{sku("Deleted", 1, "TEAMS1")}, "is Deleted"},
		"locked out":           {[]object{sku("LockedOut", 1, "TEAMS1")}, "is LockedOut"},
		"assigned to nobody":   {[]object{sku("Enabled", 0, "TEAMS1")}, "nobody in the organisation has a licence"},
		"of a state not known": {[]object{sku("", 1, "TEAMS1")}, "in no state"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMicrosoft(t)
			m.skus = c.skus
			// Without a licence the team cannot be reached either, which is no
			// mistake of a setting.
			if c.want != "" {
				m.refuses["GET /installedApps"] = refused{403, -1, "Forbidden"}
			}
			_, err := m.admit()
			if c.want == "" && err != nil ||
				c.want != "" && (!errors.Is(err, hostedchatservices.ErrSkipped) || errors.Is(err, hostedchatservices.ErrPrerequisite) || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("Check = %v, want %q", err, c.want)
			}
		})
	}
}

func TestUnitAMissingTeamsPrerequisiteFails(t *testing.T) {
	unset := func(name string) func(*microsoft) { return func(m *microsoft) { delete(m.env, name) } }
	for name, c := range map[string]struct {
		change func(*microsoft)
		want   []string
	}{
		"no tenant":        {unset("LAB_TEAMS_TENANT_ID"), []string{"CHAT_TEAMS_TENANT_ID", "not set"}},
		"no app":           {unset("LAB_TEAMS_APP_ID"), []string{"CHAT_TEAMS_APP_ID", "not set"}},
		"no secret":        {unset("LAB_TEAMS_CLIENT_SECRET"), []string{"CHAT_TEAMS_CLIENT_SECRET", "not set"}},
		"no published app": {unset("LAB_TEAMS_CATALOG_APP_ID"), []string{"CHAT_TEAMS_CATALOG_APP_ID", "not set"}},
		"no team":          {unset("LAB_TEAMS_TEAM_ID"), []string{"CHAT_TEAMS_TEAM_ID", "not set"}},
		"no bot":           {unset("LAB_TEAMS_BOT_RESOURCE_ID"), []string{"CHAT_TEAMS_BOT_RESOURCE_ID", "not set"}},
		"a refused secret": {func(m *microsoft) { m.env["LAB_TEAMS_CLIENT_SECRET"] = "expired" }, []string{"CHAT_TEAMS_CLIENT_SECRET", "401 invalid_client", "AADSTS7000215"}},
		"an unknown app": {
			func(m *microsoft) { m.refuses["POST /token"] = refused{400, 1, "unauthorized_client"} },
			[]string{"CHAT_TEAMS_APP_ID", "400 unauthorized_client", "AADSTS0"},
		},
		"an unknown tenant": {func(m *microsoft) { m.refuses["POST /token"] = refused{400, 1, "invalid_request"} }, []string{"CHAT_TEAMS_TENANT_ID", "400 invalid_request"}},
		"no permission to see licences": {
			func(m *microsoft) {
				m.refuses["GET /subscribedSkus"] = refused{403, -1, "Authorization_RequestDenied"}
			},
			[]string{"CHAT_TEAMS_APP_ID", "403 Authorization_RequestDenied", "refused by the test"},
		},
		"an unknown team": {func(m *microsoft) { m.refuses["GET /installedApps"] = refused{404, -1, "NotFound"} }, []string{"CHAT_TEAMS_TEAM_ID", "404 NotFound"}},
		"no bot's ID":     {func(m *microsoft) { m.env["LAB_TEAMS_BOT_RESOURCE_ID"] = "/subscriptions/x" }, []string{"CHAT_TEAMS_BOT_RESOURCE_ID", "not the resource ID"}},
		"a bot it may not change": {
			func(m *microsoft) { m.refuses["GET /botServices/bot"] = refused{403, -1, "AuthorizationFailed"} },
			[]string{"CHAT_TEAMS_BOT_RESOURCE_ID", "403 AuthorizationFailed", "refused by the test"},
		},
		"another app's bot": {func(m *microsoft) { m.properties["msaAppId"] = "another" }, []string{"CHAT_TEAMS_BOT_RESOURCE_ID", "another app than CHAT_TEAMS_APP_ID"}},
		"no bot at all":     {func(m *microsoft) { m.properties = nil }, []string{"CHAT_TEAMS_BOT_RESOURCE_ID", "no bot"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMicrosoft(t)
			c.change(m)
			_, err := m.admit()
			if !errors.Is(err, hostedchatservices.ErrPrerequisite) || errors.Is(err, hostedchatservices.ErrSkipped) {
				t.Fatalf("admitted with %v", err)
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q does not say %q", err, want)
				}
			}
			if strings.Contains(err.Error(), realSecret) {
				t.Errorf("the refusal %q holds the secret", err)
			}
		})
	}
	m := newMicrosoft(t)
	m.refuses["POST /installedApps"] = refused{404, -1, "NotFound"}
	if _, err := m.service.Clean(t.Context(), m.host()); !errors.Is(err, hostedchatservices.ErrPrerequisite) || !strings.Contains(err.Error(), "CHAT_TEAMS_CATALOG_APP_ID") {
		t.Errorf("an app that is not published: %v", err)
	}
}

// gone checks that the team and the bot are as they were before any run.
func (m *microsoft) gone(t *testing.T) {
	t.Helper()
	if m.installed || m.properties["endpoint"] != "" || len(m.channels) != 1 || m.channels[0].name != "General" {
		t.Errorf("left: the app %t, the address %v, the channels %+v", m.installed, m.properties["endpoint"], m.channels)
	}
}

func TestUnitATeamsRunLeavesNothing(t *testing.T) {
	m := newMicrosoft(t)
	s := m.open(t)
	if !m.installed || m.properties["endpoint"] != m.public+"/webhooks/teams/live" || len(m.channels) != 2 || m.channels[1].id != s.Channel ||
		!strings.HasPrefix(m.channels[1].name, "infraweave run ") {
		t.Fatalf("open: the app %t, the address %v, the channels %+v, the session's %q", m.installed, m.properties["endpoint"], m.channels, s.Channel)
	}
	if !slices.Contains(m.secrets, s.Channel) {
		t.Errorf("the run publishes its channel's ID")
	}
	relay := httptest.NewServer(s.Relay)
	defer relay.Close()
	if _, err := chatlive.New(relay.URL).CreateChannel(t.Context(), "fresh"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(t.Context()); err != nil || m.ended != 1 {
		t.Errorf("Close = %v, and the tunnel ended %d times", err, m.ended)
	}
	if n, err := m.service.Clean(t.Context(), m.host()); err != nil || n != 2 {
		t.Errorf("Clean = %d, %v", n, err)
	}
	m.gone(t)
	if n, err := m.service.Clean(t.Context(), m.host()); err != nil || n != 0 {
		t.Errorf("a second Clean = %d, %v", n, err)
	}
	m.gone(t)

	// What an interrupted run left goes even when Microsoft is slow to settle.
	m.installed, m.behind = true, 2
	m.channels = append(m.channels, channel{"19:left", "infraweave run left"}, channel{"19:people", "infraweave talk"})
	m.properties["endpoint"] = "https://gone.example.com/webhooks/teams/live"
	m.refuses["GET /channels"] = refused{403, 2, "Forbidden"}
	m.refuses["DELETE /19:left"] = refused{502, 1, "BadGateway"}
	m.refuses["DELETE /installation"] = refused{404, 1, "NotFound"}
	if n, err := m.service.Clean(t.Context(), m.host()); err != nil || n != 1 || len(m.channels) != 2 || m.channels[1].id != "19:people" {
		t.Errorf("Clean = %d, %v and the channels are %+v", n, err, m.channels)
	}
	m.channels = m.channels[:1]
	m.gone(t)

	// So does it when Microsoft fails for a moment.
	for _, status := range []int{500, 503, 504} {
		m.channels = append(m.channels, channel{"19:left", "infraweave run left"})
		m.refuses["DELETE /19:left"] = refused{status, 1, "ServerError"}
		if n, err := m.service.Clean(t.Context(), m.host()); err != nil || n != 1 {
			t.Errorf("Clean after a %d = %d, %v", status, n, err)
		}
		m.channels = m.channels[:1]
		m.gone(t)
	}

	// The app and the address go even when a channel can't be deleted.
	m.channels = append(m.channels, channel{"19:stuck", "infraweave run stuck"})
	m.properties["endpoint"] = "https://gone.example.com/webhooks/teams/live"
	m.refuses["DELETE /19:stuck"] = refused{400, -1, "BadRequest"}
	if _, err := m.service.Clean(t.Context(), m.host()); err == nil || !strings.Contains(err.Error(), "400 BadRequest") {
		t.Errorf("a channel that stays: %v", err)
	}
	m.channels = m.channels[:1]
	m.gone(t)
}

func TestUnitATeamsRunWaitsUntilItsAddressIsHeard(t *testing.T) {
	m := newMicrosoft(t)
	m.lost = 4
	m.open(t)
	if m.lost != 0 || !m.installed || m.waited < 60e9 {
		t.Errorf("open after %s with %d events still to lose, the app %t", m.waited, m.lost, m.installed)
	}
	m = newMicrosoft(t)
	m.lost = 1 << 20
	if _, err := m.service.Open(t.Context(), m.host(), hostedchatservices.Target{}); err == nil || !strings.Contains(err.Error(), "Microsoft sent no event") || m.ended != 1 {
		t.Errorf("a bot nobody reaches: %v, and the tunnel ended %d times", err, m.ended)
	}
	m = newMicrosoft(t)
	m.refuses["PUT /botServices/bot"] = refused{403, -1, "AuthorizationFailed"}
	if _, err := m.service.Open(t.Context(), m.host(), hostedchatservices.Target{}); !errors.Is(err, hostedchatservices.ErrPrerequisite) ||
		!strings.Contains(err.Error(), "CHAT_TEAMS_BOT_RESOURCE_ID") || m.ended != 1 {
		t.Errorf("a bot it may not change: %v", err)
	}
	m = newMicrosoft(t)
	m.behind = 1 << 20
	if _, err := m.service.Clean(t.Context(), m.host()); err == nil || !strings.Contains(err.Error(), "does not list the app") {
		t.Errorf("a list that never follows: %v", err)
	}
}

func post(t *testing.T, method, address string, form url.Values) (int, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, address, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Authorization", "Bearer microsofts")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(raw)
}

func TestUnitTheChatIngressServesTeamsAlone(t *testing.T) {
	m := newMicrosoft(t)
	relay := httptest.NewServer(m.open(t).Relay)
	defer relay.Close()
	live := chatlive.New(relay.URL)
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	if status, _ := post(t, http.MethodPost, m.public+"/webhooks/teams/live", nil); status != http.StatusOK || len(got) != 0 {
		t.Errorf("without a server Teams is answered %d", status)
	}
	if err := live.Attach(t.Context(), server.URL+"/webhooks/teams/own"); err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{
		"GET /webhooks/teams/live", "POST /webhooks/teams/own", "POST /webhooks/teams/live/more", "GET /", "GET /healthz", "GET /api/v1/stacks", "POST /api/v1/api-keys/exchange", "POST /webhooks/vcs/github",
		"GET /run/bot", "POST /" + tenant + "/oauth2/v2.0/token",
	} {
		method, path, _ := strings.Cut(call, " ")
		if status, body := post(t, method, m.public+path, nil); status != http.StatusNotFound && status != http.StatusMethodNotAllowed || strings.Contains(body, "run-") {
			t.Errorf("%s is answered %d %s", call, status, body)
		}
	}
	if status, _ := post(
		t,
		http.MethodPost,
		m.public+"/webhooks/teams/live",
		nil,
	); status != http.StatusAccepted ||
		!slices.Equal(got, []string{"POST /webhooks/teams/own Bearer microsofts"}) {
		t.Errorf("Teams is answered %d, and the server got %q", status, got)
	}
	server.Close()
	if status, _ := post(t, http.MethodPost, m.public+"/webhooks/teams/live", nil); status != http.StatusServiceUnavailable {
		t.Errorf("for a server that is gone Teams is answered %d", status)
	}
	if err := live.Attach(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if status, _ := post(t, http.MethodPost, m.public+"/webhooks/teams/live", nil); status != http.StatusOK {
		t.Errorf("after the scenario Teams is answered %d", status)
	}
	for _, elsewhere := range []string{"https://127.0.0.1:1/x", "http://192.0.2.1:80/x", "http://example.com:80/x", "http://127.0.0.1/x", "http://u@127.0.0.1:1/x", "://"} {
		if err := live.Attach(t.Context(), elsewhere); !errors.Is(err, chatlive.ErrRelay) {
			t.Errorf("requests go on to %s: %v", elsewhere, err)
		}
	}
}

func TestUnitTheTeamsRelayKeepsTheRealSecret(t *testing.T) {
	m := newMicrosoft(t)
	relay := httptest.NewServer(m.open(t).Relay)
	defer relay.Close()
	bot, err := chatlive.New(relay.URL).Bot(t.Context())
	if err != nil || bot.Tenant != tenant || bot.App != app || bot.Secret == "" || bot.Secret == realSecret || !slices.Contains(m.secrets, bot.Secret) {
		t.Fatalf("Bot = %+v, %v", bot, err)
	}
	const scope = "https://api.botframework.com/.default"
	form := func(id, secret, scope string) url.Values {
		return url.Values{"grant_type": {"client_credentials"}, "client_id": {id}, "client_secret": {secret}, "scope": {scope}}
	}
	for name, c := range map[string]struct {
		tenant string
		form   url.Values
		status int
		want   string
	}{
		"the run's bot":     {tenant, form(app, bot.Secret, scope), 200, `"access_token":"token-for-` + scope + `"`},
		"the real secret":   {tenant, form(app, realSecret, scope), 401, "invalid_client"},
		"another app":       {tenant, form("another", bot.Secret, scope), 401, "invalid_client"},
		"another tenant":    {"another", form(app, bot.Secret, scope), 401, "invalid_client"},
		"Microsoft Graph":   {tenant, form(app, bot.Secret, "https://graph.microsoft.com/.default"), 400, "invalid_scope"},
		"Azure's own login": {tenant, form(app, bot.Secret, "https://management.azure.com/.default"), 400, "invalid_scope"},
	} {
		status, body := post(t, http.MethodPost, relay.URL+"/"+c.tenant+"/oauth2/v2.0/token", c.form)
		if status != c.status || !strings.Contains(body, c.want) || strings.Contains(body, realSecret) {
			t.Errorf("%s is answered %d %s", name, status, body)
		}
	}
	if !slices.Contains(m.secrets, "token-for-"+scope) {
		t.Error("the run publishes the bot's token")
	}
	n := 0
	for _, s := range m.scopes {
		if s == "https://graph.microsoft.com/.default" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the app signed in to Graph %d times", n)
	}
	// A refusal of Microsoft's reaches the server with its own code.
	m = newMicrosoft(t)
	second := httptest.NewServer(m.open(t).Relay)
	defer second.Close()
	if bot, err = chatlive.New(second.URL).Bot(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.refuses["POST /token"] = refused{400, 1, "unauthorized_client"}
	if status, body := post(
		t,
		http.MethodPost,
		second.URL+"/"+tenant+"/oauth2/v2.0/token",
		form(app, bot.Secret, scope),
	); status != 400 ||
		!strings.Contains(body, "unauthorized_client") {
		t.Errorf("a refused sign-in is answered %d %s", status, body)
	}
	m.server.Close()
	if status, body := post(
		t,
		http.MethodPost,
		second.URL+"/"+tenant+"/oauth2/v2.0/token",
		form(app, bot.Secret, scope),
	); status != 502 ||
		!strings.Contains(body, "temporarily_unavailable") {
		t.Errorf("without Microsoft the relay answers %d %s", status, body)
	}
}

func TestUnitTheTeamsRelayServesWhatTheScenariosDo(t *testing.T) {
	m := newMicrosoft(t)
	relay := httptest.NewServer(m.open(t).Relay)
	defer relay.Close()
	live, ctx := chatlive.New(relay.URL), t.Context()
	if err := errors.Join(live.RemoveApp(ctx), live.RemoveApp(ctx)); err != nil || m.installed {
		t.Errorf("RemoveApp = %v, and the app is there: %t", err, m.installed)
	}
	if err := errors.Join(live.AddApp(ctx), live.AddApp(ctx)); err != nil || !m.installed {
		t.Errorf("AddApp = %v, and the app is there: %t", err, m.installed)
	}
	c, err := live.CreateChannel(ctx, "fresh")
	if err != nil || c.Name != m.channels[len(m.channels)-1].name || !strings.HasSuffix(c.Name, " fresh") || c.ID != m.channels[len(m.channels)-1].id {
		t.Errorf("CreateChannel = %+v, %v of %+v", c, err, m.channels)
	}
	if err := live.DeleteChannel(ctx, c.ID); err != nil || len(m.channels) != 2 {
		t.Errorf("DeleteChannel = %v of %+v", err, m.channels)
	}
	if got, err := live.Messages(ctx); err != nil || len(got) != 0 {
		t.Errorf("Messages = %+v, %v", got, err)
	}
	m.messages = []object{{"id": "1", "messageType": "message", "body": object{"content": "hello"}}}
	before := m.waited
	if got, err := live.Messages(ctx); err != nil || len(got) != 1 || got[0].ID != "1" || m.waited == before {
		t.Errorf("a second read = %+v, %v after waiting %s", got, err, m.waited-before)
	}
	m.refuses["GET /messages"] = refused{403, 2, "Forbidden"}
	if got, err := live.Messages(ctx); err != nil || len(got) != 1 {
		t.Errorf("a read before the permission takes effect = %+v, %v", got, err)
	}
	m.refuses["GET /messages"] = refused{403, -1, "Forbidden"}
	if _, err := live.Messages(ctx); !errors.Is(err, chatlive.ErrRelay) || !strings.Contains(err.Error(), "403 Forbidden") {
		t.Errorf("a refused read = %v", err)
	}
	m.refuses["POST /channels"] = refused{400, -1, "BadRequest"}
	if _, err := live.CreateChannel(ctx, "fresh"); !errors.Is(err, chatlive.ErrRelay) || !strings.Contains(err.Error(), "400 BadRequest") {
		t.Errorf("a refused channel = %v", err)
	}
	if status, _ := post(t, http.MethodPost, relay.URL+chatlive.ChannelsPath, url.Values{"no": {"JSON"}}); status != http.StatusBadRequest {
		t.Errorf("no JSON is answered %d", status)
	}
}

func TestUnitATeamsRunThatCannotOpenSaysWhy(t *testing.T) {
	m := newMicrosoft(t)
	h := m.host()
	if err := os.Mkdir(filepath.Join(h.Directory, "tunnel"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.service.Open(t.Context(), h, hostedchatservices.Target{}); err == nil || !strings.Contains(err.Error(), "the tunnel's directory") {
		t.Errorf("a run that is open already: %v", err)
	}
	m.service.Address = func(context.Context, string, string) (string, func(context.Context) error, error) {
		return "", nil, errTunnel
	}
	if _, err := m.service.Open(t.Context(), m.host(), hostedchatservices.Target{}); !errors.Is(err, errTunnel) || !strings.Contains(err.Error(), "the public address") {
		t.Errorf("no tunnel: %v", err)
	}
	m.service.Address = func(ctx context.Context, _, origin string) (string, func(context.Context) error, error) {
		l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", strings.TrimPrefix(origin, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		return origin, func(context.Context) error { m.ended++; return l.Close() }, nil
	}
	if _, err := m.service.Open(t.Context(), m.host(), hostedchatservices.Target{}); err == nil || !strings.Contains(err.Error(), "the tunnel's entrance") || m.ended != 1 {
		t.Errorf("an entrance that is taken: %v, and the tunnel ended %d times", err, m.ended)
	}

	// A run that is cancelled stops waiting, whatever it waits for.
	for name, slow := range map[string]func(*microsoft){
		"an event":       func(m *microsoft) { m.lost = 1 << 20 },
		"the list":       func(m *microsoft) { m.behind = 1 << 20 },
		"the permission": func(m *microsoft) { m.refuses["POST /channels"] = refused{403, -1, "Forbidden"} },
	} {
		m := newMicrosoft(t)
		slow(m)
		h := m.host()
		h.Wait = func(context.Context, time.Duration) error { return context.Canceled }
		if _, err := m.service.Open(t.Context(), h, hostedchatservices.Target{}); !errors.Is(err, context.Canceled) || m.ended != 1 {
			t.Errorf("cancelled while waiting for %s: %v, and the tunnel ended %d times", name, err, m.ended)
		}
	}
	m = newMicrosoft(t)
	m.server.Close()
	if _, err := m.admit(); !errors.Is(err, hostedchatservices.ErrPrerequisite) || !strings.Contains(err.Error(), "make the app's sign-in") {
		t.Errorf("without Microsoft: %v", err)
	}
}
