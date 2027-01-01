package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Dependency names a system infraweave calls. The list is fixed, so a name
// can label a metric.
type Dependency string

// The systems a server process calls over HTTP.
//
// ref: decision 0017 § "Outgoing dependencies"
const (
	GitHub              Dependency = "vcs.github"
	GitLab              Dependency = "vcs.gitlab"
	BitbucketCloud      Dependency = "vcs.bitbucket_cloud"
	BitbucketDatacenter Dependency = "vcs.bitbucket_datacenter"
	AzureDevOps         Dependency = "vcs.azure_devops"
	Git                 Dependency = "vcs.git"
	AWS                 Dependency = "cloud.aws"
	Azure               Dependency = "cloud.azure"
	GCP                 Dependency = "cloud.gcp"
	ObjectStore         Dependency = "objectstore"
	KEK                 Dependency = "kek"
	Signer              Dependency = "signer"
	Slack               Dependency = "slack"
	Teams               Dependency = "teams"
	Webhook             Dependency = "webhook"
	AuditWebhook        Dependency = "audit_webhook"
	AuditDestination    Dependency = "audit_destination"
	OIDC                Dependency = "oidc"
	SAML                Dependency = "saml"
	GitHubOAuth         Dependency = "github_oauth"
	RegistrySource      Dependency = "registry.source"
	VendorIndex         Dependency = "vendor.index"
)

// Dependencies are all of them.
var Dependencies = []Dependency{
	GitHub, GitLab, BitbucketCloud, BitbucketDatacenter, AzureDevOps, Git, AWS, Azure, GCP, ObjectStore, KEK, Signer,
	Slack, Teams, Webhook, AuditWebhook, AuditDestination, OIDC, SAML, GitHubOAuth, RegistrySource, VendorIndex,
}

// The outcomes of a call.
//
// ref: decision 0017 § "Outgoing dependencies"
const (
	outcomeOK           = "ok"
	outcomeUnauthorized = "unauthorized"
	outcomeThrottled    = "throttled"
	outcomeClientError  = "client_error"
	outcomeServerError  = "server_error"
	outcomeUnreachable  = "unreachable"
)

// recorder holds the instruments of the process's meter.
type recorder struct {
	requests metric.Int64Counter
	duration metric.Float64Histogram
}

// instruments are nil until Measure, and calls are then not counted. They
// belong to the process rather than to each transport because most transports
// are made deep inside an adapter, and a process has one meter.
var instruments atomic.Pointer[recorder]

// Measure counts and times every later call on m.
func Measure(m metric.Meter) error {
	requests, requestsErr := m.Int64Counter("infraweave.dependency.requests",
		metric.WithDescription("Calls to another system, by how they ended"), metric.WithUnit("{request}"))
	duration, durationErr := m.Float64Histogram("infraweave.dependency.duration",
		metric.WithDescription("Time another system took to answer with its headers, or to fail"), metric.WithUnit("s"))
	if err := errors.Join(requestsErr, durationErr); err != nil {
		return fmt.Errorf("outbound: %w", err)
	}
	instruments.Store(&recorder{requests: requests, duration: duration})
	return nil
}

func (r *recorder) record(ctx context.Context, d Dependency, outcome string, took time.Duration) {
	dependency := attribute.String("dependency", string(d))
	r.requests.Add(ctx, 1, metric.WithAttributes(dependency, attribute.String("outcome", outcome)))
	r.duration.Record(ctx, took.Seconds(), metric.WithAttributes(dependency))
}

// outcome is how a call that answered status ended.
func outcome(status int) string {
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return outcomeUnauthorized
	case status == http.StatusTooManyRequests:
		return outcomeThrottled
	case status >= http.StatusInternalServerError:
		return outcomeServerError
	case status >= http.StatusBadRequest:
		return outcomeClientError
	}
	return outcomeOK
}

// transport sends requests to dependency through next.
type transport struct {
	dependency Dependency
	next       http.RoundTripper
}

// Transport measures the calls to d that next sends; a nil next is New's. It
// panics on a name that is not in Dependencies, which is a mistake in the
// code that no input causes.
func Transport(d Dependency, next http.RoundTripper) http.RoundTripper {
	if !slices.Contains(Dependencies, d) {
		panic(fmt.Sprintf("outbound: %q is not a listed dependency", d))
	}
	if next == nil {
		next = base(nil)
	}
	return transport{d, next}
}

// New is a measured transport to d with the standard library's settings and
// its own connections, which trusts what config does; nil trusts the system.
func New(d Dependency, config *tls.Config) http.RoundTripper { return Transport(d, base(config)) }

// Direct is a measured transport to d that uses no proxy and gives up on a
// connection soon: for a cloud's metadata server, which answers on its own
// hosts alone.
func Direct(d Dependency) http.RoundTripper {
	t := base(nil)
	t.Proxy = nil
	t.DialContext = (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return Transport(d, t)
}

func base(config *tls.Config) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // the standard library's
	t.TLSClientConfig = config
	// The standard two would close and reopen connections under the parallel
	// calls a server makes to one provider.
	t.MaxIdleConnsPerHost = 10
	return t
}

// Client is a client over rt, a transport of this package or a chain that
// ends in one. The caller sets its timeout and redirects.
func Client(rt http.RoundTripper) *http.Client { return &http.Client{Transport: rt} }

// RoundTrip sends r, records its span, which ends with the answer's headers,
// and counts it.
func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	tracer := trace.SpanFromContext(r.Context()).TracerProvider().Tracer("infraweave/outbound")
	ctx, span := tracer.Start(r.Context(), r.Method, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
		attribute.String("infraweave.dependency", string(t.dependency)),
		attribute.String("http.request.method", r.Method),
		attribute.String("server.address", r.URL.Hostname()),
	))
	defer span.End()
	began, ended := time.Now(), outcomeUnreachable
	defer func() {
		if r := instruments.Load(); r != nil {
			r.record(ctx, t.dependency, ended, time.Since(began))
		}
	}()
	resp, err := t.next.RoundTrip(r.WithContext(ctx))
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return resp, err //nolint:wrapcheck // the caller's client names the request
	}
	ended = outcome(resp.StatusCode)
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode >= http.StatusBadRequest {
		span.SetStatus(codes.Error, "")
	}
	return resp, nil
}

// Doer is the client an SDK of AWS or Azure takes.
type Doer interface {
	Do(r *http.Request) (*http.Response, error)
}

// Wrap measures the calls to d that next sends, for an SDK whose own client
// has settings to keep; a nil next is a client over New.
func Wrap(d Dependency, next Doer) Doer {
	if next == nil {
		return Client(New(d, nil))
	}
	return doer{Transport(d, roundTrip(next.Do))}
}

type doer struct{ http.RoundTripper }

func (d doer) Do(r *http.Request) (*http.Response, error) {
	return d.RoundTrip(r) //nolint:wrapcheck // the SDK names the request
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
