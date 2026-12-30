package onboard

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/weaveplatform/infraweave/pkg/client/api"
	"github.com/weaveplatform/infraweave/pkg/client/operator"
)

const (
	// requestTimeout bounds one request, its body included.
	requestTimeout = 30 * time.Second
	bodyLimit      = 1 << 20
	// readAttempts is how often a read that never reached the platform is
	// sent: the load balancer in front of a cloud platform drops an
	// occasional connection.
	readAttempts = 3
	// longestAsked caps the wait a Retry-After asks for.
	longestAsked = 60 * time.Second
	// unsentWindow is how long a request that was never sent, because its
	// host did not resolve or no connection to it was set up, is sent again
	// whatever its method: readiness passes on the first resolver that
	// answers, and others keep the negative answer they cached before the
	// record existed for up to the zone's negative TTL, the lesser of its
	// SOA record's TTL and minimum: 300 seconds on the Azure and Google Cloud
	// zones and 900 on the Route 53 one.
	unsentWindow   = 930 * time.Second
	unsentInterval = 10 * time.Second
	// sessionCookie is the suffix of the platform's session cookie, whose
	// __Host- prefix the jar keeps.
	sessionCookie = "infraweave_session"
)

// Refused is a step the platform or the identity provider did not
// complete. Its text names the step and the HTTP status, or the kind of
// transport failure, and never a host, URL, body or secret. A refused
// deletion also carries the platform's reason, which says what still
// holds the thing it would not delete.
type Refused struct {
	Step   string
	Status int
	// Detail is the detail of the problem the platform answered a
	// deletion with, as one line of at most detailLimit bytes; empty for
	// every other step, whose answers may echo what was sent.
	Detail string
	// Cause is the kind of transport failure, when the request got no
	// answer.
	Cause string
}

func (r *Refused) Error() string {
	switch {
	case r.Status != 0 && r.Detail != "":
		return r.Step + " answered " + strconv.Itoa(r.Status) + ": " + r.Detail
	case r.Status != 0:
		return r.Step + " answered " + strconv.Itoa(r.Status)
	case r.Cause != "":
		return r.Step + " failed (" + r.Cause + ")"
	}
	return r.Step + " failed"
}

func refused(step string) error { return &Refused{Step: step} }

// clock is what waits between attempts; tests replace it.
type clock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func realClock() clock {
	return clock{now: time.Now, sleep: func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait: %w", ctx.Err())
		case <-t.C:
			return nil
		}
	}}
}

// browser is one cookie jar against the platform and its identity
// provider. It never follows a redirect itself: each hop is checked to
// stay on the platform or the provider.
type browser struct {
	origin   string
	http     *http.Client
	clock    clock
	unsent   time.Duration
	progress func(string)
	api      *api.Client
	operator *operator.Client
}

func newBrowser(c *Config) *browser {
	jar, _ := cookiejar.New(nil) // New never fails without options
	transport := c.transport
	if transport == nil {
		t := &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			TLSClientConfig:   &tls.Config{RootCAs: c.RootCAs, MinVersion: tls.VersionTLS12},
			DisableKeepAlives: c.fresh,
		}
		if c.Dial != nil {
			t.Proxy, t.DialContext = nil, c.Dial
		}
		transport = t
	}
	b := &browser{
		origin: strings.TrimRight(c.Platform.PublicURL, "/"),
		http: &http.Client{
			Transport: transport, Jar: jar, Timeout: requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		clock: c.clock, unsent: c.unsent, progress: c.Progress,
	}
	if b.clock.now == nil {
		b.clock = realClock()
	}
	b.api, _ = api.NewClient(b.origin+"/api/v1", api.WithHTTPClient(b))                     // a parsed origin never fails
	b.operator, _ = operator.NewClient(b.origin+"/operator/v1", operator.WithHTTPClient(b)) // nor here
	return b
}

// Do sends req as the generated clients' doer: a write carries the
// platform's Origin, which a cookie-authenticated write needs and a bearer
// one ignores, and a POST to the API an idempotency key.
func (b *browser) Do(req *http.Request) (*http.Response, error) {
	req.Header.Set("Accept", "application/json")
	if req.Method != http.MethodGet {
		req.Header.Set("Origin", b.origin)
	}
	if req.Method == http.MethodPost && strings.HasPrefix(req.URL.String(), b.origin+"/api/") &&
		req.Header.Get("Idempotency-Key") == "" {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	return b.send(req)
}

// send sends req, again while its host is unresolved or no connection to it
// can be set up, and a read again after any other transport failure or an
// answer another attempt can change.
func (b *browser) send(req *http.Request) (*http.Response, error) {
	ctx, connected := req.Context(), false
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected = true },
	}))
	until := b.clock.now().Add(b.unsent)
	for attempt := 1; ; {
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, fmt.Errorf("request body: %w", err)
			}
			req.Body = body
		}
		connected = false
		resp, err := b.http.Do(req) //nolint:gosec // the request goes to the platform or its identity provider
		if err == nil {
			if attempt == readAttempts || b.unsent < 0 || !sendAgain(req, resp.StatusCode) {
				return resp, nil
			}
			pause := max(asked(resp.Header), time.Duration(attempt)*time.Second)
			if werr := b.clock.sleep(ctx, pause); werr != nil {
				return resp, nil //nolint:nilerr // the answer says more than the end of the wait
			}
			_ = resp.Body.Close()
			attempt++
			continue
		}
		err = fmt.Errorf("send: %w", err)
		switch {
		case unsent(err, connected):
			if !b.clock.now().Before(until) {
				return nil, err
			}
			if werr := b.clock.sleep(ctx, unsentInterval); werr != nil {
				return nil, err
			}
		case req.Method != http.MethodGet || attempt == readAttempts || b.unsent < 0:
			// Only a read is sent twice: a write may have landed.
			return nil, err
		default:
			if werr := b.clock.sleep(ctx, time.Duration(attempt)*time.Second); werr != nil {
				return nil, err
			}
			attempt++
		}
	}
}

