package slack

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
)

// Apps finds the app a request is addressed to and forgets the workspaces
// that removed it; *connecting.Service is one.
type Apps interface {
	Inbound(ctx context.Context, id string) (connecting.App, bool, error)
	Removed(ctx context.Context, app, team string, at time.Time) error
}

// ReceiverDeps are the receiver's. Without Apps every answer is 503.
type ReceiverDeps struct {
	Apps Apps
	// Requests takes commands and buttons, whose answers go to Hosts.
	Requests Requests
	Hosts    Hosts
	Now      func() time.Time
	Log      *slog.Logger
}

// Receiver answers what Slack sends to an app's address,
// connecting.InboundPattern.
type Receiver struct{ d ReceiverDeps }

// NewReceiver constructs the receiver on d. Its clock defaults to the
// process clock.
func NewReceiver(d ReceiverDeps) *Receiver {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Receiver{d: d}
}

// maxRequest is the largest request that is read, in bytes. Slack's own are
// far smaller.
const maxRequest = 1 << 20

// errBody reports a signed request that can't be read.
var errBody = errors.New("the body is not what Slack sends")

// ServeHTTP checks who sent the request before it reads what it says. An app
// that is not known answers as a wrong signature does, so that nobody learns
// which addresses are in use.
func (v *Receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	if err != nil {
		code := http.StatusBadRequest
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			code = http.StatusRequestEntityTooLarge
		}
		w.WriteHeader(code)
		return
	}
	if v.d.Apps == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	id := chi.URLParam(r, "appConfigId")
	answer, err := v.receive(r.Context(), id, r.Header, body)
	switch {
	case errors.Is(err, ErrSignature):
		w.WriteHeader(http.StatusUnauthorized)
	case errors.Is(err, errBody):
		w.WriteHeader(http.StatusBadRequest)
	case err != nil:
		// Slack repeats a request that was not answered with a success.
		v.d.Log.ErrorContext(r.Context(), "a request from Slack was not handled", "app", id, "error", err)
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		_, _ = io.WriteString(w, answer) //nolint:gosec // plain text that no browser may take for a page, to a request Slack signed
	}
}

func (v *Receiver) receive(ctx context.Context, id string, header http.Header, body []byte) (string, error) {
	app, ok, err := v.d.Apps.Inbound(ctx, id)
	if err != nil {
		return "", err //nolint:wrapcheck // the service names the read
	}
	if !ok {
		return "", ErrSignature
	}
	if err := Verify(app.SigningSecret, header, body, v.d.Now()); err != nil {
		return "", err
	}
	switch kind, _, _ := mime.ParseMediaType(header.Get("Content-Type")); kind { //nolint:errcheck // a type that is none is not JSON
	case "application/json":
		return v.event(ctx, app, body)
	case formType:
		return v.interactive(ctx, app, body)
	}
	return "", nil
}

// event handles a request of Slack's Events API.
//
// ref: https://docs.slack.dev/apis/events-api
func (v *Receiver) event(ctx context.Context, app connecting.App, body []byte) (string, error) {
	//nolint:tagliatelle // Slack's names
	var in struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		TeamID    string `json:"team_id"`
		EventTime int64  `json:"event_time"`
		Event     struct {
			Type   string `json:"type"`
			Tokens struct {
				Bot []string `json:"bot"`
			} `json:"tokens"`
		} `json:"event"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return "", errBody
	}
	if in.Type == "url_verification" {
		return in.Challenge, nil
	}
	// A person's own token may be revoked while the app's stays.
	if in.Event.Type == connecting.AppUninstalled || in.Event.Type == connecting.TokensRevoked && len(in.Event.Tokens.Bot) > 0 {
		return "", v.d.Apps.Removed(ctx, app.ID, in.TeamID, time.Unix(in.EventTime, 0)) //nolint:wrapcheck // the service names the write
	}
	return "", nil
}
