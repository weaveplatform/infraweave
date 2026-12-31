package teams_test

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices/teams"
)

const (
	tenant     = "11111111-1111-4111-8111-111111111111"
	app        = "22222222-2222-4222-8222-222222222222"
	realSecret = "the-bots-real-secret"
	catalogApp = "33333333-3333-4333-8333-333333333333"
	team       = "44444444-4444-4444-8444-444444444444"
	botID      = "/subscriptions/55555555-5555-4555-8555-555555555555/resourceGroups/chat/providers/Microsoft.BotService/botServices/bot"
)

type object = map[string]any

type channel struct{ id, name string }

// microsoft is a fake of the login, Microsoft Graph and Azure with one team,
// which tells the bot's address when the app is added or removed.
type microsoft struct {
	t       *testing.T
	server  *httptest.Server
	service teams.Service
	env     map[string]string

	mu         sync.Mutex
	properties object
	installed  bool
	channels   []channel
	made       int
	skus       []object
	messages   []object
	// lost is how many events go nowhere, as they do while a new address takes
	// effect, and behind how often the list of apps is still the old one.
	lost, behind int
	// refuses answers a call, by its method and the end of its path, with a
	// status, as often as times says.
	refuses map[string]refused
	scopes  []string
	public  string
	ended   int
	waited  time.Duration
	secrets []string
}

type refused struct {
	status, times int
	code          string
}

