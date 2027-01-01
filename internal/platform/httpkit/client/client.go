package client

import (
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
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
	Slack               Dependency = "slack"
	Teams               Dependency = "teams"
	Webhook             Dependency = "webhook"
	OIDC                Dependency = "oidc"
	SAML                Dependency = "saml"
	GitHubOAuth         Dependency = "github_oauth"
	RegistrySource      Dependency = "registry.source"
	VendorIndex         Dependency = "vendor.index"
)

// Transport sends requests to Dependency through Next.
type Transport struct {
	Dependency Dependency
	// Next sends the request; nil is http.DefaultTransport.
	Next http.RoundTripper
}

// RoundTrip sends r and records its span, which ends with the answer's
// headers.
func (t Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	next := t.Next
	if next == nil {
		next = http.DefaultTransport
	}
	tracer := trace.SpanFromContext(r.Context()).TracerProvider().Tracer("infraweave/client")
	ctx, span := tracer.Start(r.Context(), r.Method, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
		attribute.String("infraweave.dependency", string(t.Dependency)),
		attribute.String("http.request.method", r.Method),
		attribute.String("server.address", r.URL.Hostname()),
	))
	defer span.End()
	resp, err := next.RoundTrip(r.WithContext(ctx))
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return resp, err //nolint:wrapcheck // the caller's client names the request
	}
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode >= http.StatusBadRequest {
		span.SetStatus(codes.Error, "")
	}
	return resp, nil
}

// Doer is Transport for an SDK that takes a whole client, such as AWS's,
// whose own client keeps the settings the SDK resolved for it.
type Doer struct {
	Dependency Dependency
	Next       interface {
		Do(r *http.Request) (*http.Response, error)
	}
}

// Do sends r as Transport.RoundTrip does.
func (d Doer) Do(r *http.Request) (*http.Response, error) {
	return Transport{d.Dependency, roundTrip(d.Next.Do)}.RoundTrip(r)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
