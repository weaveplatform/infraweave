package hostedvcsproviders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

// RepositoryPrefix starts every repository name a run creates:
// infraweave-lab-<Unix time>-<run>, and the second ends -other.
const RepositoryPrefix = "infraweave-lab-"

// StaleAfter is how old a run repository is before a sweep deletes it.
const StaleAfter = 24 * time.Hour

// runRepository reads a run repository's creation time from its name.
var runRepository = regexp.MustCompile(`^` + RepositoryPrefix + `([0-9]+)-[0-9A-Za-z-]+$`)

// Stale reports whether name is a run repository made more than
// StaleAfter before now, as its name records: some providers record no
// creation time of their own.
func Stale(name string, now time.Time) bool {
	m := runRepository.FindStringSubmatch(name)
	if m == nil {
		return false
	}
	seconds, err := strconv.ParseInt(m[1], 10, 64)
	return err == nil && time.Unix(seconds, 0).Before(now.Add(-StaleAfter))
}

// Names are the two repositories of a run whose names end suffix.
func Names(suffix string) []string {
	return []string{RepositoryPrefix + suffix, RepositoryPrefix + suffix + "-other"}
}

// APIAttempts is how many times a provider API call is made when the
// provider answers with a server error or the connection fails; such
// answers are transient on the hosted services, and a call that keeps
// getting one fails naming each status.
const APIAttempts = 4

// APIBackoff is the wait before the second attempt, doubled before each
// later one.
const APIBackoff = 5 * time.Second

// apiLimit bounds an API response body the platform decodes.
const apiLimit = 8 << 20

// Request is one provider API call.
type Request struct {
	Method, URL string
	// Authorize sets the request's credentials.
	Authorize func(*http.Request)
	// Decode, when set, receives a 200's body as JSON.
	Decode any
	// Accept is the media type asked for; empty is application/json.
	// A page that serves HTML alone, such as GitLab's sign-in page,
	// answers a request for JSON 404.
	Accept string
}

// Call makes r through h's client and returns the status of the final
// answer. A server error and a failed connection are retried APIAttempts
// times with a backoff from APIBackoff; any other status is returned at
// once, and the caller decides what it means. The error never carries a
// response body, which can echo a credential.
func Call(ctx context.Context, h Host, r Request) (int, error) {
	wait := APIBackoff
	var failures []string
	for attempt := 1; ; attempt++ {
		status, err := call(ctx, h, r)
		if err == nil && status < http.StatusInternalServerError {
			return status, nil
		}
		failure := fmt.Sprintf("HTTP %d", status)
		if err != nil {
			failure = err.Error()
		}
		failures = append(failures, failure)
		if attempt == APIAttempts || ctx.Err() != nil {
			return status, fmt.Errorf("%w: %s %s failed %d times: %v", ErrAPI, r.Method, redactQuery(r.URL), attempt, failures)
		}
		h.Line(fmt.Sprintf("%s %s answered %s; retrying in %s", r.Method, redactQuery(r.URL), failure, wait))
		if err := h.Wait(ctx, wait); err != nil {
			return status, fmt.Errorf("%w: %s %s: %w", ErrAPI, r.Method, redactQuery(r.URL), err)
		}
		wait *= 2
	}
}

func call(ctx context.Context, h Host, r Request) (int, error) {
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, nil)
	if err != nil {
		return 0, fmt.Errorf("%w: %s %s: %w", ErrAPI, r.Method, redactQuery(r.URL), err)
	}
	accept := r.Accept
	if accept == "" {
		accept = "application/json"
	}
	req.Header.Set("Accept", accept)
	if r.Authorize != nil {
		r.Authorize(req)
	}
	client := h.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("the connection failed: %w", unwrapURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	body := io.LimitReader(resp.Body, apiLimit)
	if resp.StatusCode == http.StatusOK && r.Decode != nil {
		if err := json.NewDecoder(body).Decode(r.Decode); err != nil {
			return resp.StatusCode, fmt.Errorf("%w: %s %s: the answer is not the JSON expected: %w", ErrAPI, r.Method, redactQuery(r.URL), err)
		}
		return resp.StatusCode, nil
	}
	_, _ = io.Copy(io.Discard, body)
	return resp.StatusCode, nil
}

// redactQuery is u without its query, which never holds a credential here
// but is noise in a message.
func redactQuery(u string) string {
	for i, c := range u {
		if c == '?' {
			return u[:i]
		}
	}
	return u
}

