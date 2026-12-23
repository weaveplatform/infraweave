package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// ReachBound bounds Reach's wait for a quick tunnel that has opened to
// resolve through public resolvers and carry a request to the run. A
// hostname cloudflared has just printed can stay unresolvable to a
// provider for minutes, while GitHub delivers nothing to it and Bitbucket
// Cloud refuses it as a hook URL. Bitbucket Cloud resolved it after 9m56s
// once, and Cloudflare's own incident reports delays of more than 22
// minutes and names that never appear, so no bound guarantees a run. Ten
// minutes covers the measured resolution and fails far inside a provider
// job's 75, with the DNS status of each resolver's last answer in the error.
//
// test/lab/vcslive's ResolutionBound, how long a gherkin feature scenario
// retries a hook Bitbucket Cloud refuses as unresolvable, is the same
// bound.
const ReachBound = 10 * time.Minute

// ReachPoll is the interval between Reach's rounds of checks.
const ReachPoll = 5 * time.Second

// reachRequestBound bounds one resolver query or probe request, so a
// stalled one costs a round rather than the bound.
const reachRequestBound = 10 * time.Second

// ProbePath is the path below a tunnel's public URL that Reach's probe
// asks for, followed by the probe's own nonce.
const ProbePath = "/infraweave-lab/reach/"

// ErrUnreachable is a quick tunnel that opened but did not resolve
// through every public resolver, or carry a probe to the run's listener,
// within the bound.
var ErrUnreachable = errors.New("the quick tunnel did not become reachable")

// Resolver is a DNS resolver the internet uses, asked without the
// runner's own resolver or its cache.
type Resolver interface {
	// Name says which resolver it is, in errors.
	Name() string
	// Resolves reports whether host has an address record, and the DNS
	// status of the resolver's answer (NOERROR, NXDOMAIN, SERVFAIL, or
	// another code by its number; empty when it gave none). A name that
	// does not exist yet is false with no error.
	Resolves(ctx context.Context, host string) (resolved bool, status string, err error)
}

// DoH is a public resolver's DNS-over-HTTPS JSON API, reached at an IP
// address so that asking it needs no lookup of its own.
type DoH struct {
	// Label names the resolver.
	Label string
	// Endpoint is the API's URL, which takes name and type parameters.
	Endpoint string
	// Client sends the query; nil is a client bounded by one request's
	// bound.
	Client *http.Client
}

var _ Resolver = DoH{}

// PublicResolvers are the resolvers Reach asks by default: two operators,
// so one resolver's view does not decide.
func PublicResolvers() []Resolver {
	doh := PublicDoH()
	out := make([]Resolver, 0, len(doh))
	for _, d := range doh {
		out = append(out, d)
	}
	return out
}

// PublicDoH are the DNS-over-HTTPS APIs of PublicResolvers.
func PublicDoH() []DoH {
	return []DoH{
		{Label: "Cloudflare 1.1.1.1", Endpoint: "https://1.1.1.1/dns-query"},
		{Label: "Google 8.8.8.8", Endpoint: "https://8.8.8.8/resolve"},
	}
}

// Name is the resolver's label.
func (d DoH) Name() string { return d.Label }

// dnsAnswer is the part of a DNS JSON answer Resolves reads, in the
// API's own field names.
type dnsAnswer struct {
	Status int `json:"Status"` //nolint:tagliatelle // the DNS JSON API's field name
	Answer []struct {
		Type int    `json:"type"`
		Data string `json:"data"`
	} `json:"Answer"` //nolint:tagliatelle // the DNS JSON API's field name
}

// errAnswered is an HTTP answer that is not the one wanted, followed by
// its status.
var errAnswered = errors.New("answered")

// The DNS codes Resolves reads: NOERROR, SERVFAIL and NXDOMAIN, and the A,
// NS and AAAA record types.
const (
	dnsNoError  = 0
	dnsServFail = 2
	dnsNXDomain = 3
	dnsA        = 1
	dnsNS       = 2
	dnsAAAA     = 28
)

// statusName is a DNS status as it reads in an error.
func statusName(code int) string {
	switch code {
	case dnsNoError:
		return "NOERROR"
	case dnsServFail:
		return "SERVFAIL"
	case dnsNXDomain:
		return "NXDOMAIN"
	}
	return "status " + strconv.Itoa(code)
}

