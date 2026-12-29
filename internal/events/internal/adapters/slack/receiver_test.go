package slack_test

import (
	"context"
	"crypto/fips140"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/test/slackapi"
)

var errDown = errors.New("the database is down")

type removal struct {
	app, team string
	at        time.Time
}

// apps are the apps one and two, each with a secret of its own.
type apps struct {
	removed    []removal
	inbound    error
	disconnect error
}

func (a *apps) Inbound(_ context.Context, id string) (connecting.App, bool, error) {
	ok := id == "one" || id == "two"
	return connecting.App{ID: id, Credentials: connecting.Credentials{SigningSecret: crypt.NewValue([]byte("signing-secret-of-" + id))}}, ok && a.inbound == nil, a.inbound
}

func (a *apps) Removed(_ context.Context, app, team string, at time.Time) error {
	a.removed = append(a.removed, removal{app, team, at})
	return a.disconnect
}

func receiver(a *apps, now time.Time) http.Handler {
	r := chi.NewRouter()
	r.Method(http.MethodPost, connecting.InboundPattern, slack.NewReceiver(slack.ReceiverDeps{Apps: a, Now: func() time.Time { return now }}))
	return r
}

func send(t *testing.T, h http.Handler, app, secret, contentType, body string, at time.Time) *httptest.ResponseRecorder {
	t.Helper()
	r, err := slackapi.Signed(t.Context(), "/webhooks/slack/"+app, secret, contentType, []byte(body), at)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const uninstalled = `{"type":"event_callback","team_id":"T1","event_time":1800000000,"event":{"type":"app_uninstalled"}}`

func TestUnitOnlyTheAppItselfEndsItsConnection(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for name, tc := range map[string]struct {
		app, secret string
		at          time.Time
		want        int
	}{
		"signed by the app":       {"one", "signing-secret-of-one", now, http.StatusOK},
		"signed by another app":   {"one", "signing-secret-of-two", now, http.StatusUnauthorized},
		"ten minutes old":         {"one", "signing-secret-of-one", now.Add(-10 * time.Minute), http.StatusUnauthorized},
		"an app nobody has":       {"none", "signing-secret-of-none", now, http.StatusUnauthorized},
		"signed with no secret":   {"one", "", now, http.StatusUnauthorized},
		"another app's own event": {"two", "signing-secret-of-two", now, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.secret == "" && fips140.Enforced() {
				t.Skip("nobody can sign with an empty key in this mode")
			}
			a := &apps{}
			w := send(t, receiver(a, now), tc.app, tc.secret, slackapi.JSON, uninstalled, tc.at)
			if w.Code != tc.want {
				t.Errorf("answered %d, want %d", w.Code, tc.want)
			}
			if tc.want != http.StatusOK && (len(a.removed) != 0 || w.Body.Len() != 0) {
				t.Errorf("a refused request did %+v and answered %q", a.removed, w.Body)
			}
			if tc.want == http.StatusOK && (len(a.removed) != 1 || a.removed[0] != removal{tc.app, "T1", now}) {
				t.Errorf("the event did %+v", a.removed)
			}
		})
	}
}

func TestUnitAnUnsignedBodyIsNotParsed(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h := receiver(&apps{}, now)
	// A body that does not decode answers 400 once its signature is right,
	// so the refusal of an unsigned one comes from before that.
	if w := send(t, h, "one", "signing-secret-of-one", slackapi.JSON, "{", now); w.Code != http.StatusBadRequest {
		t.Errorf("a signed body that is no JSON: %d", w.Code)
	}
	if w := send(t, h, "one", "some-other-signing-secret", slackapi.JSON, "{", now); w.Code != http.StatusUnauthorized {
		t.Errorf("an unsigned body that is no JSON: %d", w.Code)
	}
}

func TestUnitTheEventsSlackSends(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for name, tc := range map[string]struct {
		body    string
		removed int
		answer  string
	}{
		"a bot's token revoked":  {`{"type":"event_callback","team_id":"T1","event_time":1800000000,"event":{"type":"tokens_revoked","tokens":{"bot":["U1"]}}}`, 1, ""},
		"a user's token revoked": {`{"type":"event_callback","team_id":"T1","event_time":1800000000,"event":{"type":"tokens_revoked","tokens":{"oauth":["U1"],"bot":[]}}}`, 0, ""},
		"another event":          {`{"type":"event_callback","team_id":"T1","event":{"type":"app_mention"}}`, 0, ""},
		"another type":           {`{"type":"app_rate_limited"}`, 0, ""},
		"the address's check":    {`{"type":"url_verification","challenge":"a challenge"}`, 0, "a challenge"},
	} {
		t.Run(name, func(t *testing.T) {
			a := &apps{}
			w := send(t, receiver(a, now), "one", "signing-secret-of-one", slackapi.JSON+"; charset=utf-8", tc.body, now)
			if w.Code != http.StatusOK || w.Body.String() != tc.answer || len(a.removed) != tc.removed {
				t.Errorf("answered %d %q after %+v", w.Code, w.Body, a.removed)
			}
			if w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
				t.Errorf("answered with %v", w.Header())
			}
		})
	}
}

func TestUnitSlackIsAskedToRepeatWhatWasNotKept(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for name, a := range map[string]*apps{"no app can be read": {inbound: errDown}, "the connection stays": {disconnect: errDown}} {
		if w := send(t, receiver(a, now), "one", "signing-secret-of-one", slackapi.JSON, uninstalled, now); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := send(t, receiver(&apps{}, now), "one", "signing-secret-of-one", slackapi.JSON, strings.Repeat("x", 1<<20+1), now); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the bound: %d", w.Code)
	}
}
