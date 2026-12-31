package teams

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
)

// timeout bounds one call. It is shorter than a delivery's attempt, so that a
// silent Microsoft still leaves time to record the failure.
const timeout = 10 * time.Second

// maxAnswer is how much of an answer is read, in bytes.
const maxAnswer = 1 << 20

// early is how long before its end a bot's token is replaced, so that none
// ends on its way.
const early = time.Minute

// identity is a bot's credentials. The digest stands for the secret, so that
// another secret gets another token.
type identity struct {
	tenant, app string
	secret      [sha256.Size]byte
}

type token struct {
	text string
	ends time.Time
}

// Client calls Microsoft's login and its bot API.
//
// ref: https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-api-reference
type Client struct {
	login string
	http  *http.Client
	now   func() time.Time

	mu     sync.Mutex
	tokens map[identity]token
}

// New calls the login that h names. Its clock defaults to the process clock.
func New(h Hosts, now func() time.Time) *Client {
	if now == nil {
		now = time.Now
	}
	return &Client{login: bare(h.Login), http: caller(), now: now, tokens: map[identity]token{}}
}

// do sends r and reads what is answered.
func do(c *http.Client, r *http.Request) (int, http.Header, []byte, error) {
	res, err := c.Do(r)
	if err != nil {
		return 0, nil, nil, err //nolint:wrapcheck // the caller names the call
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("read the answer: %w", err)
	}
	return res.StatusCode, res.Header, raw, nil
}

func (c *Client) cached(id identity) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.tokens[id]
	return t.text, ok && c.now().Add(early).Before(t.ends)
}

var errNoToken = errors.New("the bot's login was answered without a token")