// sendAgain reports whether req is sent again after the answer status: any
// request the rate limit refused, and after a gateway's failure one that
// cannot act twice, a read or a write with an idempotency key.
func sendAgain(req *http.Request, status int) bool {
	switch status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return req.Method == http.MethodGet || req.Header.Get("Idempotency-Key") != ""
	}
	return false
}

// asked is the wait of h's Retry-After in seconds, at most longestAsked.
func asked(h http.Header) time.Duration {
	n, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || n < 0 {
		return 0
	}
	return min(time.Duration(n)*time.Second, longestAsked)
}

// unsent reports whether err means the request never left: its host did not
// resolve, or no connection to it was set up, TLS included. A certificate
// that fails verification is an answer and not such a failure.
func unsent(err error, connected bool) bool {
	return !connected && cause(err) != untrusted
}

// untrusted is the cause of a certificate that fails verification.
const untrusted = "untrusted certificate"

// cause names the kind of a transport failure without quoting the host,
// URL or anything the platform said.
func cause(err error) string {
	var (
		dns     *net.DNSError
		unknown x509.UnknownAuthorityError
		invalid x509.CertificateInvalidError
		host    x509.HostnameError
		netErr  net.Error
	)
	switch {
	case errors.As(err, &dns):
		return "unresolved"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection reset"
	case errors.As(err, &unknown), errors.As(err, &invalid), errors.As(err, &host):
		return untrusted
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	}
	return "transport"
}

// answer is one response: its status, headers and at most bodyLimit bytes
// of its body.
type answer struct {
	status int
	header http.Header
	body   []byte
}

// call reports step, then sends it through send and refuses any status not
// in expect.
func (b *browser) call(step string, send func() (*http.Response, error), expect ...int) (answer, error) {
	return b.answered(step, false, send, expect...)
}

// explained is call for a deletion: a refusal keeps the platform's reason.
func (b *browser) explained(step string, send func() (*http.Response, error), expect ...int) (answer, error) {
	return b.answered(step, true, send, expect...)
}

// detailLimit bounds the reason a Refused keeps.
const detailLimit = 200

// problemDetail is the detail of a problem answer, as one line of at most
// detailLimit bytes, and empty for any other answer.
func problemDetail(header http.Header, body []byte) string {
	kind, _, _ := mime.ParseMediaType(header.Get("Content-Type"))
	var problem struct {
		Detail string `json:"detail"`
	}
	if kind != "application/problem+json" || json.Unmarshal(body, &problem) != nil {
		return ""
	}
	line := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, problem.Detail)), " ")
	if len(line) > detailLimit {
		line = strings.ToValidUTF8(line[:detailLimit], "")
	}
	return line
}

// answered sends one step and reads its answer, which must carry one of
// the expected statuses; explain keeps a refusal's problem detail.
func (b *browser) answered(step string, explain bool, send func() (*http.Response, error), expect ...int) (answer, error) {
	if b.progress != nil {
		b.progress(step)
	}
	resp, err := send()
	if err != nil {
		var r *Refused
		if errors.As(err, &r) {
			return answer{}, err
		}
		return answer{}, &Refused{Step: step, Cause: cause(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return answer{}, &Refused{Step: step, Cause: cause(err)}
	}
	for _, s := range expect {
		if resp.StatusCode == s {
			return answer{status: resp.StatusCode, header: resp.Header, body: body}, nil
		}
	}
	refusal := &Refused{Step: step, Status: resp.StatusCode}
	if explain {
		refusal.Detail = problemDetail(resp.Header, body)
	}
	return answer{}, refusal
}

// decode reads a JSON answer into out, refusing step on any other body.
func (a answer) decode(step string, out any) error {
	kind, _, _ := mime.ParseMediaType(a.header.Get("Content-Type"))
	if !strings.Contains(kind, "json") || json.Unmarshal(a.body, out) != nil {
		return &Refused{Step: step, Status: a.status}
	}
	return nil
}

// get sends a plain GET to u, which may be on the identity provider.
func (b *browser) get(ctx context.Context, step, u string, expect ...int) (answer, error) {
	return b.call(step, func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, refused(step)
		}
		return b.Do(req)
	}, expect...)
}

// postForm posts form to u, which may be on the identity provider.
func (b *browser) postForm(ctx context.Context, step, u string, form url.Values, expect ...int) (answer, error) {
	return b.call(step, func() (*http.Response, error) {
		raw := []byte(form.Encode())
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
		if err != nil {
			return nil, refused(step)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return b.Do(req)
	}, expect...)
}

// hasSession reports whether the jar holds the platform's session cookie.
func (b *browser) hasSession() bool {
	u, err := url.Parse(b.origin + "/")
	if err != nil {
		return false
	}
	for _, c := range b.http.Jar.Cookies(u) {
		if strings.HasSuffix(c.Name, sessionCookie) {
			return true
		}
	}
	return false
}

// bearer is a request editor that authenticates with token.
func bearer(token string) func(context.Context, *http.Request) error {
	return func(_ context.Context, req *http.Request) error {
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}
