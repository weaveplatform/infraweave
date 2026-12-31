package teamsapi

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/go-chi/chi/v5"
)

// App is a bot the fake knows, registered in one tenant.
type App struct{ Tenant, ID, Secret string }

// Place is a channel. Teams names the first channel of a team null.
type Place struct {
	ID   string
	Name *string
}

// Team is a team of a tenant and the bots that were added to it.
type Team struct {
	Tenant, ID, Name string
	Channels         []Place
	Bots             []string
}

// Message is one message of a channel. Root is the message it replies to and
// Recipient the only one who sees it, both "" for most. Edits counts how often
// it was changed, and Body is what the last call sent.
type Message struct {
	App, Channel, ID, Root, Recipient string
	Edits                             int
	Body                              json.RawMessage
}

// Shown is the text of the message as Teams shows it: a plain text loses its
// line breaks, and XML has them as <br>.
func (m Message) Shown() string {
	//nolint:tagliatelle // Microsoft's names
	var in struct {
		Text   string `json:"text"`
		Format string `json:"textFormat"`
	}
	if json.Unmarshal(m.Body, &in) != nil {
		return ""
	}
	switch in.Format {
	case "plain":
		return strings.ReplaceAll(in.Text, "\n", " ")
	case "xml":
		return html.UnescapeString(strings.ReplaceAll(strings.ReplaceAll(in.Text, "\n", " "), "<br>", "\n"))
	}
	return in.Text
}

// Failure is a scripted answer: a status with Microsoft's code and message, and
// the Retry-After it says.
type Failure struct {
	Status              int
	RetryAfter          string
	Code, Message, Body string
}

// Operations that Fail takes and Calls names.
const (
	Login    = "login"
	Keys     = "keys"
	Post     = "post"
	Edit     = "edit"
	Reply    = "reply"
	Private  = "private"
	Member   = "member"
	TeamRead = "team"
	Channels = "channels"
)

// MaxMessage is the size of the largest message, in bytes of UTF-16.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/format-your-bot-messages
const MaxMessage = 100 << 10

// Server is the fake.
type Server struct {
	server *http.Server
	// URL is the origin of the login and of the signing keys.
	URL string

	mu       sync.Mutex
	apps     []App
	keys     []key
	teams    []Team
	members  map[string]json.RawMessage
	tokens   map[string]App
	life     time.Duration
	failures map[string][]Failure
	messages []Message
	calls    []string
	next     int
}

// New starts a fake with apps.
func New(ctx context.Context, apps ...App) (*Server, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for Microsoft: %w", err)
	}
	s := &Server{
		URL: "http://" + l.Addr().String(), apps: apps, members: map[string]json.RawMessage{}, tokens: map[string]App{},
		life: time.Hour, failures: map[string][]Failure{},
	}
	if err := s.AddKey(FirstKey, Channel); err != nil {
		_ = l.Close()
		return nil, err
	}
	r := chi.NewRouter()
	r.Get("/v1/.well-known/openidconfiguration", s.metadata)
	r.Get("/v1/.well-known/keys", s.publish)
	r.Post("/{tenant}/oauth2/v2.0/token", s.login)
	r.Route("/teams/v3", func(r chi.Router) {
		r.Get("/teams/{team}", s.asked(TeamRead, s.team))
		r.Get("/teams/{team}/conversations", s.asked(Channels, s.channels))
		r.Post("/conversations/{channel}/activities", s.asked(Post, s.post))
		r.Put("/conversations/{channel}/activities/{message}", s.asked(Edit, s.edit))
		r.Post("/conversations/{channel}/replyChains/{root}", s.asked(Reply, s.reply))
		r.Get("/conversations/{channel}/members/{member}", s.asked(Member, s.member))
	})
	s.server = &http.Server{Handler: r, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.server.Serve(l) }()
	return s, nil
}

// Close stops the fake.
func (s *Server) Close() error { return s.server.Close() } //nolint:wrapcheck // the listener names itself

// ServiceURL is the address of the bot API, as a request of Teams names it.
func (s *Server) ServiceURL() string { return s.URL + "/teams/" }

// Metadata is the address that names the signing keys'.
func (s *Server) Metadata() string { return s.URL + "/v1/.well-known/openidconfiguration" }

