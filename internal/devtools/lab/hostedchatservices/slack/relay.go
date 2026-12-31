package slack

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

// forwarded are the methods infraweave calls with a workspace's token.
var forwarded = []string{"chat.postMessage", "chat.update", "conversations.info", "users.info"}

// readInterval spaces the reads of the channel, of which Slack takes about
// fifty a minute.
//
// ref: https://docs.slack.dev/reference/methods/conversations.history
const readInterval = 1500 * time.Millisecond

// bodyLimit bounds a request's body, which holds one message.
const bodyLimit = 1 << 20

// relay stands between a run and Slack. standIn is the token the run's
// server holds, which only this relay takes.
type relay struct {
	client  client
	target  hostedchatservices.Target
	standIn string

	mu      sync.Mutex
	answers []chatlive.Answer
	// reading admits one read at a time, and read is when the last began.
	reading sync.Mutex
	read    time.Time
}

// Open returns the relay, for the channel is there already. The relay answers
// the exchange of an account's code itself, with a token made
// for the run; forwards what infraweave calls with that token to Slack with
// the app's own; keeps what infraweave sends to the answers' address; and
// reads the channel for the gherkin feature scenarios. Slack is never told the
// account's client secret, and no answer carries the app's token.
func (s Service) Open(_ context.Context, h hostedchatservices.Host, t hostedchatservices.Target) (hostedchatservices.Session, error) {
	b := make([]byte, 24)
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(b)
	r := &relay{client: s.client(h), target: t, standIn: "xoxb-run-" + hex.EncodeToString(b)}
	h.Secret(r.standIn)
	m := chi.NewRouter()
	m.Post("/api/oauth.v2.access", r.exchange)
	m.Post("/api/{method}", r.forward)
	m.Post(chatlive.AnswerPrefix+"*", r.keep)
	m.Get(chatlive.WorkspacePath, func(w http.ResponseWriter, _ *http.Request) { answer(w, http.StatusOK, t.Workspace) })
	m.Get(chatlive.MessagesPath, r.messages)
	m.Get(chatlive.AnswersPath, func(w http.ResponseWriter, _ *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		answer(w, http.StatusOK, append([]chatlive.Answer{}, r.answers...))
	})
	return hostedchatservices.Session{Relay: m}, nil
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func refuse(w http.ResponseWriter, status int, code string) {
	answer(w, status, map[string]any{"ok": false, "error": code})
}

func (r *relay) exchange(w http.ResponseWriter, req *http.Request) {
	if id, secret, ok := req.BasicAuth(); !ok || id == "" || secret == "" {
		refuse(w, http.StatusOK, "bad_client_secret")
		return
	}
	answer(w, http.StatusOK, map[string]any{
		"ok": true, "access_token": r.standIn, "token_type": "bot", "scope": strings.Join(chatlive.SlackScopes(), ","), "team": r.target.Workspace,
	})
}

func (r *relay) forward(w http.ResponseWriter, req *http.Request) {
	method := chi.URLParam(req, "method")
	if !slices.Contains(forwarded, method) {
		refuse(w, http.StatusForbidden, "unknown_method")
		return
	}
	if req.Header.Get("Authorization") != "Bearer "+r.standIn {
		refuse(w, http.StatusOK, "invalid_auth")
		return
	}
	sent, err := io.ReadAll(http.MaxBytesReader(w, req.Body, bodyLimit))
	if err != nil {
		http.Error(w, "the request cannot be read", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), callBound)
	defer cancel()
	resp, err := r.client.send(ctx, method, req.Header.Get("Content-Type"), bytes.NewReader(sent))
	if err != nil {
		http.Error(w, "the relay could not reach Slack", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, answerLimit))
	if err != nil {
		http.Error(w, "the relay could not read Slack's answer", http.StatusBadGateway)
		return
	}
	for _, name := range []string{"Content-Type", "Retry-After"} {
		if value := resp.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(bytes.ReplaceAll(body, []byte(r.client.token), []byte("[redacted]"))) //nolint:gosec // Slack's own JSON, to the run's server
}

func (r *relay) keep(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, bodyLimit))
	if err != nil {
		http.Error(w, "the answer cannot be read", http.StatusBadRequest)
		return
	}
	if !json.Valid(body) {
		body, _ = json.Marshal(string(body)) //nolint:errchkjson // a string always encodes
	}
	r.mu.Lock()
	r.answers = append(r.answers, chatlive.Answer{Path: req.URL.Path, Body: body})
	r.mu.Unlock()
	_, _ = io.WriteString(w, "ok")
}

func (r *relay) messages(w http.ResponseWriter, req *http.Request) {
	r.reading.Lock()
	defer r.reading.Unlock()
	h := r.client.h
	if wait := readInterval - h.Now().Sub(r.read); !r.read.IsZero() && wait > 0 {
		if err := h.Wait(req.Context(), wait); err != nil {
			return
		}
	}
	r.read = h.Now()
	all, err := r.client.own(req.Context(), r.target.Channel, r.app())
	if err != nil {
		http.Error(w, strings.ReplaceAll(err.Error(), r.client.token, "[redacted]"), http.StatusBadGateway)
		return
	}
	answer(w, http.StatusOK, shown(all))
}

// app is the run's app as Check found it.
func (r *relay) app() identity {
	var app identity
	for _, i := range r.target.Identifiers {
		switch i.Key {
		case appUser:
			app.UserID = i.Value
		case appBot:
			app.BotID = i.Value
		}
	}
	return app
}
