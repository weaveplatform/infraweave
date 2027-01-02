package outbound

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Subject is the integration a request is made for. Slack and Teams
// integrations have their account's ID, because an account has one of each.
type Subject struct {
	Account kernel.AccountID
	Kind    string
	ID      kernel.ULID
}

// installed are the systems the whole installation depends on. Their calls are
// recorded under their own names, whoever asks for them.
var installed = []Dependency{ObjectStore, KEK, Signer}

type subjectKey struct{}

// About is ctx for requests made for s. A subject without an ID is none,
// such as an integration that is being created.
func About(ctx context.Context, s Subject) context.Context {
	if s.ID.IsZero() {
		return ctx
	}
	return context.WithValue(ctx, subjectKey{}, s)
}

// For sends through next as requests made for s, for an SDK's client that
// serves one integration.
func For(s Subject, next http.RoundTripper) http.RoundTripper {
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		return next.RoundTrip(r.WithContext(About(r.Context(), s)))
	})
}

// Call is how a request made for a subject ended. Code and Message are empty
// unless the request failed.
type Call struct {
	Subject

	// Ended is the outcome, which Failed and Succeeded read.
	Ended string
	// Code is the HTTP status, the error a system names inside a successful
	// answer, or "unreachable".
	Code string
	// Message is the start of the system's answer, or why there was none. It
	// holds no value of the request's headers, query or form.
	Message string
}

// Failed reports whether the system refused infraweave's credential, broke, or
// did not answer. A throttled request and any other refusal are not failures:
// the system answered, and the request may have been at fault.
//
// ref: decision 0017 § "Integration status"
func (c Call) Failed() bool {
	return c.Ended == outcomeUnauthorized || c.Ended == outcomeServerError || c.Ended == outcomeUnreachable
}

// Succeeded reports whether the system did what was asked.
func (c Call) Succeeded() bool { return c.Ended == outcomeOK }

// Recorder is told of each call that failed or succeeded for a subject. It must
// not block, because the request's caller waits for it.
type Recorder interface {
	Record(c Call)
}

// kept belongs to the process, for the reason instruments do.
var kept atomic.Pointer[Recorder]

// Keep tells r of every later call.
func Keep(r Recorder) { kept.Store(&r) }

const (
	// maxMessage is how many characters of an answer are kept.
	maxMessage = 512
	// maxRead is how much of an answer is searched for the request's values
	// before it is cut, in bytes, so none is cut in half and left in.
	maxRead = 16 << 10
	// minSecret is the shortest value that is removed. A page number is
	// shorter, and its digit would be removed from every other number.
	minSecret = 4
)

// record tells the recorder how r, which got resp or err, ended.
func (t transport) record(r *http.Request, resp *http.Response, err error, ended, refused string) {
	to := kept.Load()
	if to == nil {
		return
	}
	about, ok := r.Context().Value(subjectKey{}).(Subject)
	if slices.Contains(installed, t.dependency) {
		// Work for an integration opens its secrets and stores its files too.
		about, ok = Subject{Kind: string(t.dependency)}, true
	}
	if !ok {
		return
	}
	if t.dependency == ObjectStore && err == nil && resp.StatusCode == http.StatusNotFound && noObject(peek(resp)) {
		ended = outcomeOK
	}
	c := Call{Subject: about, Ended: ended}
	switch {
	case c.Succeeded():
	case !c.Failed(), errors.Is(r.Context().Err(), context.Canceled):
		// Nobody waited for the answer, which says nothing of the system.
		return
	case err != nil:
		c.Code, c.Message = outcomeUnreachable, clean(err.Error(), r)
	default:
		c.Code = refused
		if c.Code == "" {
			c.Code = strconv.Itoa(resp.StatusCode)
		}
		c.Message = clean(string(peek(resp)), r)
	}
	(*to).Record(c)
}

// noObject reports whether a 404 of an object store says that the object, and
// not its bucket, doesn't exist. The store then works: it is how the health
// check, which asks for an object no one stores, sees it recover.
func noObject(answer []byte) bool {
	return bytes.Contains(answer, []byte("NoSuchKey")) || bytes.Contains(answer, []byte("BlobNotFound"))
}

// peek reads the start of resp's body and leaves the body as it was.
func peek(resp *http.Response) []byte {
	if resp.Body == nil {
		return nil
	}
	//nolint:errcheck // the caller, who reads the same body, meets the error again
	head, _ := io.ReadAll(io.LimitReader(resp.Body, maxRead))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	return head
}

const removed = "[removed]"

// clean is the start of text without any value r was sent with.
func clean(text string, r *http.Request) string {
	for _, v := range sent(r) {
		text = strings.ReplaceAll(text, v, removed)
	}
	text = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", ""))
	if runes := []rune(text); len(runes) > maxMessage {
		text = string(runes[:maxMessage])
	}
	return text
}

// sent are the values of r's headers, query, user information and form, and
// the credential inside an Authorization header, longest first so that no
// value is broken up by the removal of a shorter one.
func sent(r *http.Request) []string {
	var values []string
	for _, vs := range r.Header {
		values = append(values, vs...)
	}
	if scheme, credential, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok {
		values = append(values, credential)
		if pair, err := base64.StdEncoding.DecodeString(credential); err == nil && strings.EqualFold(scheme, "Basic") {
			name, password, _ := strings.Cut(string(pair), ":")
			values = append(values, string(pair), name, password)
		}
	}
	if password, ok := r.URL.User.Password(); ok {
		values = append(values, password)
	}
	for _, vs := range r.URL.Query() {
		values = append(values, vs...)
	}
	for _, vs := range form(r) {
		values = append(values, vs...)
	}
	for _, v := range slices.Clone(values) {
		values = append(values, url.QueryEscape(v))
	}
	values = slices.DeleteFunc(values, func(v string) bool { return len(v) < minSecret })
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	return values
}

// form is the form r was sent with, which GetBody reads a second time.
func form(r *http.Request) url.Values {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/x-www-form-urlencoded" || r.GetBody == nil {
		return nil
	}
	body, err := r.GetBody()
	if err != nil {
		return nil
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil
	}
	values, _ := url.ParseQuery(string(raw)) //nolint:errcheck // what does parse is removed
	return values
}