// Resolves asks for host's A records and is true when the answer holds an
// A or AAAA record with an address. Its status names the answer's DNS
// status; a NOERROR answer without an address says so, because a name that
// exists with no record is not one that does not exist.
func (d DoH) Resolves(ctx context.Context, host string) (bool, string, error) {
	a, err := d.query(ctx, host, "A")
	if err != nil {
		return false, "", err
	}
	if a.Status != dnsNoError {
		return false, statusName(a.Status), nil
	}
	for _, rr := range a.Answer {
		if _, err := netip.ParseAddr(rr.Data); err == nil && (rr.Type == dnsA || rr.Type == dnsAAAA) {
			return true, statusName(a.Status), nil
		}
	}
	return false, statusName(a.Status) + " with no address", nil
}

// Reach proves that a quick tunnel which has opened reaches the run: its
// hostname resolves through every public resolver, and a request sent to
// its public URL arrives at a listener on the tunnel's origin address. A
// provider resolves the hostname itself, so cloudflared printing it proves
// neither, and an answer from the edge alone proves no request arrived.
type Reach struct {
	// Resolvers are asked for the hostname; nil is PublicResolvers.
	Resolvers []Resolver
	// Client sends the probe to the public URL; nil is a client bounded
	// by one request's bound.
	Client *http.Client
	// Listen listens on the origin's address; nil is net.ListenConfig's.
	Listen func(ctx context.Context, address string) (net.Listener, error)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Wait waits between rounds; nil waits on a timer.
	Wait func(ctx context.Context, d time.Duration) error
	// Bound and Poll are the wait's bound and interval; zero is
	// ReachBound and ReachPoll.
	Bound, Poll time.Duration
}

// Prove listens on address, which the tunnel's origin names and nothing
// else serves yet, and returns once public's hostname resolves through
// every resolver and a probe sent to public has been recorded by that
// listener. It closes the listener before it returns, so the run's own
// ingress can listen there next. Past the bound it fails with
// ErrUnreachable, naming the hostname and every check that never passed.
func (r Reach) Prove(ctx context.Context, public, address string) error {
	host, err := hostOf(public)
	if err != nil {
		return err
	}
	listen := r.Listen
	if listen == nil {
		listen = func(ctx context.Context, address string) (net.Listener, error) {
			return (&net.ListenConfig{}).Listen(ctx, "tcp", address)
		}
	}
	l, err := listen(ctx, address)
	if err != nil {
		return fmt.Errorf("%w: listen on the tunnel's origin %s: %w", ErrUnreachable, address, err)
	}
	probes := &probes{seen: map[string]bool{}}
	server := &http.Server{Handler: probes.router(), ReadHeaderTimeout: reachRequestBound}
	served := make(chan struct{})
	go func() { defer close(served); _ = server.Serve(l) }()
	defer func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), reachRequestBound)
		defer cancel()
		if server.Shutdown(shutdown) != nil {
			_ = server.Close()
		}
		<-served
	}()
	return r.wait(ctx, host, strings.TrimSuffix(public, "/"), probes)
}

// ProveServed is Prove for an origin a server of the caller's already
// serves: serve gives that server the handler that records the probes,
// which it must answer requests with until ProveServed returns.
func (r Reach) ProveServed(ctx context.Context, public string, serve func(http.Handler)) error {
	host, err := hostOf(public)
	if err != nil {
		return err
	}
	probes := &probes{seen: map[string]bool{}}
	serve(probes.router())
	return r.wait(ctx, host, strings.TrimSuffix(public, "/"), probes)
}

// hostOf is the hostname of a tunnel's public URL.
func hostOf(public string) (string, error) {
	u, err := url.Parse(public)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", fmt.Errorf("%w: %q is not an https URL with a hostname", ErrUnreachable, public)
	}
	return u.Hostname(), nil
}

// wait runs rounds of checks until every one passes or the bound passes.
// A resolver that has resolved the hostname is not asked again; the probe
// is sent only once every resolver has.
func (r Reach) wait(ctx context.Context, host, public string, probes *probes) error {
	resolvers := r.Resolvers
	if resolvers == nil {
		resolvers = PublicResolvers()
	}
	now := r.Now
	if now == nil {
		now = time.Now
	}
	bound, poll := r.Bound, r.Poll
	if bound <= 0 {
		bound = ReachBound
	}
	if poll <= 0 {
		poll = ReachPoll
	}
	deadline := now().Add(bound)
	resolved := make([]bool, len(resolvers))
	last := make([]error, len(resolvers))
	status := make([]string, len(resolvers))
	var probeLast error
	for {
		all := true
		for i, resolver := range resolvers {
			if resolved[i] {
				continue
			}
			var answered string
			resolved[i], answered, last[i] = r.resolves(ctx, resolver, host)
			// An error is no answer, so the last DNS status survives it.
			if answered != "" {
				status[i] = answered
			}
			all = all && resolved[i]
		}
		if all {
			nonce := rand.Text()
			probeLast = r.probe(ctx, public+ProbePath+nonce)
			if probes.saw(nonce) {
				return nil
			}
		}
		if !now().Before(deadline) {
			return unreachable(host, bound, resolvers, resolved, status, last, all, probeLast)
		}
		if err := r.pause(ctx, poll); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrUnreachable, host, err)
		}
	}
}

