package teams_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

var errDown = errors.New("the database is down")

// apps are the bots default, of the tenant, and other, of another one.
type apps struct {
	inbound, hear error
	says          string
	heard         []joining.Event

	// What a command or a button answers, and what was asked for.
	told    string
	pressed chatting.Pressed
	acts    error
	asked   []chatting.Request
	digests []string
	look    error
}

func (a *apps) Receive(_ context.Context, app, digest string, r chatting.Request) (string, error) {
	a.asked, a.digests = append(a.asked, r), append(a.digests, app+" "+digest)
	return a.told, a.acts
}

func (a *apps) Press(_ context.Context, app, digest string, r chatting.Request) (chatting.Pressed, error) {
	a.asked, a.digests = append(a.asked, r), append(a.digests, app+" "+digest)
	return a.pressed, a.acts
}

func (a *apps) Look(_ context.Context, _ kernel.AccountID, channel string, run kernel.ULID) (posting.Content, error) {
	return posting.Content{Run: &runmessage.Message{Run: run, Title: "Seen in " + channel, State: "UNCONFIRMED", Decide: true}}, a.look
}

const elsewhere = "44444444-4444-4444-8444-444444444444"

func (a *apps) Inbound(_ context.Context, id string) (joining.App, bool, error) {
	app := bot()
	app.ID = id
	if id == "other" {
		app.Tenant = elsewhere
	}
	return app, (id == "default" || id == "other") && a.inbound == nil, a.inbound
}

func (a *apps) Hear(_ context.Context, app joining.App, e joining.Event) (string, error) {
	if app.ID != "default" {
		return "", errDown
	}
	a.heard = append(a.heard, e)
	return a.says, a.hear
}

type object = map[string]any

const entra = "55555555-5555-4555-8555-555555555555"

// activity is a request about the team, with changes on top.
func activity(s *teamsapi.Server, kind string, changes object) object {
	out := object{
		"type": kind, "id": "1800000000001", "timestamp": "2027-01-15T08:00:00.123Z", "serviceUrl": s.ServiceURL(), "channelId": "msteams",
		"from":         object{"id": "29:person", "aadObjectId": entra, "name": "Ada"},
		"recipient":    object{"id": "28:" + botID, "name": "infraweave"},
		"conversation": object{"id": general, "tenantId": tenant, "conversationType": "channel", "isGroup": true},
		"channelData":  object{"team": object{"id": general, "name": "Platform"}, "tenant": object{"id": tenant}},
	}
	for name, value := range changes {
		out[name] = value
	}
	return out
}

func said(s *teamsapi.Server, text string) object {
	return activity(s, "message", object{
		"text":         "<at>infraweave</at> " + text,
		"conversation": object{"id": deploys + ";messageid=1799999999999", "tenantId": tenant, "conversationType": "channel"},
		"entities":     []object{{"type": "mention", "text": "<at>infraweave</at>", "mentioned": object{"id": "28:" + botID, "name": "infraweave"}}},
		"channelData": object{
			"team": object{"id": general}, "channel": object{"id": deploys}, "tenant": object{"id": tenant}, "replyChain": object{"id": "1799999999999"},
		},
	})
}