// bearer is a token of app's, and whether it was given to it earlier.
func (c *Client) bearer(ctx context.Context, app joining.App) (string, bool, error) {
	id := identityOf(app)
	if text, ok := c.cached(id); ok {
		return text, true, nil
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.login+"/"+url.PathEscape(app.Tenant)+"/oauth2/v2.0/token", strings.NewReader(url.Values{
		"grant_type": {"client_credentials"}, "client_id": {app.AppID}, "client_secret": {string(app.Secret.Reveal())}, "scope": {issuer + "/.default"},
	}.Encode()))
	if err != nil {
		return "", false, fmt.Errorf("make the request for a bot's token: %w", err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, header, raw, err := do(c.http, r)
	if err != nil {
		return "", false, fmt.Errorf("ask Microsoft for a bot's token: %w", err)
	}
	//nolint:tagliatelle // OAuth's names
	var out struct {
		Token       string `json:"access_token"`
		Expires     int64  `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	decoded := json.Unmarshal(raw, &out)
	if status != http.StatusOK {
		reason, _, _ := strings.Cut(out.Description, "\n")
		return "", false, refusal("the bot's login", status, header, out.Error, strings.TrimSpace(reason), c.now())
	}
	if decoded != nil || out.Token == "" {
		return "", false, errNoToken
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tokens[id] = token{text: out.Token, ends: c.now().Add(time.Duration(out.Expires) * time.Second)}
	return out.Token, false, nil
}

func identityOf(app joining.App) identity {
	return identity{tenant: app.Tenant, app: app.AppID, secret: sha256.Sum256(app.Secret.Reveal())}
}

func (c *Client) forget(app joining.App) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.tokens, identityOf(app))
}

// request is one call of the bot API. Its name is what an error calls it.
type request struct {
	name, method, path string
	body               any
}

// call sends q to the bot API at address as app, and decodes the answer into
// out. The address is one that Microsoft vouched for.
func (c *Client) call(ctx context.Context, app joining.App, address string, q request, out any) error {
	var body []byte
	if q.body != nil {
		var err error
		if body, err = json.Marshal(q.body); err != nil {
			return fmt.Errorf("encode the request %s to Teams: %w", q.name, err)
		}
	}
	for {
		bearer, reused, err := c.bearer(ctx, app)
		if err != nil {
			return err
		}
		r, err := http.NewRequestWithContext(ctx, q.method, bare(address)+"/v3/"+q.path, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("make the request %s to Teams: %w", q.name, err)
		}
		r.Header.Set("Authorization", "Bearer "+bearer)
		if body != nil {
			r.Header.Set("Content-Type", "application/json; charset=utf-8")
		}
		status, header, raw, err := do(c.http, r)
		if err != nil {
			return fmt.Errorf("ask Teams for %s: %w", q.name, err)
		}
		if status == http.StatusUnauthorized {
			c.forget(app)
			if reused {
				continue
			}
		}
		if status < http.StatusOK || status >= http.StatusMultipleChoices {
			code, detail := reason(raw)
			return refusal(q.name, status, header, code, detail, c.now())
		}
		if out == nil || len(raw) == 0 {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode Teams' answer to %s: %w", q.name, err)
		}
		return nil
	}
}

// reason is Microsoft's code and message in a refusal, either of which may be
// missing.
func reason(raw []byte) (code, message string) {
	var out struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return "", ""
	}
	if out.Error.Message == "" {
		out.Error.Message = out.Message
	}
	return out.Error.Code, out.Error.Message
}

// passing are the statuses after which the same call may succeed later.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/bots/build-conversational-capability#status-codes-from-agent-conversational-apis
var passing = map[int]bool{
	http.StatusTooManyRequests: true, http.StatusPreconditionFailed: true,
	http.StatusBadGateway: true, http.StatusServiceUnavailable: true, http.StatusGatewayTimeout: true,
}

func refusal(call string, status int, header http.Header, code, detail string, now time.Time) error {
	if code == "" {
		code = "HTTP " + strconv.Itoa(status)
	}
	return &port.ChatError{System: "Microsoft", Call: call, Code: code, Detail: detail, Later: passing[status], After: after(header.Get("Retry-After"), now)}
}

// after is how long a Retry-After asks to wait, in seconds or until a date.
func after(value string, now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(value); err == nil {
		return time.Duration(max(seconds, 0)) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(at.Sub(now), 0)
	}
	return 0
}

// TeamName implements joining.Microsoft.
func (c *Client) TeamName(ctx context.Context, app joining.App, address, team string) (string, error) {
	var out struct {
		Name string `json:"name"`
	}
	err := c.call(ctx, app, address, request{name: "the team", method: http.MethodGet, path: "teams/" + url.PathEscape(team)}, &out)
	return out.Name, err
}

// first is the name of the channel every team starts with, which Teams names
// null.
const first = "General"

// Channels implements joining.Microsoft.
func (c *Client) Channels(ctx context.Context, app joining.App, address, team string) ([]joining.Channel, error) {
	var out struct {
		Channels []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"conversations"`
	}
	err := c.call(ctx, app, address, request{name: "the team's channels", method: http.MethodGet, path: "teams/" + url.PathEscape(team) + "/conversations"}, &out)
	if err != nil {
		return nil, err
	}
	channels := make([]joining.Channel, 0, len(out.Channels))
	for _, one := range out.Channels {
		if one.Name == "" {
			one.Name = first
		}
		channels = append(channels, joining.Channel{ID: one.ID, Name: one.Name})
	}
	return channels, nil
}

// message is an activity a bot sends. Summary is what a notification of it
// says, where the message is a card.
type message struct {
	Type        string       `json:"type"`
	Text        string       `json:"text,omitempty"`
	Format      string       `json:"textFormat,omitempty"`
	Summary     string       `json:"summary,omitempty"`
	Attachments []attachment `json:"attachments,omitempty"`
	Recipient   *recipient   `json:"recipient,omitempty"`
}

// recipient is the one person who sees a private message.
type recipient struct {
	ID string `json:"id"`
}

// markdown is the format of a text with Markdown and no HTML.
const markdown = "extendedmarkdown"

// plainText is the format of a text that is shown as it is, but for its line
// breaks, which Teams drops. richText is the one of a text with a few HTML
// elements and no Markdown.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/format-your-bot-messages
const (
	plainText = "plain"
	richText  = "xml"
)

// said is a message with text, each line of it on a line of its own.
func said(text string) message {
	if !strings.Contains(text, "\n") {
		return message{Type: "message", Text: text, Format: plainText}
	}
	return message{Type: "message", Text: strings.ReplaceAll(html.EscapeString(text), "\n", "<br>"), Format: richText}
}

// post writes m to channel, in the thread of the message root unless it is "",
// and answers its ID.
func (c *Client) post(ctx context.Context, app joining.App, address, channel, root string, m message) (string, error) {
	path := "conversations/" + url.PathEscape(channel) + "/activities"
	if root != "" {
		path = "conversations/" + url.PathEscape(channel) + "/replyChains/" + url.PathEscape(root)
	}
	var out struct {
		ID string `json:"id"`
	}
	err := c.call(ctx, app, address, request{name: "a message", method: http.MethodPost, path: path, body: m}, &out)
	return out.ID, err
}

// Say writes text to channel, in the thread of the message root unless it is "".
// Teams shows the text as it is.
func (c *Client) Say(ctx context.Context, app joining.App, address, channel, root, text string) error {
	_, err := c.post(ctx, app, address, channel, root, said(text))
	return err
}

var _ joining.Microsoft = (*Client)(nil)