func (r Reach) resolves(ctx context.Context, resolver Resolver, host string) (bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, reachRequestBound)
	defer cancel()
	return resolver.Resolves(ctx, host) //nolint:wrapcheck // the resolver names itself
}

// probe asks for target through the tunnel. Its answer is only a clue for
// the error: the listener's record is the proof.
func (r Reach) probe(ctx context.Context, target string) error {
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: reachRequestBound}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("the probe: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("the probe: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	return fmt.Errorf("the probe was %w %s", errAnswered, resp.Status)
}

func (r Reach) pause(ctx context.Context, d time.Duration) error {
	if r.Wait != nil {
		return r.Wait(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait for the next round: %w", context.Cause(ctx))
	case <-t.C:
		return nil
	}
}

// unreachable names the hostname and each check that never passed, with
// what it last saw.
func unreachable(host string, bound time.Duration, resolvers []Resolver, resolved []bool, status []string, last []error, all bool, probeLast error) error {
	var failed []string
	for i, resolver := range resolvers {
		if resolved[i] {
			continue
		}
		check := "it never resolved through " + resolver.Name()
		if status[i] != "" {
			check += " (last DNS status: " + status[i] + ")"
		}
		if last[i] != nil {
			check += " (last: " + last[i].Error() + ")"
		}
		failed = append(failed, check)
	}
	if all {
		check := "a probe through its public URL never reached the run's listener"
		if probeLast != nil {
			check += " (last: " + probeLast.Error() + ")"
		}
		failed = append(failed, check)
	} else {
		failed = append(failed, "no probe was sent, as a probe waits for every resolver")
	}
	return fmt.Errorf("%w within %s: %s: %s", ErrUnreachable, bound, host, strings.Join(failed, "; "))
}

// probes records the nonces of the probes the listener received.
type probes struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (p *probes) router() http.Handler {
	r := chi.NewRouter()
	r.Get(ProbePath+"{nonce}", func(w http.ResponseWriter, req *http.Request) {
		p.mu.Lock()
		p.seen[chi.URLParam(req, "nonce")] = true
		p.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	return r
}

func (p *probes) saw(nonce string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen[nonce]
}

// NameServers asks for name's NS records and returns the name servers the
// answer holds, and the DNS status of the answer: a NOERROR answer without
// a name server says so, as an NXDOMAIN answer names its own status.
func (d DoH) NameServers(ctx context.Context, name string) ([]string, string, error) {
	a, err := d.query(ctx, name, "NS")
	if err != nil {
		return nil, "", err
	}
	if a.Status != dnsNoError {
		return nil, statusName(a.Status), nil
	}
	var servers []string
	for _, rr := range a.Answer {
		if rr.Type == dnsNS && rr.Data != "" {
			servers = append(servers, rr.Data)
		}
	}
	if len(servers) == 0 {
		return nil, statusName(a.Status) + " with no name server", nil
	}
	return servers, statusName(a.Status), nil
}

// query asks the API for name's records of type and decodes its answer.
func (d DoH) query(ctx context.Context, name, typ string) (dnsAnswer, error) {
	endpoint, err := url.Parse(d.Endpoint)
	if err != nil {
		return dnsAnswer{}, fmt.Errorf("%s's endpoint: %w", d.Label, err)
	}
	q := endpoint.Query()
	q.Set("name", name)
	q.Set("type", typ)
	endpoint.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return dnsAnswer{}, fmt.Errorf("%s: %w", d.Label, err)
	}
	req.Header.Set("Accept", "application/dns-json")
	client := d.Client
	if client == nil {
		client = &http.Client{Timeout: reachRequestBound}
	}
	resp, err := client.Do(req)
	if err != nil {
		return dnsAnswer{}, fmt.Errorf("%s: %w", d.Label, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return dnsAnswer{}, fmt.Errorf("%s %w %s", d.Label, errAnswered, resp.Status)
	}
	var a dnsAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&a); err != nil {
		return dnsAnswer{}, fmt.Errorf("%s's answer: %w", d.Label, err)
	}
	return a, nil
}
