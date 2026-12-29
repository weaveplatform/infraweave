package teams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
)

// Apps finds the bot a request is addressed to and takes what happened in its
// teams; *joining.Service is one.
type Apps interface {
	Inbound(ctx context.Context, id string) (joining.App, bool, error)
	Hear(ctx context.Context, app joining.App, e joining.Event) (string, error)
}

// ReceiverDeps are the receiver's. Without Apps every answer is 503. Chat
// writes what a bot says and lays out what Runs shows.
type ReceiverDeps struct {
	Apps     Apps
	Requests Requests
	Runs     Runs
	Chat     *Chat
	Hosts    Hosts
	Now      func() time.Time
	Log      *slog.Logger
}

// Receiver answers what Teams sends to a bot's address, joining.InboundPattern.
type Receiver struct {
	d       ReceiverDeps
	senders *Verifier
}

// NewReceiver constructs the receiver on d. Its clock defaults to the process
// clock.
func NewReceiver(d ReceiverDeps) *Receiver {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Receiver{d: d, senders: NewVerifier(d.Hosts, d.Now)}
}

// maxRequest is the largest request that is read, in bytes. A message of Teams
// is far smaller.
const maxRequest = 1 << 20

var (
	errBot  = errors.New("no bot has the address")
	errBody = errors.New("the body is not what Teams sends")
)

// ServeHTTP checks who sent the request before it reads what it says. An address
// of no bot answers as a wrong token does, so that nobody learns which ones are
// in use.
func (v *Receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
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
	answer, err := v.receive(r.Context(), id, r.Header.Get("Authorization"), body)
	switch {
	case errors.Is(err, errBot), errors.Is(err, ErrToken):
		w.WriteHeader(http.StatusUnauthorized)
	case errors.Is(err, ErrOrigin):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, errBody):
		w.WriteHeader(http.StatusBadRequest)
	case err != nil:
		v.d.Log.ErrorContext(r.Context(), "a request from Teams was not handled", "app", id, "error", err)
		w.WriteHeader(http.StatusServiceUnavailable)
	case answer != nil:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(answer) //nolint:errcheck,errchkjson // Teams has gone
	default:
		w.WriteHeader(http.StatusOK)
	}
}

// receive takes one request, and answers a pressed button.
func (v *Receiver) receive(ctx context.Context, id, header string, body []byte) (*response, error) {
	app, ok, err := v.d.Apps.Inbound(ctx, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the service names the read
	}
	if !ok {
		return nil, errBot
	}
	signed, err := v.senders.Verify(ctx, header, app.AppID)
	if err != nil {
		return nil, err
	}
	var a activity
	if json.Unmarshal(body, &a) != nil {
		return nil, errBody
	}
	address, err := signed.Vouches(a.Service, a.Address)
	if err != nil {
		return nil, err
	}
	if !a.of(app.Tenant) {
		return nil, fmt.Errorf("%w: it is from another tenant", ErrOrigin)
	}
	if a.Type == "invoke" && a.Name == execute {
		return v.press(ctx, app, a, body)
	}
	kind := a.happened()
	if kind == "" || a.Data.Team.ID == "" {
		return nil, nil //nolint:nilnil // the status says all
	}
	says, err := v.d.Apps.Hear(ctx, app, a.event(kind, address, v.d.Now()))
	if err != nil {
		return nil, err //nolint:wrapcheck // the service names the step
	}
	if says != "" {
		return nil, v.d.Chat.client.Say(ctx, app, address, a.channel(), a.root(), says)
	}
	if kind != joining.Said {
		return nil, nil //nolint:nilnil // as above
	}
	return nil, v.command(ctx, app, address, a, body)
}
