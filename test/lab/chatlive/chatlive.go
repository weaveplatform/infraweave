package chatlive

import (
	"bytes"
	"context"
	_ "embed" // the test app's manifest
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// SlackAppManifest is what a maintainer makes the test's Slack app from.
//
//go:embed slack-app-manifest.json
var SlackAppManifest []byte

// SlackScopes are the permissions the test's Slack app asks for.
func SlackScopes() []string {
	//nolint:tagliatelle // Slack's names
	var m struct {
		OAuth struct {
			Scopes struct {
				Bot []string `json:"bot"`
			} `json:"scopes"`
		} `json:"oauth_config"`
	}
	if err := json.Unmarshal(SlackAppManifest, &m); err != nil {
		panic(err) // the embedded manifest is this package's own
	}
	return m.OAuth.Scopes.Bot
}

// The relay's paths that read a run's service. The service's own API and the
// addresses infraweave answers at are beside them, below other prefixes.
const (
	WorkspacePath = "/run/workspace"
	MessagesPath  = "/run/messages"
	AnswersPath   = "/run/answers"
	// The paths of a service whose app the scenario adds, removes and gives
	// channels, and which calls the server itself.
	BotPath      = "/run/bot"
	ServerPath   = "/run/server"
	AppPath      = "/run/app"
	ChannelsPath = "/run/channels"
	// AnswerPrefix starts every address whose requests the relay keeps.
	AnswerPrefix = "/answers/"
)

// Workspace is where the run's app is installed.
type Workspace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Message is one message in the run's channel as the service shows it. Thread
// is the ID of the message it replies to.
type Message struct {
	ID     string          `json:"id"`
	Thread string          `json:"thread"`
	Edited bool            `json:"edited"`
	Body   json.RawMessage `json:"body"`
}

// Answer is what infraweave sent to a command's or a button's own address.
type Answer struct {
	Path string          `json:"path"`
	Body json.RawMessage `json:"body"`
}

// ErrRelay is returned for what could not be read, with the relay's reason.
var ErrRelay = errors.New("read the chat service through the relay")

// readBound bounds one call, which waits for the service's rate limit, or
// until it takes a change it refuses while an earlier one settles.
const readBound = 3 * time.Minute

// Relay reads a run's chat service.
type Relay struct {
	origin string
	client *http.Client
}

// New returns the relay at origin.
func New(origin string) *Relay {
	return &Relay{origin: strings.TrimSuffix(origin, "/"), client: &http.Client{Timeout: readBound}}
}

// AnswerURL is an address of the relay's that keeps what is sent to it.
func (r *Relay) AnswerURL(name string) string { return r.origin + AnswerPrefix + name }

// Bot is the run's bot as an account enters it. Secret is made for the run, and
// only its relay takes it.
type Bot struct {
	Tenant string `json:"tenant"`
	App    string `json:"app"`
	Secret string `json:"secret"`
}

// Server is where the service's requests to the bot go.
type Server struct {
	Address string `json:"address"`
}

// Channel is a channel of the run's.
type Channel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Bot is the run's bot.
func (r *Relay) Bot(ctx context.Context) (Bot, error) { return read[Bot](ctx, r, BotPath) }

// Attach sends the service's requests to the bot on to address, the messaging
// endpoint of a server on loopback, or nowhere for "".
func (r *Relay) Attach(ctx context.Context, address string) error {
	_, err := call[struct{}](ctx, r, http.MethodPut, ServerPath, Server{Address: address})
	return err
}

// AddApp adds the run's app to its team.
func (r *Relay) AddApp(ctx context.Context) error {
	_, err := call[struct{}](ctx, r, http.MethodPut, AppPath, nil)
	return err
}

// RemoveApp removes the run's app from its team, if it is there.
func (r *Relay) RemoveApp(ctx context.Context) error {
	_, err := call[struct{}](ctx, r, http.MethodDelete, AppPath, nil)
	return err
}

// CreateChannel makes a channel of the run's in the team. The relay names it so
// that a later run can tell whose it is.
func (r *Relay) CreateChannel(ctx context.Context, name string) (Channel, error) {
	return call[Channel](ctx, r, http.MethodPost, ChannelsPath, Channel{Name: name})
}

// DeleteChannel deletes a channel of the run's.
func (r *Relay) DeleteChannel(ctx context.Context, id string) error {
	_, err := call[struct{}](ctx, r, http.MethodDelete, ChannelsPath, Channel{ID: id})
	return err
}

// Workspace is where the run's app is installed.
func (r *Relay) Workspace(ctx context.Context) (Workspace, error) {
	return read[Workspace](ctx, r, WorkspacePath)
}

// Messages are the messages in the run's channel, replies among them, oldest
// first.
func (r *Relay) Messages(ctx context.Context) ([]Message, error) {
	return read[[]Message](ctx, r, MessagesPath)
}

// Answers are what infraweave answered commands and buttons, in order.
func (r *Relay) Answers(ctx context.Context) ([]Answer, error) {
	return read[[]Answer](ctx, r, AnswersPath)
}

func read[T any](ctx context.Context, r *Relay, path string) (T, error) {
	return call[T](ctx, r, http.MethodGet, path, nil)
}

func call[T any](ctx context.Context, r *Relay, method, path string, in any) (T, error) {
	var out T
	sent, err := json.Marshal(in)
	if err != nil {
		return out, fmt.Errorf("%w: %w", ErrRelay, err)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.origin+path, bytes.NewReader(sent))
	if err != nil {
		return out, fmt.Errorf("%w: %w", ErrRelay, err)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return out, fmt.Errorf("%w: %w", ErrRelay, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return out, fmt.Errorf("%w: %w", ErrRelay, err)
	}
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("%w: %d %s", ErrRelay, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("%w: %w", ErrRelay, err)
	}
	return out, nil
}