func received(t *testing.T, s *teamsapi.Server, a *apps, app string, token teamsapi.Token, body any) *httptest.ResponseRecorder {
	t.Helper()
	if token.Audience == "" {
		token.Audience = botID
	}
	r, err := s.Signed(t.Context(), "/webhooks/teams/"+app, token, body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	served(s, a, slog.DiscardHandler).ServeHTTP(w, r)
	return w
}

func served(s *teamsapi.Server, a *apps, log slog.Handler) http.Handler {
	h := chi.NewRouter()
	h.Method(http.MethodPost, joining.InboundPattern, teams.NewReceiver(teams.ReceiverDeps{
		Apps: a, Requests: a, Runs: a, Hosts: hosts(s),
		Chat: teams.NewChat(teams.New(hosts(s), nil), reached{address: s.ServiceURL()}, &keys{}), Log: slog.New(log),
	}))
	return h
}

func TestUnitOnlyWhatTeamsVouchesForIsHeard(t *testing.T) {
	s := microsoft(t)
	addKey(t, s, "telephony", "telephony")
	for name, tc := range map[string]struct {
		app    string
		token  teamsapi.Token
		change object
		want   int
	}{
		"a request of the team":          {"default", teamsapi.Token{}, nil, http.StatusOK},
		"a bot nobody has":               {"nobody", teamsapi.Token{}, nil, http.StatusUnauthorized},
		"a token of another issuer":      {"default", teamsapi.Token{Issuer: "https://issuer.example.com"}, nil, http.StatusUnauthorized},
		"a token for another bot":        {"default", teamsapi.Token{Audience: elsewhere}, nil, http.StatusUnauthorized},
		"a token that expired":           {"default", teamsapi.Token{Expires: time.Now().Add(-time.Hour)}, nil, http.StatusUnauthorized},
		"a key that is not for Teams":    {"default", teamsapi.Token{Key: "telephony"}, nil, http.StatusForbidden},
		"another service":                {"default", teamsapi.Token{}, object{"channelId": "directline"}, http.StatusForbidden},
		"another address":                {"default", teamsapi.Token{}, object{"serviceUrl": "https://attacker.example.com/"}, http.StatusForbidden},
		"another tenant":                 {"other", teamsapi.Token{}, nil, http.StatusForbidden},
		"another tenant's conversation":  {"default", teamsapi.Token{}, object{"conversation": object{"id": general, "tenantId": elsewhere, "conversationType": "channel"}}, http.StatusForbidden},
		"another tenant's channel":       {"default", teamsapi.Token{}, object{"channelData": object{"team": object{"id": general}, "tenant": object{"id": elsewhere}}}, http.StatusForbidden},
		"no tenant":                      {"default", teamsapi.Token{}, object{"channelData": object{"team": object{"id": general}}, "conversation": object{"id": general, "conversationType": "channel"}}, http.StatusForbidden},
		"a conversation outside a team":  {"default", teamsapi.Token{}, object{"channelData": object{"tenant": object{"id": tenant}}}, http.StatusOK},
		"something that is not its kind": {"default", teamsapi.Token{}, object{"channelData": "text"}, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			a := &apps{}
			change := object{"membersAdded": []object{{"id": "28:" + botID}}}
			for name, value := range tc.change {
				change[name] = value
			}
			w := received(t, s, a, tc.app, tc.token, activity(s, "conversationUpdate", change))
			if w.Code != tc.want || w.Body.Len() != 0 {
				t.Errorf("answered %d %q, want %d", w.Code, w.Body, tc.want)
			}
			if want := name == "a request of the team"; (len(a.heard) == 1) != want {
				t.Errorf("the bot heard %+v", a.heard)
			}
		})
	}
	if calls := s.Calls(); slices.Contains(calls, teamsapi.Login) {
		t.Errorf("a request had Microsoft called: %v", calls)
	}
}

