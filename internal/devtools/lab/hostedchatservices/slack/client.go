package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
)

// ErrSlack is returned for a call Slack did not accept.
var ErrSlack = errors.New("Slack") //nolint:staticcheck,revive // a name

// refusal is an answer of Slack's with its own error code.
type refusal struct{ method, code string }

func (r *refusal) Error() string { return "Slack answered " + r.code + " to " + r.method }
func (r *refusal) Unwrap() error { return ErrSlack }

func refused(err error, code string) bool {
	r, ok := errors.AsType[*refusal](err)
	return ok && r.code == code
}

const (
	// attempts bounds how often one call is made while Slack limits it.
	attempts = 6
	// longestWait bounds the wait Slack may ask for.
	longestWait = 2 * time.Minute
	callBound   = 30 * time.Second
	// answerLimit bounds an answer read; a page of messages is the largest.
	answerLimit = 16 << 20
)

// client calls Slack's web API as the run's app.
type client struct {
	origin, token string
	h             hostedchatservices.Host
}

func (s Service) client(h hostedchatservices.Host) client {
	origin := s.Origin
	if origin == "" {
		origin = "https://slack.com"
	}
	return client{origin: origin, token: strings.TrimSpace(h.Getenv(envToken)), h: h}
}

// send makes one call with the app's token. The caller closes the answer.
func (c client) send(ctx context.Context, method, contentType string, body io.Reader) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+"/api/"+method, body) //nolint:gosec // the relay forwards only the methods it lists
	if err != nil {
		return nil, fmt.Errorf("call Slack's %s: %w", method, err)
	}
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.h.Client.Do(r) //nolint:gosec // as above
	if err != nil {
		return nil, fmt.Errorf("call Slack's %s: %w", method, err)
	}
	return resp, nil
}

// call calls method with form and decodes the answer into out, waiting as long
// as Slack asks when it limits the app.
//
// ref: https://docs.slack.dev/apis/web-api/rate-limits
func (c client) call(ctx context.Context, method string, form url.Values, out any) (http.Header, error) {
	for attempt := 1; ; attempt++ {
		header, wait, err := c.once(ctx, method, form, out)
		if wait == 0 || attempt == attempts || wait > longestWait {
			return header, err
		}
		if err := c.h.Wait(ctx, wait); err != nil {
			return nil, fmt.Errorf("wait out Slack's limit on %s: %w", method, err)
		}
	}
}

// once is one attempt, and how long to wait before the next one that can pass.
func (c client) once(ctx context.Context, method string, form url.Values, out any) (http.Header, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, callBound)
	defer cancel()
	resp, err := c.send(ctx, method, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	wait := time.Second
	if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
		wait = time.Duration(seconds) * time.Second
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < http.StatusInternalServerError {
			wait = 0
		}
		return nil, wait, &refusal{method, strconv.Itoa(resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, answerLimit))
	if err != nil {
		return nil, 0, fmt.Errorf("read Slack's answer to %s: %w", method, err)
	}
	var state struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &state); err != nil {
		return nil, 0, fmt.Errorf("decode Slack's answer to %s: %w", method, err)
	}
	if !state.OK {
		if state.Error != "ratelimited" {
			wait = 0
		}
		return nil, wait, &refusal{method, state.Error}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return nil, 0, fmt.Errorf("decode Slack's answer to %s: %w", method, err)
	}
	return resp.Header, 0, nil
}
