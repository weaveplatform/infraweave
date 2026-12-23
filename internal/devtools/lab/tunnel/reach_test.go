package tunnel_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/vcslive"
)

const reachPublic = "https://unit-reach.trycloudflare.com"

// lateResolver resolves the hostname from its after-th query on, and
// until then answers with status when it has one.
type lateResolver struct {
	name   string
	status string
	after  int // 0 never resolves
	mu     sync.Mutex
	asked  int
}

func (r *lateResolver) Name() string { return r.name }

func (r *lateResolver) Resolves(_ context.Context, host string) (bool, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked++
	if host != "unit-reach.trycloudflare.com" {
		return false, "", errors.New("asked for another name")
	}
	if r.after > 0 && r.asked >= r.after {
		return true, "NOERROR", nil
	}
	return false, r.status, nil
}

// reachFixture is a Reach on a fake clock whose listener is on a free
// loopback port. Its client is the tunnel: it forwards each probe to that
// listener, unless dropped is set, when it answers 200 itself as an edge
// that reached no origin does.
type reachFixture struct {
	reach   tunnel.Reach
	now     time.Time
	waited  time.Duration
	address string
	probes  int
	dropped bool
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newReachFixture(t *testing.T, resolvers ...tunnel.Resolver) *reachFixture {
	t.Helper()
	f := &reachFixture{now: time.Date(2026, 12, 15, 23, 56, 38, 0, time.UTC)}
	f.reach = tunnel.Reach{
		Resolvers: resolvers,
		Listen: func(ctx context.Context, _ string) (net.Listener, error) {
			l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
			if err == nil {
				f.address = l.Addr().String()
			}
			return l, err
		},
		Client: &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			f.probes++
			if r.URL.Host != "unit-reach.trycloudflare.com" || !strings.HasPrefix(r.URL.Path, tunnel.ProbePath) {
				return nil, errors.New("the probe asked for another URL")
			}
			if f.dropped {
				return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
			origin := r.Clone(r.Context())
			origin.URL.Scheme, origin.URL.Host, origin.Host = "http", f.address, ""
			return http.DefaultTransport.RoundTrip(origin)
		})},
		Now: func() time.Time { return f.now },
		Wait: func(_ context.Context, d time.Duration) error {
			f.now = f.now.Add(d)
			f.waited += d
			return nil
		},
	}
	return f
}

// An origin that already has a server keeps it: that server records the
// probe itself, and no second listener opens.
func TestUnitAServedOriginIsProvedByItsOwnServer(t *testing.T) {
	f := newReachFixture(t, &lateResolver{name: "Cloudflare 1.1.1.1", after: 2})
	var handler http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(server.Close)
	f.address = server.Listener.Addr().String()
	f.reach.Listen = func(context.Context, string) (net.Listener, error) {
		t.Error("a second listener was opened")
		return nil, net.ErrClosed
	}
	if err := f.reach.ProveServed(t.Context(), reachPublic, func(h http.Handler) { handler = h }); err != nil {
		t.Fatalf("ProveServed = %v", err)
	}
	if f.waited != tunnel.ReachPoll || f.probes != 1 {
		t.Errorf("waited %s and sent %d probes", f.waited, f.probes)
	}
	if err := f.reach.ProveServed(t.Context(), "http://plain.example", nil); !errors.Is(err, tunnel.ErrUnreachable) {
		t.Errorf("a URL that is not https = %v", err)
	}
}

// A hostname the public resolvers learn late is waited for; the probe is
// sent once every resolver resolves it, and its arrival at the listener
// ends the wait.
func TestUnitAQuickTunnelThatResolvesLateIsProvedReachable(t *testing.T) {
	cloudflare := &lateResolver{name: "Cloudflare 1.1.1.1", after: 1}
	publicDNS := &lateResolver{name: "Google 8.8.8.8", after: 3}
	f := newReachFixture(t, cloudflare, publicDNS)
	if err := f.reach.Prove(t.Context(), reachPublic, "127.0.0.1:8765"); err != nil {
		t.Fatalf("Prove = %v", err)
	}
	if f.waited != 2*tunnel.ReachPoll {
		t.Errorf("waited %s; want two polls while Google 8.8.8.8 learned the name", f.waited)
	}
	if cloudflare.asked != 1 || publicDNS.asked != 3 {
		t.Errorf("asked Cloudflare %d and Google 8.8.8.8 %d times; a resolver that resolved is not asked again", cloudflare.asked, publicDNS.asked)
	}
	if f.probes != 1 {
		t.Errorf("sent %d probes; want one, after both resolved", f.probes)
	}
	// The listener is closed, so the run's ingress can listen there next.
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", f.address)
	if err != nil {
		t.Fatalf("the probe listener's address is still held: %v", err)
	}
	_ = l.Close()
}

