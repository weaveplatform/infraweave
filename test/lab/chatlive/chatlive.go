package chatlive

import (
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

// readBound bounds one read, which waits for the service's rate limit.
const readBound = time.Minute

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
	var out T
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.origin+path, nil)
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
