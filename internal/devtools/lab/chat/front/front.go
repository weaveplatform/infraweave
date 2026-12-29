package front

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// Kind is what a request of a service is.
type Kind string

// The kinds of requests. A Verification is Slack asking whether the address
// is infraweave's, and an Event is anything a service tells without anybody
// asking for something, such as the removal of the app.
const (
	Verification Kind = "verification"
	Command      Kind = "command"
	Press        Kind = "press"
	Event        Kind = "event"
)

// Request is one request of a service and the server's answer to it.
type Request struct {
	Kind Kind
	// Word is a command's first word, such as subscribe, or the button.
	Word string
	// Channel is the channel it came from, "" for most events.
	Channel string
	Status  int
}

// maxBody is above the largest request the server accepts, so that the
// server is what refuses one.
const maxBody = 4 << 20

// Front passes a service's requests on to the server.
type Front struct {
	// Transport reaches the server; nil is the default one.
	Transport http.RoundTripper

	target *url.URL
	token  func(context.Context) (string, error)

	mu   sync.Mutex
	seen []Request
	hold time.Duration
}

// New is a Front of the server at target. token answers the API token that
// the return from Slack is passed on with.
func New(target *url.URL, token func(context.Context) (string, error)) *Front {
	return &Front{target: target, token: token}
}

// Hold keeps back the answer to the next button for d. The server has done
// what the button asked by then.
func (f *Front) Hold(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hold = d
}

// Requests are the requests so far that the server answered, in order.
func (f *Front) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

type requestKey struct{}

// Handler serves the public address.
func (f *Front) Handler() http.Handler {
	proxy := &httputil.ReverseProxy{
		Transport:      f.Transport,
		Rewrite:        func(r *httputil.ProxyRequest) { r.SetURL(f.target) },
		ModifyResponse: f.answered,
		ErrorHandler:   func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	}
	mux := chi.NewRouter()
	mux.Get("/slack_oauth", func(w http.ResponseWriter, r *http.Request) {
		token, err := f.token(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		r.Header.Set("Authorization", "Bearer "+token)
		proxy.ServeHTTP(w, r)
	})
	inbound := func(read func(*http.Request, []byte) Request) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, read(r, body))))
		}
	}
	mux.Post("/webhooks/slack/{app}", inbound(slack))
	mux.Post("/webhooks/teams/{app}", inbound(teams))
	return mux
}

// answered keeps the request that res answers, and holds the answer back when
// Hold asked for it. The request is kept first, so that whoever waits for a
// button learns of it while the service still waits.
func (f *Front) answered(res *http.Response) error {
	r, ok := res.Request.Context().Value(requestKey{}).(Request)
	if !ok {
		return nil
	}
	r.Status = res.StatusCode
	f.mu.Lock()
	f.seen = append(f.seen, r)
	var hold time.Duration
	if r.Kind == Press {
		hold, f.hold = f.hold, 0
	}
	f.mu.Unlock()
	if hold > 0 {
		t := time.NewTimer(hold)
		defer t.Stop()
		select {
		case <-t.C:
		case <-res.Request.Context().Done():
		}
	}
	return nil
}

// slack reads a request of Slack: a form for a command, a form with a payload
// for a button, and JSON for the rest.
//
// ref: https://docs.slack.dev/interactivity/handling-user-interaction
func slack(r *http.Request, body []byte) Request {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(body, &in) == nil && in.Type == "url_verification" {
			return Request{Kind: Verification}
		}
		return Request{Kind: Event}
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return Request{Kind: Event}
	}
	if payload := form.Get("payload"); payload != "" {
		var in struct {
			Channel struct {
				ID string `json:"id"`
			} `json:"channel"`
			Actions []struct {
				ID string `json:"action_id"` //nolint:tagliatelle // Slack's name
			} `json:"actions"`
		}
		if json.Unmarshal([]byte(payload), &in) != nil || len(in.Actions) == 0 {
			return Request{Kind: Event}
		}
		return Request{Kind: Press, Word: in.Actions[0].ID, Channel: in.Channel.ID}
	}
	return Request{Kind: Command, Word: first(form.Get("text")), Channel: form.Get("channel_id")}
}

// markup is what Teams puts around and between the words of a message: the
// mention of the bot with its name, other tags, and hard spaces.
var markup = regexp.MustCompile(`(?s)<at[^>]*>.*?</at>|<[^>]*>|&nbsp;`)

// teams reads an activity of Teams. The conversation's ID names the channel
// and, after a semicolon, the message whose thread it is in.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/bots/build-conversational-capability
func teams(_ *http.Request, body []byte) Request {
	var in struct {
		Type         string `json:"type"`
		Text         string `json:"text"`
		Conversation struct {
			ID string `json:"id"`
		} `json:"conversation"`
		Value struct {
			Action struct {
				Verb string `json:"verb"`
			} `json:"action"`
		} `json:"value"`
	}
	if json.Unmarshal(body, &in) != nil {
		return Request{Kind: Event}
	}
	channel, _, _ := strings.Cut(in.Conversation.ID, ";")
	switch in.Type {
	case "message":
		return Request{Kind: Command, Word: first(markup.ReplaceAllString(in.Text, " ")), Channel: channel}
	case "invoke":
		return Request{Kind: Press, Word: in.Value.Action.Verb, Channel: channel}
	}
	return Request{Kind: Event}
}

func first(text string) string {
	if words := strings.Fields(text); len(words) > 0 {
		return strings.ToLower(words[0])
	}
	return ""
}