// A hostname that never resolves fails at the bound, naming the hostname
// and the resolver that never resolved it, and sends no probe.
func TestUnitAQuickTunnelThatNeverResolvesFailsNamingTheHostname(t *testing.T) {
	f := newReachFixture(t, &lateResolver{name: "Cloudflare 1.1.1.1", after: 1}, &lateResolver{name: "Google 8.8.8.8"})
	err := f.reach.Prove(t.Context(), reachPublic, "127.0.0.1:8765")
	if !errors.Is(err, tunnel.ErrUnreachable) {
		t.Fatalf("Prove = %v; want ErrUnreachable", err)
	}
	for _, want := range []string{"unit-reach.trycloudflare.com", "within 10m0s", "it never resolved through Google 8.8.8.8", "no probe was sent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Prove = %v; want it to say %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "through Cloudflare") {
		t.Errorf("Prove = %v; Cloudflare resolved the name", err)
	}
	if f.probes != 0 {
		t.Errorf("sent %d probes before every resolver resolved", f.probes)
	}
	if f.waited < tunnel.ReachBound-tunnel.ReachPoll || f.waited > tunnel.ReachBound {
		t.Errorf("waited %s; want the bound, %s", f.waited, tunnel.ReachBound)
	}
}

// An answer through the public URL is not proof: a probe the listener
// never records fails at the bound, naming the last answer.
func TestUnitAQuickTunnelWhoseProbeNeverReachesTheListenerFails(t *testing.T) {
	f := newReachFixture(t, &lateResolver{name: "Cloudflare 1.1.1.1", after: 1}, &lateResolver{name: "Google 8.8.8.8", after: 1})
	f.dropped = true
	f.reach.Bound = time.Minute
	err := f.reach.Prove(t.Context(), reachPublic, "127.0.0.1:8765")
	if !errors.Is(err, tunnel.ErrUnreachable) {
		t.Fatalf("Prove = %v; want ErrUnreachable", err)
	}
	for _, want := range []string{"unit-reach.trycloudflare.com", "a probe through its public URL never reached the run's listener", "answered 200 OK"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Prove = %v; want it to say %q", err, want)
		}
	}
	if f.probes < 2 {
		t.Errorf("sent %d probes; want one each round", f.probes)
	}
}

func TestUnitReachRefusesAURLWithoutAnHTTPSHostname(t *testing.T) {
	f := newReachFixture(t, &lateResolver{name: "Cloudflare 1.1.1.1", after: 1})
	for _, public := range []string{"http://unit-reach.trycloudflare.com", "https://", "::"} {
		if err := f.reach.Prove(t.Context(), public, "127.0.0.1:8765"); !errors.Is(err, tunnel.ErrUnreachable) {
			t.Errorf("Prove(%q) = %v; want ErrUnreachable", public, err)
		}
	}
	if f.address != "" {
		t.Error("Prove listened for a URL it refuses")
	}
}

func TestUnitReachFailsWhenTheOriginCannotBeListenedOn(t *testing.T) {
	f := newReachFixture(t)
	f.reach.Listen = func(context.Context, string) (net.Listener, error) { return nil, errors.New("address in use") }
	err := f.reach.Prove(t.Context(), reachPublic, "127.0.0.1:8765")
	if !errors.Is(err, tunnel.ErrUnreachable) || !strings.Contains(err.Error(), "127.0.0.1:8765") {
		t.Errorf("Prove = %v; want ErrUnreachable naming the origin", err)
	}
}

func TestUnitReachStopsWhenItsWaitIsCancelled(t *testing.T) {
	f := newReachFixture(t, &lateResolver{name: "Google 8.8.8.8"})
	f.reach.Wait = func(context.Context, time.Duration) error { return context.Canceled }
	err := f.reach.Prove(t.Context(), reachPublic, "127.0.0.1:8765")
	if !errors.Is(err, tunnel.ErrUnreachable) || !errors.Is(err, context.Canceled) {
		t.Errorf("Prove = %v; want ErrUnreachable wrapping the cancellation", err)
	}
}

