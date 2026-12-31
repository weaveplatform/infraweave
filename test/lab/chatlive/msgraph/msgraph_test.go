package msgraph_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/lab/chatlive/msgraph"
)

var errSignIn = errors.New("no sign-in")

type credential struct{ err error }

func (c credential) GetToken(_ context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "for " + strings.Join(o.Scopes, " "), ExpiresOn: time.Now().Add(time.Hour)}, c.err
}

// reach returns a client of a Graph that r answers.
func reach(t *testing.T, r http.Handler) *msgraph.Client {
	t.Helper()
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	c, err := msgraph.New(credential{}, s.URL, "team", "app")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func say(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, strings.ReplaceAll(body, "{origin}", "http://"+r.Host))
	}
}

func TestUnitAChannelIsReadWithItsThreadsAndCards(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/v1.0/teams/team/channels/{id}/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.0/teams/team/channels/19:c/messages" {
			t.Errorf("Graph is asked for %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer for https://graph.microsoft.com/.default" {
			t.Errorf("Graph is asked with %q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("page") == "2" {
			say(200, `{"value":[{"id":"99","messageType":"message","body":{"content":"oldest"}}]}`)(w, r)
			return
		}
		if r.URL.Query().Get("$expand") != "replies" {
			t.Errorf("Graph is asked for %s", r.URL.RawQuery)
		}
		say(200, `{"@odata.nextLink":"{origin}/v1.0/teams/team/channels/19:c/messages?page=2","value":[
			{"id":"103","messageType":"systemEventMessage","body":{"content":"a channel was made"}},
			{"id":"102","messageType":"message","deletedDateTime":"2026-12-31T01:00:00Z","body":{"content":"deleted"}},
			{"id":"100","messageType":"message","lastEditedDateTime":"2026-12-31T01:00:00Z","body":{"content":"<attachment id=\"1\"></attachment>"},
			 "attachments":[{"id":"1","content":"{\"type\":\"AdaptiveCard\",\"text\":\"FINISHED\"}"},{"id":"2","content":"no card"}],
			 "replies":[{"id":"101","replyToId":"100","messageType":"message","body":{"content":"a reply"}}]}]}`)(w, r)
	})
	got, err := reach(t, r).Messages(t.Context(), "19:c")
	if err != nil || len(got) != 3 {
		t.Fatalf("Messages = %+v, %v", got, err)
	}
	if got[0].ID != "99" || got[0].Edited || got[1].ID != "100" || !got[1].Edited || got[1].Thread != "" || got[2].ID != "101" || got[2].Thread != "100" {
		t.Errorf("Messages = %+v", got)
	}
	if body := string(got[1].Body); !strings.Contains(body, `"cards":[{"type":"AdaptiveCard","text":"FINISHED"}]`) || strings.Contains(body, "no card") {
		t.Errorf("the card is %s", body)
	}
}

func TestUnitARefusalOfGraphsKeepsItsCodeAndMessage(t *testing.T) {
	c := reach(t, say(403, `{"error":{"code":"Forbidden","message":"Missing role permissions."}}`))
	ctx := t.Context()
	_, licence := c.Unlicensed(ctx)
	_, installed := c.Installed(ctx)
	_, channels := c.Channels(ctx)
	_, made := c.CreateChannel(ctx, "fresh")
	_, messages := c.Messages(ctx, "19:c")
	for doing, err := range map[string]error{
		"list the organisation's subscriptions": licence, "list the apps of the team": installed, "add the app to the team": c.Install(ctx),
		"list the channels of the team": channels, "create a channel": made, "delete a channel": c.DeleteChannel(ctx, "19:c"),
		"read the messages of the channel": messages,
	} {
		if !msgraph.Refused(err, 404, 403) || msgraph.Refused(err, 404) || err.Error() != "Microsoft Graph answered 403 Forbidden to "+doing+": Missing role permissions." {
			t.Errorf("%s: %v", doing, err)
		}
	}
	if err := c.Uninstall(ctx); !msgraph.Refused(err, 403) {
		t.Errorf("Uninstall = %v", err)
	}
	c, err := msgraph.New(credential{errSignIn}, msgraph.Origin, "team", "app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Channels(ctx); !errors.Is(err, errSignIn) || msgraph.Refused(err, 403) || !strings.Contains(err.Error(), "list the channels of the team") {
		t.Errorf("without a sign-in: %v", err)
	}
	if _, err := msgraph.New(credential{}, "://", "team", "app"); err == nil {
		t.Error("an address that is none is taken")
	}
}

func TestUnitATeamIsChangedAsTheBotsApp(t *testing.T) {
	var got []string
	in := false
	r := chi.NewRouter()
	r.Get("/v1.0/subscribedSkus", say(200, `{"value":[{"capabilityStatus":"Enabled","consumedUnits":1,"servicePlans":[{"servicePlanName":"TEAMS1"}]}]}`))
	r.Route("/v1.0/teams/team", func(r chi.Router) {
		r.Get("/installedApps", func(w http.ResponseWriter, r *http.Request) {
			if in {
				say(200, `{"value":[{"id":"i","teamsApp":{"id":"app"}}]}`)(w, r)
				return
			}
			say(200, `{"value":[]}`)(w, r)
		})
		r.Post("/installedApps", func(w http.ResponseWriter, _ *http.Request) { in = true; w.WriteHeader(201) })
		r.Delete("/installedApps/i", func(w http.ResponseWriter, _ *http.Request) { in = false; w.WriteHeader(204) })
		r.Get("/channels", say(200, `{"value":[{"id":"19:g","displayName":"General"}]}`))
		r.Post("/channels", say(201, `{"id":"19:c","displayName":"fresh"}`))
		r.Delete("/channels/{id}", func(w http.ResponseWriter, r *http.Request) { got = append(got, r.URL.Path); w.WriteHeader(204) })
	})
	c, ctx := reach(t, r), t.Context()
	if why, err := c.Unlicensed(ctx); why != "" || err != nil {
		t.Errorf("Unlicensed = %q, %v", why, err)
	}
	for _, change := range []struct {
		do   func(context.Context) error
		want bool
	}{{c.Uninstall, false}, {c.Install, true}, {c.Uninstall, false}} {
		if err := change.do(ctx); err != nil {
			t.Error(err)
		}
		if there, err := c.Installed(ctx); there != change.want || err != nil {
			t.Errorf("Installed = %t, %v, want %t", there, err, change.want)
		}
	}
	if all, err := c.Channels(ctx); err != nil || len(all) != 1 || all[0] != (msgraph.Channel{ID: "19:g", Name: "General"}) {
		t.Errorf("Channels = %+v, %v", all, err)
	}
	if id, err := c.CreateChannel(ctx, "fresh"); err != nil || id != "19:c" {
		t.Errorf("CreateChannel = %q, %v", id, err)
	}
	if err := c.DeleteChannel(ctx, "19:c"); err != nil || len(got) != 1 || got[0] != "/v1.0/teams/team/channels/19:c" {
		t.Errorf("DeleteChannel = %v of %q", err, got)
	}
}
