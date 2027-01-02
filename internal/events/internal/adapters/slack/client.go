package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
)

// Host is where one Slack environment is: the origin of its web API, and the
// one that takes answers to commands and buttons.
type Host struct{ API, Answers string }

// Hosts are the hosts that are called, by environment. They come from the
// installation's settings alone: no request names a host.
type Hosts map[connecting.Environment]Host

// timeout bounds one call. It is shorter than a delivery's attempt, so that
// a silent Slack still leaves time to record the failure.
const timeout = 10 * time.Second

// maxAnswer is how much of an answer is read, in bytes.
const maxAnswer = 1 << 20

// ErrEnvironment reports a Slack environment without a host.
var ErrEnvironment = errors.New("no host is configured for the Slack environment")

// Client calls Slack.
type Client struct {
	hosts Hosts
	http  *http.Client
}

// New calls the Slack environments at hosts.
func New(hosts Hosts) *Client {
	c := outbound.Client(outbound.Refusing(outbound.Slack, refusal))
	c.Timeout = timeout
	// A redirect would send the token to an address no setting names.
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{hosts: hosts, http: c}
}

// AuthorizeURL is where an admin of a workspace accepts the app client.
func (c *Client) AuthorizeURL(e connecting.Environment, client string, scopes []string, redirect, state string) string {
	return strings.TrimSuffix(c.hosts[e].API, "/") + "/oauth/v2/authorize?" + url.Values{
		"client_id": {client}, "scope": {strings.Join(scopes, ",")}, "redirect_uri": {redirect}, "state": {state},
	}.Encode()
}

// Exchange turns code into the token of the workspace whose admin accepted
// the app.
func (c *Client) Exchange(ctx context.Context, e connecting.Environment, app connecting.Credentials, code, redirect string) (connecting.Installed, error) {
	form := url.Values{"code": {code}, "redirect_uri": {redirect}}
	//nolint:tagliatelle // Slack's names
	var out struct {
		AccessToken string `json:"access_token"`
		Team        *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"team"`
	}
	err := c.call(ctx, e, "oauth.v2.access", formType, []byte(form.Encode()), &out, func(r *http.Request) {
		r.SetBasicAuth(app.ClientID, string(app.ClientSecret.Reveal()))
	})
	if err != nil {
		return connecting.Installed{}, err
	}
	got := connecting.Installed{Token: crypt.NewValue([]byte(out.AccessToken))}
	if out.Team != nil {
		got.TeamID, got.TeamName = out.Team.ID, out.Team.Name
	}
	return got, nil
}

const formType = "application/x-www-form-urlencoded"

// passing are the refusals of Slack's that may be gone the next time.
var passing = []string{"ratelimited", "internal_error", "fatal_error", "service_unavailable", "request_timeout"}

// unauthorized are the refusals of the app's token, or of what it may do, which
// Slack answers with the status of a success.
//
// ref: https://docs.slack.dev/reference/methods/auth.test#errors
var unauthorized = []string{
	"access_denied", "account_inactive", "invalid_auth", "missing_scope", "not_allowed_token_type",
	"not_authed", "team_access_not_granted", "token_expired", "token_revoked",
}

// refusal is the error of an answer that refuses the app, empty for any other.
func refusal(raw []byte) string {
	var answer struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &answer) != nil || answer.OK || !slices.Contains(unauthorized, answer.Error) {
		return ""
	}
	return answer.Error
}

// call asks method of e with body and decodes what Slack answers into out.
func (c *Client) call(ctx context.Context, e connecting.Environment, method, contentType string, body []byte, out any, sign func(*http.Request)) error {
	host, ok := c.hosts[e]
	if !ok {
		return fmt.Errorf("%w: %s", ErrEnvironment, e)
	}
	raw, err := c.post(ctx, strings.TrimSuffix(host.API, "/")+"/api/"+method, method, contentType, body, sign)
	if err != nil {
		return err
	}
	//nolint:tagliatelle // Slack's names
	var answer struct {
		OK       bool   `json:"ok"`
		Error    string `json:"error"`
		Needed   string `json:"needed"`
		Metadata struct {
			Messages []string `json:"messages"`
		} `json:"response_metadata"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return fmt.Errorf("decode Slack's answer to %s: %w", method, err)
	}
	if !answer.OK {
		if answer.Needed != "" {
			answer.Metadata.Messages = append(answer.Metadata.Messages, "the app needs "+answer.Needed)
		}
		return &port.ChatError{
			System: "Slack", Call: method, Code: answer.Error, Detail: strings.Join(answer.Metadata.Messages, "; "),
			Later: slices.Contains(passing, answer.Error),
		}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode Slack's answer to %s: %w", method, err)
	}
	return nil
}

// post sends body to address and answers what a 200 holds.
func (c *Client) post(ctx context.Context, address, method, contentType string, body []byte, sign func(*http.Request)) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("make the request %s to Slack: %w", method, err)
	}
	r.Header.Set("Content-Type", contentType)
	if sign != nil {
		sign(r)
	}
	res, err := c.http.Do(r)
	if err != nil {
		return nil, fmt.Errorf("ask Slack for %s: %w", method, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, fmt.Errorf("read Slack's answer to %s: %w", method, err)
	}
	if res.StatusCode != http.StatusOK {
		seconds, _ := strconv.Atoi(res.Header.Get("Retry-After")) //nolint:errcheck // Slack sends seconds, or nothing
		return nil, &port.ChatError{
			System: "Slack", Call: method, Code: "HTTP " + strconv.Itoa(res.StatusCode),
			Later: res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= http.StatusInternalServerError,
			After: time.Duration(max(seconds, 0)) * time.Second,
		}
	}
	return raw, nil
}

var _ connecting.Slack = (*Client)(nil)
