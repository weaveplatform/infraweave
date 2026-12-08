package vcslive

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// ErrHook is deliberately independent of provider response bodies or credentials.
var ErrHook = errors.New("vcs lab: webhook lifecycle failed")

// Ingress is the lab's stable webhook-only listener. A tunnel or a local
// provider container reaches it; each sequential scenario attaches its own
// current server without exposing the API, admin listener or prior scenario.
type Ingress struct {
	server   *http.Server
	mu       sync.RWMutex
	target   *url.URL
	listener net.Listener

	deliveryMu sync.Mutex
	deliveries []Delivery

	connMu   sync.Mutex
	accepted int
	early    int
	// quiet holds the connections accepted that have sent no request byte.
	quiet map[net.Conn]struct{}
}

// Delivery is one request the listener received on the webhook path: when it
// arrived, what it asked for and the status the listener answered. A delivery
// the provider never made leaves no record, which is what tells a late or
// missing hook from a refused one.
type Delivery struct {
	Time   time.Time `json:"time"`
	Method string    `json:"method"`
	Path   string    `json:"path"`
	Status int       `json:"status"`
}

var intakePath = regexp.MustCompile(`^/webhooks/vcs/[a-z][a-z0-9_]*/[A-Za-z0-9_-]+$`)

// StartIngress starts an unbound webhook destination. Until Attach, all calls
// return503. Direct container labs explicitly bind the runner's bridge address;
// hosted labs listen only on loopback behind their quick tunnel.
func StartIngress(ctx context.Context, address string) (*Ingress, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("%w: start lab webhook ingress", ErrHook)
	}
	in := &Ingress{listener: listener}
	proxy := &httputil.ReverseProxy{Rewrite: func(req *httputil.ProxyRequest) {
		in.mu.RLock()
		target := in.target
		in.mu.RUnlock()
		if target != nil {
			req.SetURL(target)
		}
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusServiceUnavailable) }}
	r := chi.NewRouter()
	r.Handle("/webhooks/vcs/*", http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		w := &answered{ResponseWriter: rw, status: http.StatusOK}
		received := time.Now().UTC()
		defer func() { in.record(Delivery{Time: received, Method: req.Method, Path: req.URL.Path, Status: w.status}) }()
		if req.Method != http.MethodPost || req.URL.RawPath != "" || req.URL.EscapedPath() != req.URL.Path || strings.Contains(req.URL.Path, "%") ||
			!intakePath.MatchString(req.URL.Path) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		in.mu.RLock()
		ready := in.target != nil
		in.mu.RUnlock()
		if !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(w, req)
	}))
	in.server = &http.Server{Handler: r, ReadHeaderTimeout: 10 * time.Second, ConnState: in.track}
	go func() { _ = in.server.Serve(listener) }()
	return in, nil
}

// Address is the actual listener address, useful for a local contract fixture.
func (in *Ingress) Address() string { return in.listener.Addr().String() }

// Attach accepts only a local scenario's API origin. Provider-controlled URLs
// and tunnel URLs are never accepted as upstream destinations.
func (in *Ingress) Attach(origin string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" || u.Port() == "" {
		return fmt.Errorf("%w: invalid local ingress target", ErrHook)
	}
	ip := net.ParseIP(u.Hostname())
	if u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("%w: nonlocal ingress target", ErrHook)
	}
	in.mu.Lock()
	in.target = u
	in.mu.Unlock()
	return nil
}

// Close stops public delivery before the scenario's servers and credentials
// disappear. A new scenario must attach its own destination explicitly.
func (in *Ingress) Close(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := in.server.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("%w: stop lab ingress", ErrHook)
	}
	return nil
}

// Deliveries are the requests the listener received on the webhook path, in
// arrival order.
func (in *Ingress) Deliveries() []Delivery {
	in.deliveryMu.Lock()
	defer in.deliveryMu.Unlock()
	return slices.Clone(in.deliveries)
}

func (in *Ingress) record(d Delivery) {
	in.deliveryMu.Lock()
	in.deliveries = append(in.deliveries, d)
	in.deliveryMu.Unlock()
}

// answered keeps the status a handler wrote; the proxy writes it for the
// attached server's answer, so wrapping the writer sees every outcome.
type answered struct {
	http.ResponseWriter
	status int
}

func (a *answered) WriteHeader(status int) {
	a.status = status
	a.ResponseWriter.WriteHeader(status)
}

// Unwrap lets the proxy reach the underlying writer's optional interfaces.
func (a *answered) Unwrap() http.ResponseWriter { return a.ResponseWriter }

// Connections counts what the listener accepted: every connection, and those
// that ended before a single request byte arrived. A provider that reports a
// failed delivery with no matching Delivery either never connected, which no
// count here shows, or connected and closed or reset the connection first,
// which Early shows.
type Connections struct {
	Accepted int `json:"accepted"`
	Early    int `json:"closedBeforeRequest"`
}

// Connections are the counts so far.
func (in *Ingress) Connections() Connections {
	in.connMu.Lock()
	defer in.connMu.Unlock()
	return Connections{Accepted: in.accepted, Early: in.early}
}

// track follows each connection's state: the server reports StateActive when
// the first request byte is read, so a connection that closes while still new
// never carried a request.
func (in *Ingress) track(c net.Conn, state http.ConnState) {
	in.connMu.Lock()
	defer in.connMu.Unlock()
	switch state {
	case http.StateNew:
		in.accepted++
		if in.quiet == nil {
			in.quiet = map[net.Conn]struct{}{}
		}
		in.quiet[c] = struct{}{}
	case http.StateActive:
		delete(in.quiet, c)
	case http.StateClosed, http.StateHijacked:
		if _, ok := in.quiet[c]; ok {
			delete(in.quiet, c)
			in.early++
		}
	case http.StateIdle:
	}
}