// TokenLife is how long the tokens given from now on count.
func (s *Server) TokenLife(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.life = d
}

// Team adds a team, or replaces the one with its ID.
func (s *Server) Team(t Team) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teams = append(slices.DeleteFunc(s.teams, func(o Team) bool { return o.ID == t.ID }), t)
}

// Member adds a person of any channel, by the ID a bot asks for, as Teams
// describes them.
func (s *Server) Member(id string, person json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.members[id] = person
}

// Fail makes the next calls of operation answer failures, one each.
func (s *Server) Fail(operation string, failures ...Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[operation] = append(s.failures[operation], failures...)
}

// Messages are the messages of channel, oldest first.
func (s *Server) Messages(channel string) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.messages), func(m Message) bool { return m.Channel != channel })
}

// Calls are the operations that were called, in order.
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func refuse(w http.ResponseWriter, status int, code, message string) {
	reply(w, status, map[string]any{"error": map[string]any{"code": code, "message": message}})
}

// fails answers the next failure of operation, if one is scripted.
func (s *Server) fails(w http.ResponseWriter, operation string) bool {
	waiting := s.failures[operation]
	if len(waiting) == 0 {
		return false
	}
	f := waiting[0]
	s.failures[operation] = waiting[1:]
	if f.RetryAfter != "" {
		w.Header().Set("Retry-After", f.RetryAfter)
	}
	if f.Body != "" {
		w.WriteHeader(f.Status)
		_, _ = io.WriteString(w, f.Body)
		return true
	}
	refuse(w, f.Status, f.Code, f.Message)
	return true
}

func (s *Server) metadata(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]any{
		"issuer": Issuer, "jwks_uri": s.URL + "/v1/.well-known/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, Login)
	if s.fails(w, Login) {
		return
	}
	i := slices.IndexFunc(s.apps, func(a App) bool {
		return a.Tenant == chi.URLParam(r, "tenant") && a.ID == r.PostFormValue("client_id") && a.Secret == r.PostFormValue("client_secret")
	})
	if i < 0 || r.PostFormValue("grant_type") != "client_credentials" || r.PostFormValue("scope") != Issuer+"/.default" {
		reply(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client", "error_description": "AADSTS7000215: Invalid client secret provided."})
		return
	}
	s.next++
	token := "bot-token-" + strconv.Itoa(s.next)
	s.tokens[token] = s.apps[i]
	reply(w, http.StatusOK, map[string]any{"token_type": "Bearer", "expires_in": int(s.life.Seconds()), "access_token": token})
}

type operation func(w http.ResponseWriter, app App, path func(string) string, r *http.Request)

// asked is operation behind the bot's token.
func (s *Server) asked(name string, do operation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		name := name
		if private(r) {
			name = Private
		}
		s.calls = append(s.calls, name)
		app, ok := s.tokens[bearer(r)]
		if !ok {
			refuse(w, http.StatusUnauthorized, "BotNotRegistered", "No registration found for this bot.")
			return
		}
		if s.fails(w, name) {
			return
		}
		do(w, app, func(name string) string {
			value, _ := url.PathUnescape(chi.URLParam(r, name)) //nolint:errcheck // a path that does not decode names nothing
			return value
		}, r)
	}
}

func bearer(r *http.Request) string {
	const scheme = "Bearer "
	header := r.Header.Get("Authorization")
	if len(header) < len(scheme) {
		return ""
	}
	return header[len(scheme):]
}

// find is the team that app may reach and that matches.
func (s *Server) find(w http.ResponseWriter, app App, matches func(Team) bool) (Team, bool) {
	i := slices.IndexFunc(s.teams, func(t Team) bool { return t.Tenant == app.Tenant && matches(t) })
	if i < 0 {
		refuse(w, http.StatusNotFound, "ConversationNotFound", "Conversation not found.")
		return Team{}, false
	}
	if !slices.Contains(s.teams[i].Bots, app.ID) {
		refuse(w, http.StatusForbidden, "BotNotInConversationRoster", "The bot is not part of the conversation roster.")
		return Team{}, false
	}
	return s.teams[i], true
}