func TestUnitABodyIsReadAfterItsToken(t *testing.T) {
	s := microsoft(t)
	h := served(s, &apps{}, slog.DiscardHandler)
	for want, header := range map[int]string{
		http.StatusBadRequest: bearer(t, s, teamsapi.Token{}), http.StatusUnauthorized: "",
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/webhooks/teams/default", strings.NewReader("{"))
		r.Header.Set("Authorization", header)
		w := httptest.NewRecorder()
		if h.ServeHTTP(w, r); w.Code != want {
			t.Errorf("a body that is no JSON is answered %d, want %d", w.Code, want)
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/webhooks/teams/default", strings.NewReader(strings.Repeat("x", 1<<20+1)))
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, r); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the bound: %d", w.Code)
	}
}

func TestUnitWhatHappensInATeam(t *testing.T) {
	s := microsoft(t)
	member := []object{{"id": "28:" + botID}}
	in := func(event string) object {
		return object{"channelData": object{
			"team": object{"id": general, "name": "Platform"}, "tenant": object{"id": tenant}, "channel": object{"id": deploys, "name": "deploys"}, "eventType": event,
		}}
	}
	channel := joining.Channel{ID: deploys, Name: "deploys"}
	inChannel := object{"id": deploys, "tenantId": tenant, "conversationType": "channel"}
	for name, tc := range map[string]struct {
		change object
		kind   joining.Kind
		about  joining.Channel
	}{
		"the bot was added":                {object{"membersAdded": member}, joining.Added, joining.Channel{}},
		"the bot was removed":              {object{"membersRemoved": member}, joining.Removed, joining.Channel{}},
		"a person was added":               {object{"membersAdded": []object{{"id": "29:person"}}}, "", joining.Channel{}},
		"a person was removed":             {object{"membersRemoved": []object{{"id": "29:person"}}}, "", joining.Channel{}},
		"the bot was added to a channel":   {object{"membersAdded": member, "conversation": inChannel}, joining.Added, joining.Channel{}},
		"the bot was removed from channel": {object{"membersRemoved": member, "conversation": inChannel, "channelData": in("")["channelData"]}, joining.ChannelDeleted, channel},
		"the team was renamed":             {in("teamRenamed"), joining.Renamed, channel},
		"the team was deleted for good":    {in("teamHardDeleted"), joining.Removed, channel},
		"a channel was created":            {in("channelCreated"), joining.ChannelSet, channel},
		"a channel was renamed":            {in("channelRenamed"), joining.ChannelSet, channel},
		"a channel was restored":           {in("channelRestored"), joining.ChannelSet, channel},
		"a channel was deleted":            {in("channelDeleted"), joining.ChannelDeleted, channel},
		"the team was archived":            {in("teamArchived"), "", channel},
	} {
		t.Run(name, func(t *testing.T) {
			a := &apps{}
			if w := received(t, s, a, "default", teamsapi.Token{}, activity(s, "conversationUpdate", tc.change)); w.Code != http.StatusOK {
				t.Fatalf("answered %d", w.Code)
			}
			if tc.kind == "" {
				if len(a.heard) != 0 {
					t.Errorf("the bot heard %+v", a.heard)
				}
				return
			}
			want := joining.Event{
				Kind: tc.kind, Team: general, TeamName: "Platform", Channel: tc.about, Address: strings.TrimSuffix(s.ServiceURL(), "/"), User: entra,
				At: time.Date(2027, 1, 15, 8, 0, 0, 123_000_000, time.UTC),
			}
			if len(a.heard) != 1 || a.heard[0] != want {
				t.Errorf("the bot heard %+v, want %+v", a.heard, want)
			}
		})
	}
	a := &apps{}
	if w := received(t, s, a, "default", teamsapi.Token{}, activity(s, "typing", nil)); w.Code != http.StatusOK || len(a.heard) != 0 {
		t.Errorf("another activity is answered %d after %+v", w.Code, a.heard)
	}
}

func TestUnitTheBotHearsThatItsAppLeft(t *testing.T) {
	s := microsoft(t)
	platform(s)
	in := func(id string) object {
		return object{"team": object{"id": general, "name": "Platform"}, "tenant": object{"id": tenant}, "channel": object{"id": id}}
	}
	inChannel := object{"id": deploys, "tenantId": tenant, "conversationType": "channel"}
	for name, tc := range map[string]struct {
		change object
		kind   joining.Kind
	}{
		"the app was removed":                    {object{"action": "remove", "channelData": in(general)}, joining.Removed},
		"an update of the app has no bot":        {object{"action": "remove-upgrade", "channelData": in(general)}, joining.Removed},
		"the app was removed from one channel":   {object{"action": "remove", "channelData": in(deploys), "conversation": inChannel}, joining.ChannelDeleted},
		"the app was added, which is told twice": {object{"action": "add", "channelData": in(general)}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := &apps{}
			if w := received(t, s, a, "default", teamsapi.Token{}, activity(s, "installationUpdate", tc.change)); w.Code != http.StatusOK {
				t.Fatalf("answered %d", w.Code)
			}
			kinds := make([]joining.Kind, 0, len(a.heard))
			for _, e := range a.heard {
				kinds = append(kinds, e.Kind)
			}
			if tc.kind == "" && len(kinds) != 0 || tc.kind != "" && !slices.Equal(kinds, []joining.Kind{tc.kind}) {
				t.Errorf("the bot heard %v, want %q", kinds, tc.kind)
			}
		})
	}
}