// dohServer is a DNS JSON API that answers every query with answer, after
// checking the query is one Resolves sends.
func dohServer(t *testing.T, status int, answer string) string {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/dns-query", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Accept") != "application/dns-json" || req.URL.Query().Get("type") != "A" ||
			req.URL.Query().Get("name") != "unit-reach.trycloudflare.com" {
			http.Error(w, "unexpected query", http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return s.URL + "/dns-query"
}

func TestUnitADoHResolverReadsTheJSONAnswer(t *testing.T) {
	for _, c := range []struct {
		name, answer string
		status       int
		resolves     bool
		fails        bool
		dns          string
	}{
		{
			name: "an A record", status: http.StatusOK, resolves: true, dns: "NOERROR",
			answer: `{"Status":0,"Answer":[{"name":"unit-reach.trycloudflare.com","type":1,"TTL":300,"data":"104.16.230.132"}]}`,
		},
		{
			name: "an AAAA record", status: http.StatusOK, resolves: true, dns: "NOERROR",
			answer: `{"Status":0,"Answer":[{"type":28,"data":"2606:4700::6810:e684"}]}`,
		},
		{
			name: "a name that does not exist yet", status: http.StatusOK, dns: "NXDOMAIN",
			answer: `{"Status":3,"Authority":[{"name":"trycloudflare.com","type":6,"TTL":60,"data":"kevin.ns.cloudflare.com."}]}`,
		},
		{
			name: "a CNAME without an address", status: http.StatusOK, dns: "NOERROR with no address",
			answer: `{"Status":0,"Answer":[{"type":5,"data":"elsewhere.example."}]}`,
		},
		{
			name: "a server failure", status: http.StatusOK, dns: "SERVFAIL",
			answer: `{"Status":2}`,
		},
		{
			name: "another status by its number", status: http.StatusOK, dns: "status 5",
			answer: `{"Status":5}`,
		},
		{name: "a server error", status: http.StatusInternalServerError, answer: "down", fails: true},
		{name: "an answer that is not JSON", status: http.StatusOK, answer: "<html>", fails: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := tunnel.DoH{Label: "unit", Endpoint: dohServer(t, c.status, c.answer)}
			ok, dns, err := d.Resolves(t.Context(), "unit-reach.trycloudflare.com")
			if ok != c.resolves || (err != nil) != c.fails || dns != c.dns {
				t.Errorf("Resolves = %t, %q, %v; want %t, %q, failing %t", ok, dns, err, c.resolves, c.dns, c.fails)
			}
			if err != nil && !strings.Contains(err.Error(), "unit") {
				t.Errorf("Resolves = %v; want it to name the resolver", err)
			}
		})
	}
	if _, _, err := (tunnel.DoH{Label: "unit", Endpoint: "::"}).Resolves(t.Context(), "unit-reach.trycloudflare.com"); err == nil {
		t.Error("an endpoint that is not a URL resolved")
	}
}

// The public resolvers are two operators', each reached at its address.
func TestUnitThePublicResolversAreTwoOperatorsAddresses(t *testing.T) {
	names := make([]string, 0, len(tunnel.PublicResolvers()))
	for _, r := range tunnel.PublicResolvers() {
		names = append(names, r.Name())
		d, ok := r.(tunnel.DoH)
		if !ok || !strings.HasPrefix(d.Endpoint, "https://1.1.1.1/") && !strings.HasPrefix(d.Endpoint, "https://8.8.8.8/") {
			t.Errorf("resolver %q is not a DoH API at a public resolver's address", r.Name())
		}
	}
	if strings.Join(names, ",") != "Cloudflare 1.1.1.1,Google 8.8.8.8" {
		t.Errorf("public resolvers = %v", names)
	}
}

// A gherkin feature scenario retries Bitbucket Cloud's refusal of an
// unresolvable hook URL for as long as infraweave-lab waits for the tunnel
// to resolve.
func TestUnitTheHookResolutionRetryIsTheReachBound(t *testing.T) {
	if vcslive.ResolutionBound != tunnel.ReachBound {
		t.Errorf("vcslive.ResolutionBound = %s; want tunnel.ReachBound, %s", vcslive.ResolutionBound, tunnel.ReachBound)
	}
}

