package slackapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// App is a Slack app the fake knows.
type App struct{ ClientID, ClientSecret, SigningSecret string }

// Team is a workspace. Token is what the exchange of its code answers.
type Team struct{ ID, Name, Token string }

// Message is one message of a channel. Edits counts how often it was
// changed, and Body is what the last call sent. A bot's message has its Token
// and a person's has its User.
type Message struct {
	Token, User, Channel, Timestamp, Thread string
	Edits                                   int
	Body                                    json.RawMessage
	// gone is a message deleted while its thread has replies.
	gone bool
	// joined is Slack's own note that User joined the channel.
	joined bool
}

// Answer is what was sent to a command's or a button's own address.
type Answer struct {
	Path string
	Body json.RawMessage
}

// Failure is a scripted answer: an HTTP status with the seconds to wait, or
// Slack's error with its details.
type Failure struct {
	Status     int
	RetryAfter int
	Error      string
	Details    []string
}

// Server is the fake.
type Server struct {
	server *http.Server
	// URL is the address of the web API and of the answers' host.
	URL string

	mu       sync.Mutex
	apps     []App
	codes    map[string]Team
	channels map[string]string
	users    map[string]json.RawMessage
	failures map[string][]Failure
	messages []Message
	answers  []Answer
	bots     []Bot
	left     map[string]bool
	calls    []string
	next     int
}

// New starts a fake with apps.
func New(ctx context.Context, apps ...App) (*Server, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for Slack: %w", err)
	}
	s := &Server{
		URL: "http://" + l.Addr().String(), apps: apps, codes: map[string]Team{}, channels: map[string]string{},
		users: map[string]json.RawMessage{}, failures: map[string][]Failure{},
		left: map[string]bool{},
	}
	r := chi.NewRouter()
	r.Post("/api/{method}", s.api)
	r.Post("/commands/*", s.answer)
	r.Post("/actions/*", s.answer)
	s.server = &http.Server{Handler: r, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.server.Serve(l) }()
	return s, nil
}

// Close stops the fake.
func (s *Server) Close() error { return s.server.Close() } //nolint:wrapcheck // the listener names itself

// Accept makes code what an admin of team accepted an app with.
func (s *Server) Accept(code string, team Team) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.codes[code] = team
}

// Channel adds a channel the app can see.
func (s *Server) Channel(id, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels[id] = name
}

// RemoveChannel deletes a channel, or takes the app out of a private one.
func (s *Server) RemoveChannel(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.channels, id)
}

// User adds a person as users.info describes them.
func (s *Server) User(id string, user json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[id] = user
}

// Fail makes the next calls of method answer failures, one each.
func (s *Server) Fail(method string, failures ...Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[method] = append(s.failures[method], failures...)
}

// Messages are the messages of channel, oldest first.
func (s *Server) Messages(channel string) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.messages), func(m Message) bool { return m.Channel != channel })
}

// Answers are what commands and buttons were answered at their own address.
func (s *Server) Answers() []Answer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.answers)
}

// Calls are the methods that were called, in order.
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func refuse(w http.ResponseWriter, code string, details ...string) {
	reply(w, map[string]any{"ok": false, "error": code, "response_metadata": map[string]any{"messages": details}})
}

func reply(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Server) failure(method string) (Failure, bool) {
	waiting := s.failures[method]
	if len(waiting) == 0 {
		return Failure{}, false
	}
	s.failures[method] = waiting[1:]
	return waiting[0], true
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	method := chi.URLParam(r, "method")
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, method)
	if f, ok := s.failure(method); ok {
		if f.Status != 0 {
			if f.RetryAfter > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(f.RetryAfter))
			}
			w.WriteHeader(f.Status)
			return
		}
		refuse(w, f.Error, f.Details...)
		return
	}
	if method == "oauth.v2.access" {
		s.exchange(w, r, body)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		refuse(w, "not_authed")
		return
	}
	if len(s.bots) > 0 && s.bot(token).User == "" {
		refuse(w, "invalid_auth")
		return
	}
	switch method {
	case "chat.postMessage", "chat.update":
		s.message(w, method == "chat.update", token, body)
	case "auth.test":
		s.identity(w, token)
	case "conversations.history", "conversations.replies":
		s.read(w, body, method == "conversations.replies")
	case "chat.delete":
		s.remove(w, token, body)
	case "conversations.info":
		s.channel(w, body)
	case "users.info":
		s.user(w, body)
	default:
		refuse(w, "unknown_method")
	}
}

func (s *Server) exchange(w http.ResponseWriter, r *http.Request, body []byte) {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		refuse(w, "invalid_form_data")
		return
	}
	id, secret, _ := r.BasicAuth()
	if !slices.ContainsFunc(s.apps, func(a App) bool { return a.ClientID == id && a.ClientSecret == secret }) {
		refuse(w, "bad_client_secret")
		return
	}
	team, ok := s.codes[form.Get("code")]
	if !ok {
		refuse(w, "invalid_code")
		return
	}
	delete(s.codes, form.Get("code"))
	out := map[string]any{"ok": true, "access_token": team.Token, "token_type": "bot", "team": nil}
	if team.ID != "" {
		out["team"] = map[string]any{"id": team.ID, "name": team.Name}
	}
	reply(w, out)
}

func (s *Server) message(w http.ResponseWriter, edit bool, token string, body []byte) {
	//nolint:tagliatelle // Slack's names
	var in struct {
		Channel  string `json:"channel"`
		TS       string `json:"ts"`
		ThreadTS string `json:"thread_ts"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		refuse(w, "invalid_json")
		return
	}
	if _, ok := s.channels[in.Channel]; !ok {
		refuse(w, "channel_not_found")
		return
	}
	if edit {
		i := slices.IndexFunc(s.messages, func(m Message) bool { return m.Channel == in.Channel && m.Timestamp == in.TS && m.Token == token })
		if i < 0 {
			refuse(w, "message_not_found")
			return
		}
		s.messages[i].Edits++
		s.messages[i].Body = body
	} else {
		in.TS = s.stamp()
		s.messages = append(s.messages, Message{Token: token, Channel: in.Channel, Timestamp: in.TS, Thread: in.ThreadTS, Body: body})
	}
	reply(w, map[string]any{"ok": true, "channel": in.Channel, "ts": in.TS})
}

func (s *Server) channel(w http.ResponseWriter, body []byte) {
	form, _ := url.ParseQuery(string(body)) //nolint:errcheck // a form that is none has no channel
	name, ok := s.channels[form.Get("channel")]
	if !ok {
		refuse(w, "channel_not_found")
		return
	}
	reply(w, map[string]any{"ok": true, "channel": map[string]any{"id": form.Get("channel"), "name": name, "is_member": !s.left[form.Get("channel")]}})
}

func (s *Server) user(w http.ResponseWriter, body []byte) {
	form, _ := url.ParseQuery(string(body)) //nolint:errcheck // as above
	user, ok := s.users[form.Get("user")]
	if !ok {
		refuse(w, "user_not_found")
		return
	}
	reply(w, map[string]any{"ok": true, "user": user})
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.failure("answer"); ok && f.Status != 0 {
		w.WriteHeader(f.Status)
		return
	}
	s.answers = append(s.answers, Answer{Path: r.URL.Path, Body: body})
	_, _ = io.WriteString(w, "ok")
}