// unwrapURL drops the *url.Error wrapper, whose text repeats the URL.
func unwrapURL(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// Expect fails unless status is one of want, naming the call.
func Expect(r Request, status int, want ...int) error {
	for _, w := range want {
		if status == w {
			return nil
		}
	}
	return fmt.Errorf("%w: %s %s answered HTTP %d", ErrAPI, r.Method, redactQuery(r.URL), status)
}

// Exists reports whether a GET of url finds what it names: true on 200,
// false on 404, and an error on any other answer.
func Exists(ctx context.Context, h Host, url string, authorize func(*http.Request)) (bool, error) {
	r := Request{Method: http.MethodGet, URL: url, Authorize: authorize}
	status, err := Call(ctx, h, r)
	if err != nil {
		return false, err
	}
	if status == http.StatusNotFound {
		return false, nil
	}
	return true, Expect(r, status, http.StatusOK)
}

// Delete deletes what url names: a 2xx answer, or 404 for what is already
// gone, succeeds.
func Delete(ctx context.Context, h Host, url string, authorize func(*http.Request)) error {
	r := Request{Method: http.MethodDelete, URL: url, Authorize: authorize}
	status, err := Call(ctx, h, r)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || status >= 200 && status < 300 {
		return nil
	}
	return Expect(r, status)
}

// SweepStale deletes, with remove, each of names that Stale finds more
// than a day old at h.Now, and returns the names it deleted. A nil remove
// deletes nothing and returns the names it would delete, which is how a
// dry run lists a sweep through the same rule.
func SweepStale(ctx context.Context, h Host, names []string, remove func(context.Context, string) error) ([]string, error) {
	var swept []string
	for _, name := range names {
		if !Stale(name, h.Now()) {
			continue
		}
		if remove == nil {
			swept = append(swept, name)
			continue
		}
		if err := remove(ctx, name); err != nil {
			return swept, err
		}
		swept = append(swept, name)
	}
	return swept, nil
}

// ReadbackBound is how long ReadBack waits for a repository the destroy
// deleted to stop answering, and ReadbackInterval how often it asks: a
// provider that deletes asynchronously, as GitHub does, still answers for
// a repository for a while after its delete succeeded.
const (
	ReadbackBound    = 2 * time.Minute
	ReadbackInterval = 5 * time.Second
)

// ReadBack checks each repository of r with exists, through h, until it
// is absent or ReadbackBound passes, and deletes, with remove, each that
// still exists then, so nothing of a run outlives the readback that
// reports it: those it found are the Remaining repositories, which fail
// the cleanup. It reads back each it deleted the same way and fails for
// one that still answers, since a delete's 404 is taken as success and
// a hosted provider can answer 404 for a repository it holds.
func ReadBack(ctx context.Context, h Host, r Readback, exists func(context.Context, string) (bool, error), remove func(context.Context, string) error) (Remaining, error) {
	out := Remaining{Repositories: []string{}, Hooks: []string{}}
	for _, name := range r.Repositories {
		found, err := lingers(ctx, h, name, exists)
		if err != nil {
			return out, err
		}
		if !found {
			continue
		}
		out.Repositories = append(out.Repositories, name)
		if err := remove(ctx, name); err != nil {
			return out, err
		}
		found, err = lingers(ctx, h, name, exists)
		if err != nil {
			return out, err
		}
		if found {
			return out, fmt.Errorf("%w: %s still answers after the readback deleted it", ErrAPI, name)
		}
	}
	return out, nil
}

// lingers reports whether the repository called name still exists once
// ReadbackBound has passed, asking every ReadbackInterval. It counts its
// checks as well as bounding the time, which keeps the bound where h's
// Wait returns at once.
func lingers(ctx context.Context, h Host, name string, exists func(context.Context, string) (bool, error)) (bool, error) {
	checks := int(ReadbackBound / ReadbackInterval)
	for i := 1; ; i++ {
		found, err := exists(ctx, name)
		if err != nil || !found {
			return found, err
		}
		if i >= checks {
			return true, nil
		}
		h.Line(fmt.Sprintf("%s still answers; reading it back again in %s", name, ReadbackInterval))
		if err := h.Wait(ctx, ReadbackInterval); err != nil {
			return true, fmt.Errorf("%w: read back %s: %w", ErrAPI, name, err)
		}
	}
}

// Bearer authorizes a request with token as a bearer token.
func Bearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

// Basic authorizes a request with user and password.
func Basic(user, password string) func(*http.Request) {
	return func(r *http.Request) { r.SetBasicAuth(user, password) }
}