func TestUnitAMentionIsHeardAndAnsweredInItsThread(t *testing.T) {
	s := microsoft(t)
	platform(s)
	a := &apps{says: "This team is connected."}
	if w := received(t, s, a, "default", teamsapi.Token{}, said(s, "connect ABC")); w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("answered %d %q", w.Code, w.Body)
	}
	if len(a.heard) != 1 || a.heard[0].Kind != joining.Said || a.heard[0].Text != "connect ABC" || a.heard[0].Channel.ID != deploys {
		t.Errorf("the bot heard %+v", a.heard)
	}
	if got := s.Messages(deploys); len(got) != 1 || got[0].Root != "1799999999999" || !strings.Contains(string(got[0].Body), a.says) {
		t.Errorf("the bot wrote %+v", got)
	}
	unmentioned := said(s, "connect ABC")
	unmentioned["entities"] = []object{{"type": "mention", "text": "<at>Ada</at>", "mentioned": object{"id": "29:person"}}}
	if received(t, s, a, "default", teamsapi.Token{}, unmentioned); len(a.heard) != 1 {
		t.Errorf("a message that does not mention the bot was heard: %+v", a.heard)
	}
	added := activity(s, "conversationUpdate", object{"membersAdded": []object{{"id": "28:" + botID}}})
	if received(t, s, a, "default", teamsapi.Token{}, added); len(s.Messages(general)) != 1 || s.Messages(general)[0].Root != "" {
		t.Errorf("a bot that was added wrote %+v", s.Messages(general))
	}
}

func TestUnitTeamsIsAskedToRepeatWhatWasNotHandled(t *testing.T) {
	s := microsoft(t)
	for name, tc := range map[string]struct {
		a    *apps
		fail string
	}{
		"no bot can be read":      {&apps{inbound: errDown}, ""},
		"the event is not kept":   {&apps{hear: errDown}, ""},
		"the keys can't be read":  {&apps{}, teamsapi.Keys},
		"the answer is not taken": {&apps{says: "Hello"}, teamsapi.Reply},
		"a command is not kept":   {&apps{acts: errDown}, ""},
		"help is not taken":       {&apps{told: "Help"}, teamsapi.Private},
	} {
		fresh := s
		if tc.fail != "" {
			fresh = microsoft(t)
			platform(fresh)
			fresh.Fail(tc.fail, teamsapi.Failure{Status: http.StatusBadGateway, Code: "BadGateway", Message: "Teams is down."})
		}
		var log bytes.Buffer
		r, err := fresh.Signed(t.Context(), "/webhooks/teams/default", teamsapi.Token{Audience: botID}, said(fresh, "connect SECRETCODE"))
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if served(fresh, tc.a, slog.NewTextHandler(&log, nil)).ServeHTTP(w, r); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d", name, w.Code)
		}
		if log.Len() == 0 || strings.Contains(log.String(), "SECRETCODE") || strings.Contains(log.String(), r.Header.Get("Authorization")) ||
			strings.Contains(log.String(), secret) {
			t.Errorf("%s is logged as %q", name, log.String())
		}
		if tc.fail == teamsapi.Reply && !strings.Contains(log.String(), "BadGateway") {
			t.Errorf("the log does not name Microsoft's code: %s", log.String())
		}
	}
	w := httptest.NewRecorder()
	teams.NewReceiver(teams.ReceiverDeps{}).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("without bots: %d", w.Code)
	}
}
