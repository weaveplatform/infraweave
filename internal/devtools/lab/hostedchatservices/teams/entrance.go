package teams

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// messaging is the one path that answers through the tunnel. It stays the same
// for the whole run, while each gherkin feature scenario's server has a path
// of its own, because a change of the bot's address loses events.
const messaging = "/webhooks/teams/live"

var errServer = errors.New("a server's messaging endpoint is an HTTP address on loopback")

// entrance is where the tunnel leads: it passes what Teams sends the bot on to
// the current scenario's server and answers nothing else.
type entrance struct {
	server *http.Server

	mu     sync.Mutex
	target *url.URL
	heard  int
}

func enter(ctx context.Context, address string) (*entrance, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("the tunnel's entrance: %w", err)
	}
	e := &entrance{}
	e.server = &http.Server{Handler: e.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = e.server.Serve(listener) }()
	return e, nil
}

func (e *entrance) handler() http.Handler {
	m := chi.NewRouter()
	m.Post(messaging, func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.heard++
		target := e.target
		e.mu.Unlock()
		if target == nil {
			// Between scenarios an event concerns nobody. An error would count
			// against the bot at Microsoft.
			return
		}
		(&httputil.ReverseProxy{
			Rewrite: func(p *httputil.ProxyRequest) {
				p.Out.URL.Scheme, p.Out.URL.Host, p.Out.URL.Path, p.Out.URL.RawPath, p.Out.Host = target.Scheme, target.Host, target.Path, "", ""
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusServiceUnavailable) },
		}).ServeHTTP(w, r)
	})
	return m
}

// attach sends what comes from now on to address, a server's own messaging
// endpoint on loopback, or nowhere for "".
func (e *entrance) attach(address string) error {
	if address == "" {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.target = nil
		return nil
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Port() == "" {
		return errServer
	}
	if ip := net.ParseIP(u.Hostname()); u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errServer
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.target = u
	return nil
}

// count is how many requests have come.
func (e *entrance) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.heard
}