func newMicrosoft(t *testing.T) *microsoft {
	t.Helper()
	m := &microsoft{
		t: t, refuses: map[string]refused{},
		properties: object{"displayName": "bot", "msaAppId": app, "endpoint": ""},
		channels:   []channel{{"19:general", "General"}},
		skus:       []object{sku("Enabled", 1, "EXCHANGE", "TEAMS1")},
		env: map[string]string{
			"LAB_TEAMS_TENANT_ID": tenant, "LAB_TEAMS_APP_ID": app, "LAB_TEAMS_CLIENT_SECRET": realSecret,
			"LAB_TEAMS_CATALOG_APP_ID": catalogApp, "LAB_TEAMS_TEAM_ID": team, "LAB_TEAMS_BOT_RESOURCE_ID": botID,
		},
	}
	r := chi.NewRouter()
	r.Use(m.refuse)
	r.Post("/{tenant}/oauth2/v2.0/token", m.token)
	r.Get("/v1.0/subscribedSkus", func(w http.ResponseWriter, _ *http.Request) { write(w, 200, object{"value": m.skus}) })
	r.Route("/v1.0/teams/"+team, m.team)
	r.Get(botID, func(w http.ResponseWriter, _ *http.Request) {
		write(w, 200, object{"location": "global", "properties": m.properties})
	})
	r.Put(botID, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Location   string `json:"location"`
			Properties object `json:"properties"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Location != "global" || in.Properties["displayName"] != "bot" {
			t.Errorf("the bot is written back as %+v, %v", in, err)
		}
		m.properties = in.Properties
		write(w, 200, in)
	})
	m.server = httptest.NewServer(r)
	t.Cleanup(m.server.Close)
	m.service = teams.Service{
		Login: m.server.URL,
		Graph: m.server.URL,
		Azure: m.server.URL,
		Address: func(_ context.Context, directory, origin string) (string, func(context.Context) error, error) {
			if !strings.HasSuffix(directory, "tunnel") {
				t.Errorf("the tunnel's directory is %s", directory)
			}
			m.public = origin
			return origin, func(context.Context) error { m.ended++; return nil }, nil
		},
	}
	return m
}

func sku(state string, used int, plans ...string) object {
	list := make([]object, len(plans))
	for i, p := range plans {
		list[i] = object{"servicePlanName": p}
	}
	return object{"capabilityStatus": state, "consumedUnits": used, "servicePlans": list}
}

func write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// refuse answers one call at a time, those that are to be refused with an
// error of Graph's.
func (m *microsoft) refuse(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if r.Header.Get("Content-Encoding") == "gzip" {
			body, err := gzip.NewReader(r.Body)
			if err != nil {
				m.t.Error(err)
				return
			}
			r.Body = body
		}
		for call, c := range m.refuses {
			method, end, _ := strings.Cut(call, " ")
			if r.Method != method || !strings.HasSuffix(r.URL.Path, end) || c.times == 0 {
				continue
			}
			c.times--
			m.refuses[call] = c
			if strings.HasSuffix(end, "/token") {
				write(w, c.status, object{"error": c.code, "error_description": "AADSTS0: refused.\r\nTrace ID: 1"})
				return
			}
			write(w, c.status, object{"error": object{"code": c.code, "message": "refused by the test"}})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (m *microsoft) token(w http.ResponseWriter, r *http.Request) {
	if chi.URLParam(r, "tenant") != tenant || r.PostFormValue("client_id") != app || r.PostFormValue("client_secret") != realSecret ||
		r.PostFormValue("grant_type") != "client_credentials" {
		write(w, 401, object{"error": "invalid_client", "error_description": "AADSTS7000215: Invalid client secret provided."})
		return
	}
	scope := r.PostFormValue("scope")
	m.scopes = append(m.scopes, scope)
	write(w, 200, object{"access_token": "token-for-" + scope, "expires_in": 3599})
}

func (m *microsoft) team(r chi.Router) {
	r.Get("/installedApps", func(w http.ResponseWriter, _ *http.Request) {
		listed := m.installed
		if m.behind > 0 {
			m.behind, listed = m.behind-1, !listed
		}
		apps := []object{{"id": "other", "teamsApp": object{"id": "another"}}}
		if listed {
			apps = append(apps, object{"id": "installation", "teamsApp": object{"id": catalogApp}})
		}
		write(w, 200, object{"value": apps})
	})
	r.Post("/installedApps", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			App    string `json:"teamsApp@odata.bind"` //nolint:tagliatelle // Microsoft Graph's spelling
			Grants struct {
				Permissions []struct {
					Value string `json:"permissionValue"`
					Type  string `json:"permissionType"`
				} `json:"resourceSpecificPermissions"`
			} `json:"consentedPermissionSet"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !strings.HasSuffix(in.App, "/appCatalogs/teamsApps/"+catalogApp) || len(in.Grants.Permissions) != 4 ||
			strings.ToLower(in.Grants.Permissions[0].Type) != "application" || in.Grants.Permissions[0].Value != "ChannelMessage.Read.Group" {
			m.t.Errorf("the app is added as %+v, %v", in, err)
		}
		m.change(r.Context(), true)
		w.WriteHeader(201)
	})
	r.Delete("/installedApps/installation", func(w http.ResponseWriter, r *http.Request) {
		m.change(r.Context(), false)
		w.WriteHeader(204)
	})
	r.Get("/channels", func(w http.ResponseWriter, _ *http.Request) {
		all := make([]object, len(m.channels))
		for i, c := range m.channels {
			all[i] = object{"id": c.id, "displayName": c.name}
		}
		write(w, 200, object{"value": all})
	})
	r.Post("/channels", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"displayName"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			m.t.Error(err)
		}
		m.made++
		c := channel{fmt.Sprintf("19:made%d", m.made), in.Name}
		m.channels = append(m.channels, c)
		write(w, 201, object{"id": c.id, "displayName": c.name})
	})
	r.Delete("/channels/{id}", func(w http.ResponseWriter, r *http.Request) {
		// The SDK escapes the colon of an ID.
		id, _ := url.PathUnescape(chi.URLParam(r, "id"))
		before := len(m.channels)
		m.channels = slices.DeleteFunc(m.channels, func(c channel) bool { return c.id == id })
		if len(m.channels) == before {
			write(w, 404, object{"error": object{"code": "NotFound", "message": "no such channel"}})
			return
		}
		w.WriteHeader(204)
	})
	r.Get("/channels/{id}/messages", func(w http.ResponseWriter, _ *http.Request) {
		if !m.installed {
			write(w, 403, object{"error": object{"code": "Forbidden", "message": "Missing role permissions on the request."}})
			return
		}
		write(w, 200, object{"value": m.messages})
	})
}

// change adds or removes the app and tells the bot's address.
func (m *microsoft) change(ctx context.Context, in bool) {
	m.installed = in
	address, _ := m.properties["endpoint"].(string)
	if m.lost > 0 {
		m.lost--
		return
	}
	if address == "" {
		return
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(`{"type":"installationUpdate"}`))
	if err != nil {
		m.t.Error(err)
		return
	}
	if res, err := http.DefaultClient.Do(r); err == nil {
		_ = res.Body.Close()
	}
}

func (m *microsoft) host() hostedchatservices.Host {
	begun := time.Now()
	directory := m.t.TempDir()
	return hostedchatservices.Host{
		Getenv: func(k string) string { return m.env[k] }, Client: http.DefaultClient,
		Now:        func() time.Time { return begun.Add(m.waited) },
		Wait:       func(ctx context.Context, d time.Duration) error { m.waited += d; return ctx.Err() },
		Secret:     func(value string) { m.secrets = append(m.secrets, value) },
		Identifier: func(value, _ string) { m.secrets = append(m.secrets, value) },
		Directory:  directory,
	}
}
