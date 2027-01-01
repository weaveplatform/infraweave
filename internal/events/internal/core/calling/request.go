package calling

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // the older of the two signatures receivers know
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/platform/egress"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// The headers only this package sets.
const (
	signatureSHA256 = "X-Signature-256"
	signatureSHA1   = "X-Signature"
	own             = "X-Infraweave-"
	deliveryID      = own + "Delivery"
	eventKind       = own + "Event"
)

// field is one header line of a request. A secret one's value is never
// recorded.
type field struct {
	name, value string
	secret      bool
}

type request struct {
	method string
	fields []field
	body   []byte
}

// Signature is X-Signature-256's value for body.
func Signature(secret, body []byte) string { return "sha256=" + sign(sha256.New, secret, body) }

func sign(h func() hash.Hash, secret, body []byte) string {
	mac := hmac.New(h, secret)
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// reserved are the headers no webhook and no rule sets: this package's own,
// and those the HTTP client writes from the request itself.
func reserved(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case signatureSHA256, signatureSHA1, "Content-Length", "Transfer-Encoding", "Trailer", "Connection", "Host":
		return true
	}
	return strings.HasPrefix(http.CanonicalHeaderKey(name), own)
}

// compose builds the request for body. A header is taken from the first of
// these that has it, whatever its case: this package, ep's secret headers,
// rule, the defaults.
//
// ref: decision 0015 § "HTTP delivery"
func (s *Service) compose(ep Endpoint, m port.Message, rule policyapi.WebhookMessage, body []byte) (request, error) {
	r := request{method: http.MethodPost, body: body}
	if rule.Method != nil && *rule.Method != "" {
		r.method = strings.ToUpper(*rule.Method)
		if !httpguts.ValidHeaderFieldName(r.method) {
			return request{}, unsent("%q is not an HTTP method", *rule.Method)
		}
	}
	r.fields = []field{{name: deliveryID, value: m.DeliveryID().String()}, {name: eventKind, value: m.Event.Kind}}
	if ep.Secret != nil {
		if webhooks.ShortSecret(ep.Secret.Reveal()) {
			return request{}, unsent("the signing secret is shorter than the %d bytes FIPS 140-3 asks for", webhooks.MinFIPSSecret)
		}
		r.fields = append(r.fields, field{name: signatureSHA256, value: Signature(ep.Secret.Reveal(), body)})
		if s.d.SHA1 {
			r.fields = append(r.fields, field{name: signatureSHA1, value: "sha1=" + sign(sha1.New, ep.Secret.Reveal(), body)})
		}
	}
	set := map[string]bool{}
	for _, h := range ep.Headers {
		if !reserved(h.Name) {
			r.fields = append(r.fields, field{name: h.Name, value: string(h.Value.Reveal()), secret: true})
			set[strings.ToLower(h.Name)] = true
		}
	}
	add := func(name, value string) {
		if !reserved(name) && !set[strings.ToLower(name)] {
			r.fields = append(r.fields, field{name: name, value: value})
			set[strings.ToLower(name)] = true
		}
	}
	names := make([]string, 0, len(rule.Headers))
	for name := range rule.Headers {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		switch {
		case !httpguts.ValidHeaderFieldName(name):
			return request{}, unsent("%q is not the name of an HTTP header", name)
		case !httpguts.ValidHeaderFieldValue(rule.Headers[name]):
			return request{}, unsent("the value of the header %q holds a character an HTTP header can't carry", name)
		}
		add(name, rule.Headers[name])
	}
	add("Content-Type", "application/json")
	add("User-Agent", "infraweave-webhooks/"+s.d.Version)
	return r, nil
}

// outcome is how a request ended. Failure names neither the endpoint's
// credentials nor a secret. After is how long the endpoint asked to wait.
type outcome struct {
	status    int
	header    http.Header
	body      []byte
	failure   error
	retryable bool
	after     time.Duration
}

func (s *Service) send(ctx context.Context, ep Endpoint, r request) outcome {
	ctx, cancel := context.WithTimeout(ctx, s.d.Timeout)
	defer cancel()
	hide := redactorOf(ep)
	req, err := http.NewRequestWithContext(ctx, r.method, ep.URL, bytes.NewReader(r.body))
	if err != nil {
		return outcome{failure: failure("the endpoint is not a valid URL")}
	}
	for _, f := range r.fields {
		name := f.name
		// The client recognises its own headers by this spelling only.
		if strings.EqualFold(name, "User-Agent") {
			name = "User-Agent"
		}
		req.Header[name] = append(req.Header[name], f.value)
	}
	client := outbound.Client(s.d.Transport)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return s.unanswered(ctx, hide, err)
	}
	defer func() { _ = res.Body.Close() }()
	out := outcome{status: res.StatusCode, header: res.Header}
	// What the endpoint decided is in its status, so an answer that breaks
	// off afterwards changes nothing.
	body, _ := io.ReadAll(io.LimitReader(res.Body, int64(maxKept+hide.longest)))
	if encoding := res.Header.Get("Content-Encoding"); encoding == "" || strings.EqualFold(encoding, "identity") {
		// A secret can't be found in an encoded body.
		out.body = body
	}
	if out.status >= 200 && out.status <= 299 {
		return out
	}
	out.failure = failure(strings.TrimSpace(fmt.Sprintf("the endpoint answered HTTP %d %s", out.status, http.StatusText(out.status))))
	out.retryable = out.status >= 500 || out.status == http.StatusTooManyRequests
	if out.status == http.StatusTooManyRequests || out.status == http.StatusServiceUnavailable {
		out.after = s.wait(res.Header.Get("Retry-After"))
	}
	return out
}

// unanswered is a request without an answer. The client's own error quotes
// the endpoint, so only its cause is told.
func (s *Service) unanswered(ctx context.Context, hide redactor, err error) outcome {
	if blocked, ok := errors.AsType[*egress.Blocked](err); ok {
		return outcome{failure: blocked}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return outcome{failure: failure(fmt.Sprintf("the endpoint did not answer within %s", s.d.Timeout)), retryable: true}
	}
	if u, ok := errors.AsType[*url.Error](err); ok {
		err = u.Err
	}
	return outcome{failure: failure("the request failed: " + hide.text(err.Error())), retryable: true}
}

// wait reads a Retry-After, 0 when it says nothing useful.
func (s *Service) wait(header string) time.Duration {
	if seconds, err := strconv.ParseInt(header, 10, 32); err == nil {
		return max(0, time.Duration(seconds)*time.Second)
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(0, at.Sub(s.d.Now()))
	}
	return 0
}