// On the real clock the wait still ends at its bound, and a cancelled
// context ends it at once.
func TestUnitReachOnTheClockEndsAtItsBoundOrItsContext(t *testing.T) {
	f := newReachFixture(t, &lateResolver{name: "Google 8.8.8.8"})
	f.reach.Now, f.reach.Wait = nil, nil
	f.reach.Bound, f.reach.Poll = 30*time.Millisecond, 5*time.Millisecond
	if err := f.reach.Prove(t.Context(), reachPublic, "127.0.0.1:8765"); !errors.Is(err, tunnel.ErrUnreachable) ||
		!strings.Contains(err.Error(), "within 30ms") {
		t.Errorf("Prove = %v; want ErrUnreachable at the bound", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.reach.Bound = time.Hour
	if err := f.reach.Prove(ctx, reachPublic, "127.0.0.1:8765"); !errors.Is(err, context.Canceled) {
		t.Errorf("Prove = %v; want the cancellation", err)
	}
}

// A probe the tunnel cannot send is named in the error, not taken for an
// arrival.
func TestUnitAProbeThatCannotBeSentIsNamed(t *testing.T) {
	f := newReachFixture(t, &lateResolver{name: "Google 8.8.8.8", after: 1})
	f.reach.Client = &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})}
	f.reach.Bound = time.Minute
	err := f.reach.Prove(t.Context(), reachPublic, "127.0.0.1:8765")
	if !errors.Is(err, tunnel.ErrUnreachable) || !strings.Contains(err.Error(), "the probe:") || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("Prove = %v; want the probe's failure named", err)
	}
}

// A hostname that never resolves fails naming, for each resolver, the DNS
// status of its last answer, and a name that exists with no address reads
// differently from one that does not exist.
func TestUnitTheReachWaitNamesTheLastDNSStatus(t *testing.T) {
	f := newReachFixture(t,
		&lateResolver{name: "Cloudflare 1.1.1.1", status: "NXDOMAIN"},
		&lateResolver{name: "Google 8.8.8.8", status: "NOERROR with no address"})
	err := f.reach.Prove(t.Context(), reachPublic, "127.0.0.1:8765")
	if !errors.Is(err, tunnel.ErrUnreachable) {
		t.Fatalf("Prove = %v; want ErrUnreachable", err)
	}
	for _, want := range []string{
		"it never resolved through Cloudflare 1.1.1.1 (last DNS status: NXDOMAIN)",
		"it never resolved through Google 8.8.8.8 (last DNS status: NOERROR with no address)",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Prove = %v; want it to say %q", err, want)
		}
	}
}

// nsServer is a DNS JSON API that answers every NS query for
// zone.example.test with answer.
func nsServer(t *testing.T, status int, answer string) string {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/dns-query", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Accept") != "application/dns-json" || req.URL.Query().Get("type") != "NS" ||
			req.URL.Query().Get("name") != "zone.example.test" {
			http.Error(w, "unexpected query", http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return s.URL + "/dns-query"
}

func TestUnitADoHResolverReadsAZonesNameServers(t *testing.T) {
	for _, c := range []struct {
		name, answer string
		status       int
		servers      []string
		fails        bool
		dns          string
	}{
		{
			name: "a delegated zone", status: http.StatusOK, servers: []string{"ns-1.awsdns-01.org.", "ns-2.awsdns-02.net."}, dns: "NOERROR",
			answer: `{"Status":0,"Answer":[{"name":"zone.example.test.","type":2,"TTL":300,"data":"ns-1.awsdns-01.org."},` +
				`{"type":2,"data":"ns-2.awsdns-02.net."},{"type":5,"data":"elsewhere.example."}]}`,
		},
		{
			name: "a name that does not exist", status: http.StatusOK, dns: "NXDOMAIN",
			answer: `{"Status":3,"Authority":[{"name":"example.test.","type":6,"TTL":60,"data":"ns.example.test."}]}`,
		},
		{name: "a name without name servers", status: http.StatusOK, dns: "NOERROR with no name server", answer: `{"Status":0}`},
		{name: "a server error", status: http.StatusInternalServerError, answer: "down", fails: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := tunnel.DoH{Label: "unit", Endpoint: nsServer(t, c.status, c.answer)}
			servers, dns, err := d.NameServers(t.Context(), "zone.example.test")
			if !slices.Equal(servers, c.servers) || (err != nil) != c.fails || dns != c.dns {
				t.Errorf("NameServers = %q, %q, %v; want %q, %q, failing %t", servers, dns, err, c.servers, c.dns, c.fails)
			}
			if err != nil && !strings.Contains(err.Error(), "unit") {
				t.Errorf("NameServers = %v; want it to name the resolver", err)
			}
		})
	}
}