func (s *Server) of(w http.ResponseWriter, app App, channel string) bool {
	_, ok := s.find(w, app, func(t Team) bool {
		return slices.ContainsFunc(t.Channels, func(p Place) bool { return p.ID == channel })
	})
	return ok
}

func (s *Server) team(w http.ResponseWriter, app App, path func(string) string, _ *http.Request) {
	if t, ok := s.find(w, app, func(t Team) bool { return t.ID == path("team") }); ok {
		reply(w, http.StatusOK, map[string]any{"id": t.ID, "name": t.Name})
	}
}

func (s *Server) channels(w http.ResponseWriter, app App, path func(string) string, _ *http.Request) {
	t, ok := s.find(w, app, func(t Team) bool { return t.ID == path("team") })
	if !ok {
		return
	}
	listed := []map[string]any{}
	for _, p := range t.Channels {
		listed = append(listed, map[string]any{"id": p.ID, "name": p.Name})
	}
	reply(w, http.StatusOK, map[string]any{"conversations": listed})
}

// read is the message a call holds, false for one that is refused.
func read(w http.ResponseWriter, r *http.Request) (json.RawMessage, bool) {
	raw, err := io.ReadAll(r.Body)
	if err != nil || !json.Valid(raw) {
		refuse(w, http.StatusBadRequest, "BadSyntax", "The request body is not JSON.")
		return nil, false
	}
	if 2*len(utf16.Encode([]rune(string(raw)))) > MaxMessage {
		refuse(w, http.StatusRequestEntityTooLarge, "MessageSizeTooBig", "The message size is too large.")
		return nil, false
	}
	return raw, true
}

func (s *Server) keep(w http.ResponseWriter, app App, m Message, private bool) {
	if private {
		var in struct {
			Recipient struct {
				ID string `json:"id"`
			} `json:"recipient"`
		}
		_ = json.Unmarshal(m.Body, &in) //nolint:errcheck // read has decoded it once
		if _, ok := s.members[in.Recipient.ID]; !ok {
			refuse(w, http.StatusBadRequest, "BadArgument", "The recipient is not a member of the conversation.")
			return
		}
		m.Recipient = in.Recipient.ID
	}
	s.next++
	m.App, m.ID = app.ID, strconv.Itoa(1_800_000_000_000+s.next)
	s.messages = append(s.messages, m)
	reply(w, http.StatusCreated, map[string]any{"id": m.ID})
}

func private(r *http.Request) bool { return r.URL.Query().Get("isTargetedActivity") == "true" }

func (s *Server) post(w http.ResponseWriter, app App, path func(string) string, r *http.Request) {
	channel, root, _ := strings.Cut(path("channel"), ";messageid=")
	if !s.of(w, app, channel) {
		return
	}
	if body, ok := read(w, r); ok {
		s.keep(w, app, Message{Channel: channel, Root: root, Body: body}, private(r))
	}
}

func (s *Server) reply(w http.ResponseWriter, app App, path func(string) string, r *http.Request) {
	if !s.of(w, app, path("channel")) {
		return
	}
	if body, ok := read(w, r); ok {
		s.keep(w, app, Message{Channel: path("channel"), Root: path("root"), Body: body}, private(r))
	}
}

func (s *Server) edit(w http.ResponseWriter, app App, path func(string) string, r *http.Request) {
	if !s.of(w, app, path("channel")) {
		return
	}
	i := slices.IndexFunc(s.messages, func(m Message) bool {
		return m.App == app.ID && m.Channel == path("channel") && m.ID == path("message")
	})
	if i < 0 {
		refuse(w, http.StatusNotFound, "ActivityNotFoundInConversation", "Message does not exist in the thread.")
		return
	}
	if body, ok := read(w, r); ok {
		s.messages[i].Edits++
		s.messages[i].Body = body
		reply(w, http.StatusOK, map[string]any{"id": s.messages[i].ID})
	}
}

func (s *Server) member(w http.ResponseWriter, app App, path func(string) string, _ *http.Request) {
	if !s.of(w, app, path("channel")) {
		return
	}
	person, ok := s.members[path("member")]
	if !ok {
		refuse(w, http.StatusNotFound, "MemberNotFoundInConversation", "The member is not found in the conversation.")
		return
	}
	reply(w, http.StatusOK, person)
}
