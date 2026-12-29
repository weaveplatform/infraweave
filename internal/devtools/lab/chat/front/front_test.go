package front_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/front"
)

// handler is a front of a server that answers status and keeps the last
// request it got.
func handler(t *testing.T, status int) (*front.Front, *http.Request) {
	t.Helper()
	last := &http.Request{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*last = *r.Clone(r.Context())
		last.Body = io.NopCloser(strings.NewReader(string(body)))
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return front.New(u, func(context.Context) (string, error) { return "the-token", nil }), last
}

func ask(t *testing.T, f *front.Front, method, path, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	f.Handler().ServeHTTP(w, r)
	return w
}

func TestUnitOnlyWhatAServiceNeedsIsPublic(t *testing.T) {
	f, last := handler(t, http.StatusOK)
	for _, path := range []string{"/", "/api/v1/stacks", "/webhooks/github/a", "/slack_oauth/more"} {
		if got := ask(t, f, http.MethodGet, path, "", "").Code; got != http.StatusNotFound {
			t.Errorf("GET %s answered %d", path, got)
		}
	}
	if last.Method != "" {
		t.Errorf("the server got %s %s", last.Method, last.URL)
	}
}

func TestUnitTheReturnFromSlackCarriesTheTokenAndNothingElseDoes(t *testing.T) {
	f, last := handler(t, http.StatusOK)
	if got := ask(t, f, http.MethodGet, "/slack_oauth?code=c&state=s", "", "").Code; got != http.StatusOK {
		t.Fatalf("answered %d", got)
	}
	if last.Header.Get("Authorization") != "Bearer the-token" || last.URL.RawQuery != "code=c&state=s" {
		t.Errorf("the server got %v %s", last.Header, last.URL)
	}
	ask(t, f, http.MethodPost, "/webhooks/slack/a", "application/json", `{}`)
	if last.Header.Get("Authorization") != "" {
		t.Error("an event carries the token")
	}
	if got := f.Requests(); len(got) != 1 {
		t.Errorf("the requests are %v", got)
	}
}

func TestUnitARefusedTokenIsAGatewayFailure(t *testing.T) {
	f := front.New(&url.URL{Scheme: "http", Host: "127.0.0.1:1"}, func(context.Context) (string, error) { return "", errors.New("no") })
	if got := ask(t, f, http.MethodGet, "/slack_oauth", "", "").Code; got != http.StatusBadGateway {
		t.Errorf("answered %d", got)
	}
	if got := ask(t, f, http.MethodPost, "/webhooks/slack/a", "application/json", "{}").Code; got != http.StatusBadGateway || len(f.Requests()) != 0 {
		t.Errorf("a server that is away answered %d, %v", got, f.Requests())
	}
}

func TestUnitABodyThatIsTooLargeIsRefused(t *testing.T) {
	f, _ := handler(t, http.StatusOK)
	if got := ask(t, f, http.MethodPost, "/webhooks/slack/a", "application/json", strings.Repeat("a", 5<<20)).Code; got != http.StatusBadRequest {
		t.Errorf("answered %d", got)
	}
}

func TestUnitRequestsAreReadAsTheServicesSendThem(t *testing.T) {
	const form, json = "application/x-www-form-urlencoded", "application/json; charset=utf-8"
	payload := url.Values{"payload": {`{"channel":{"id":"C1"},"actions":[{"action_id":"run.confirm","value":"x"}]}`}}.Encode()
	for name, tc := range map[string]struct {
		path, contentType, body string
		want                    front.Request
	}{
		"a verification":      {"slack", json, `{"type":"url_verification","challenge":"c"}`, front.Request{Kind: front.Verification}},
		"an event":            {"slack", json, `{"type":"event_callback"}`, front.Request{Kind: front.Event}},
		"a command":           {"slack", form, "command=%2Finfraweave&text=+Subscribe+infra&channel_id=C1", front.Request{Kind: front.Command, Word: "subscribe", Channel: "C1"}},
		"a bare command":      {"slack", form, "command=%2Finfraweave&channel_id=C1", front.Request{Kind: front.Command, Channel: "C1"}},
		"a button":            {"slack", form, payload, front.Request{Kind: front.Press, Word: "run.confirm", Channel: "C1"}},
		"a payload of no use": {"slack", form, "payload=%7B%7D", front.Request{Kind: front.Event}},
		"no form":             {"slack", form, "%zz", front.Request{Kind: front.Event}},
		"a mention": {
			"teams", json, `{"type":"message","text":"<p><at id=\"0\">infraweave</at>&nbsp;<b>subscribe</b> infra</p>","conversation":{"id":"19:a@thread.tacv2;messageid=1"}}`,
			front.Request{Kind: front.Command, Word: "subscribe", Channel: "19:a@thread.tacv2"},
		},
		"a card's button": {
			"teams", json, `{"type":"invoke","name":"adaptiveCard/action","value":{"action":{"verb":"run.discard"}},"conversation":{"id":"19:a@thread.tacv2;messageid=1"}}`,
			front.Request{Kind: front.Press, Word: "run.discard", Channel: "19:a@thread.tacv2"},
		},
		"an update":   {"teams", json, `{"type":"conversationUpdate"}`, front.Request{Kind: front.Event}},
		"no activity": {"teams", json, `x`, front.Request{Kind: front.Event}},
	} {
		t.Run(name, func(t *testing.T) {
			f, last := handler(t, http.StatusAccepted)
			ask(t, f, http.MethodPost, "/webhooks/"+tc.path+"/a", tc.contentType, tc.body)
			tc.want.Status = http.StatusAccepted
			if got := f.Requests(); !slices.Equal(got, []front.Request{tc.want}) {
				t.Errorf("read %+v", got)
			}
			if body, _ := io.ReadAll(last.Body); string(body) != tc.body {
				t.Errorf("the server got %q", body)
			}
		})
	}
}

// away is a server without a network, which a test under synctest needs.
type away struct{}

func (away) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
}

func TestUnitOnlyTheNextButtonIsHeldAndIsKnownMeanwhile(t *testing.T) {
	press := `{"type":"invoke","value":{"action":{"verb":"run.discard"}}}`
	synctest.Test(t, func(t *testing.T) {
		f := front.New(&url.URL{Scheme: "http", Host: "server"}, nil)
		f.Transport = away{}
		f.Hold(15 * time.Second)
		began := time.Now()
		ask(t, f, http.MethodPost, "/webhooks/teams/a", "application/json", `{"type":"message"}`)
		if took := time.Since(began); took != 0 {
			t.Errorf("a command took %s", took)
		}
		done := make(chan struct{})
		go func() {
			ask(t, f, http.MethodPost, "/webhooks/teams/a", "application/json", press)
			close(done)
		}()
		synctest.Wait()
		if got := f.Requests(); len(got) != 2 || got[1].Word != "run.discard" {
			t.Errorf("while the answer is held the requests are %+v", got)
		}
		<-done
		if took := time.Since(began); took != 15*time.Second {
			t.Errorf("the button took %s", took)
		}
		ask(t, f, http.MethodPost, "/webhooks/teams/a", "application/json", press)
		if took := time.Since(began); took != 15*time.Second {
			t.Errorf("the second button ended after %s", took)
		}

		f.Hold(time.Minute)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/webhooks/teams/a", strings.NewReader(press))
		f.Handler().ServeHTTP(httptest.NewRecorder(), r)
		if took := time.Since(began); took != 16*time.Second {
			t.Errorf("a button whose service hung up ended after %s", took)
		}
	})
}
