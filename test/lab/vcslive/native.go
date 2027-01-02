package vcslive

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// ErrNative reports the operation and, for a refused request, the status, the
// provider's headers that say why (the permissions it would accept, when to
// retry and the rate limit left), and its message and error codes. The
// request URL, credentials and the rest of an answer stay out of the lab's public failures.
var ErrNative = errors.New("vcs lab: native provider verification failed")

// refusedStatus is the status of a provider's answer that is no success. Its
// text is what every refusal's failure begins with.
type refusedStatus int

func (s refusedStatus) Error() string { return "status" + strconv.Itoa(int(s)) }

// errStatusNotFound marks a provider's 404 answer, so a reader can tell a
// resource the provider no longer has from one it failed to serve.
const errStatusNotFound = refusedStatus(http.StatusNotFound)

// errStatusThrottled marks a provider's 429 answer.
const errStatusThrottled = refusedStatus(http.StatusTooManyRequests)

// Native is the lab's verification client, independent of product adapters.
// On GitHub its API requests carry the dedicated App's installation token,
// since the organization's admin token holds neither Checks nor Pull
// requests; Git pushes carry the credentials each is given.
type Native struct {
	Provider, Host, Namespace, Repository, User string
	// HookURL is the webhook URL of the scenario's integration. On Azure DevOps
	// it names the service hook subscriptions whose notifications are kept as
	// failure evidence.
	HookURL string
	// CreatedHooks are the hook resources the scenario's TerraformHooks
	// created. On Azure DevOps each subscription among them is read by its
	// ID, so one Azure DevOps no longer lists under HookURL is still
	// reported, with Azure DevOps's answer for it.
	CreatedHooks []CreatedHook
	// GitOrigin replaces https://github.com as the origin a GitHub
	// repository is cloned from and pushed to, for a stand-in Git server.
	GitOrigin string
	token     string
	// tokens replaces token with one valid now, for a GitHub App's.
	tokens func(context.Context) (string, error)
	client *http.Client
	// pace spaces the requests; nil sends each at once.
	pace *pace
	// wait waits between attempts; nil waits on a timer.
	wait func(context.Context, time.Duration) error
}

// NativeConfig names one disposable first repository and its existing lab token.
// Formatting must not be used for this credential-bearing configuration.
type NativeConfig struct {
	Provider, Host, Namespace, Repository, User, Token, CAFile string
	// Tokens answers the token of each GitHub API request, instead of Token.
	Tokens func(context.Context) (string, error)
}

func (NativeConfig) String() string             { return "[native lab configuration]" }
func (NativeConfig) Format(s fmt.State, _ rune) { _, _ = s.Write([]byte("[native lab configuration]")) }
func (Native) String() string                   { return "[native lab client]" }
func (Native) Format(s fmt.State, _ rune)       { _, _ = s.Write([]byte("[native lab client]")) }

// NewNative validates identity and trusts only the job's explicit extra CA.
// Redirects are refused so an unexpected Location cannot forward credentials.
func NewNative(tb testing.TB, in NativeConfig) (*Native, error) {
	tb.Helper()
	if in.Namespace == "" || in.Repository == "" || in.Token == "" && in.Tokens == nil {
		return nil, ErrNative
	}
	base := strings.TrimRight(in.Host, "/")
	switch in.Provider {
	case "github":
		base = "https://api.github.com"
	case "bitbucket-cloud":
		base = "https://api.bitbucket.org/2.0"
	case "gitlab", "bitbucket-data-center", "azure-devops":
	default:
		return nil, ErrNative
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, ErrNative
	}
	tr := http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // Standard library default transport.
	if in.CAFile != "" {
		pem, err := repofiles.Read(tb, in.CAFile)
		if err != nil {
			return nil, ErrNative
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, ErrNative
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, ErrNative
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	n := &Native{
		Provider:   in.Provider,
		Host:       base,
		Namespace:  in.Namespace,
		Repository: in.Repository,
		User:       in.User,
		token:      in.Token,
		tokens:     in.Tokens,
		client:     &http.Client{Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	if in.Provider == "gitlab" {
		n.pace = &pace{every: gitLabPace}
	}
	return n, nil
}

func (n *Native) repoPath() string {
	ns, repo := url.PathEscape(n.Namespace), url.PathEscape(n.Repository)
	switch n.Provider {
	case "github":
		return "/repos/" + ns + "/" + repo
	case "gitlab":
		return "/api/v4/projects/" + url.PathEscape(n.Namespace+"/"+n.Repository)
	case "bitbucket-cloud":
		return "/repositories/" + ns + "/" + repo
	case "bitbucket-data-center":
		return "/rest/api/1.0/projects/" + ns + "/repos/" + repo
	default:
		return "/" + ns + "/_apis/git/repositories/" + repo
	}
}

// gitLabPace is the time between two requests to GitLab. A free GitLab.com
// user has 100 API requests a minute, which the servers under test and every
// lab client running at once share.
//
// ref: https://docs.gitlab.com/user/gitlab_com/rate_limits/
const gitLabPace = 3 * time.Second

// pace gives each request a time at least every after the one before.
type pace struct {
	every time.Duration

	mu   sync.Mutex
	last time.Time
}

// next reserves the next request's time and is how long it is from now.
func (p *pace) next(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := now
	if after := p.last.Add(p.every); after.After(now) {
		at = after
	}
	p.last = at
	return at.Sub(now)
}

// throttledTries bounds how often a request is sent while the provider
// answers 429, and throttledWait is the wait when it does not say how long.
const (
	throttledTries = 5
	throttledWait  = time.Minute
)

// send is one request, sent again once the limit lifts when the provider
// answers 429. A wait ctx has no time for fails with the refusal, so the
// failure names the limit rather than the deadline.
func (n *Native) send(ctx context.Context, method, path string, body, out any) error {
	for try := 1; ; try++ {
		header, err := n.sendOnce(ctx, method, path, body, out)
		if !errors.Is(err, errStatusThrottled) || try == throttledTries {
			return err
		}
		wait := throttledFor(header, time.Now())
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			return err
		}
		if stopped := n.pause(ctx, wait); stopped != nil {
			return fmt.Errorf("%w: %w", err, stopped)
		}
	}
}

// throttledFor is how long after now a 429's headers ask to wait: its
// Retry-After seconds, or the time its rate limit resets.
func throttledFor(h http.Header, now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(h.Get("Retry-After")); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	for _, name := range []string{"RateLimit-Reset", "X-RateLimit-Reset"} {
		if epoch, err := strconv.ParseInt(h.Get(name), 10, 64); err == nil {
			return max(time.Second, time.Unix(epoch, 0).Sub(now))
		}
	}
	return throttledWait
}

// sendOnce sends one request and answers the response's headers, nil when
// the provider gave no response.
func (n *Native) sendOnce(ctx context.Context, method, path string, body, out any) (http.Header, error) {
	var encoded []byte
	var err error
	if body != nil {
		encoded, err = json.Marshal(body)
		if err != nil {
			return nil, ErrNative
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, n.Host+path, bytes.NewReader(encoded))
	if err != nil {
		return nil, ErrNative
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	credential := n.token
	switch n.Provider {
	case "github":
		if n.tokens != nil {
			if credential, err = n.tokens(ctx); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrNative, err)
			}
		}
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	case "gitlab":
		req.Header.Set("PRIVATE-TOKEN", n.token)
	case "bitbucket-cloud":
		req.SetBasicAuth(n.User, n.token)
	case "bitbucket-data-center":
		req.Header.Set("Authorization", "Bearer "+n.token)
	case "azure-devops":
		req.SetBasicAuth("", n.token)
	}
	if n.pace != nil {
		if err := n.pause(ctx, n.pace.next(time.Now())); err != nil {
			return nil, fmt.Errorf("%w: waiting to send: %w", ErrNative, err)
		}
	}
	response, err := n.client.Do(req)
	var timeout net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		// A deadline is the provider answering too slowly, which a reader
		// must tell from a connection that failed.
		return nil, fmt.Errorf("%w: native deadline exceeded", ErrNative)
	case err != nil:
		return nil, fmt.Errorf("%w: native transport", ErrNative)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		return response.Header, fmt.Errorf("%w: %w: %s", ErrNative, errStatusNotFound, providerMessage(response.Body, credential))
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return response.Header, fmt.Errorf(
			"%w: %w%s: %s",
			ErrNative,
			refusedStatus(response.StatusCode),
			refusalReason(response.Header),
			providerMessage(response.Body, credential),
		)
	}
	if out != nil && json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(out) != nil {
		return response.Header, fmt.Errorf("%w: invalid native response", ErrNative)
	}
	return response.Header, nil
}

// headerLimit bounds each header value a refusal's reason keeps.
const headerLimit = 120

// refusalHeaders are the response headers that say why a provider refused
// a request, each with the words a failure names it by: the permissions
// GitHub would accept for the endpoint, which a token without them is
// answered 403 or 404 with; and how long to wait and what is left of the
// rate limit, which tell throttling from a missing permission.
var refusalHeaders = []struct{ header, words string }{
	{"X-Accepted-GitHub-Permissions", "accepted permissions"},
	{"Retry-After", "retry after"},
	{"X-RateLimit-Remaining", "rate limit remaining"},
	{"RateLimit-Remaining", "rate limit remaining"},
	{"RateLimit-Reset", "rate limit resets at"},
}

// refusalReason is the refusalHeaders the answer carries, in parentheses
// after a space, each value as one line of at most headerLimit bytes; it
// is empty when the answer carries none.
func refusalReason(h http.Header) string {
	var parts []string
	for _, r := range refusalHeaders {
		value := strings.Join(strings.Fields(h.Get(r.header)), " ")
		if value == "" {
			continue
		}
		if len(value) > headerLimit {
			value = strings.ToValidUTF8(value[:headerLimit], "")
		}
		parts = append(parts, r.words+": "+value)
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}

// openAttempts bounds how often GitHub is asked for a request it fails to open
// with a status of 500 or more, openPause apart.
const (
	openAttempts = 6
	openPause    = 5 * time.Second
)

// serverFailed is whether the provider answered that it failed itself.
func serverFailed(err error) bool {
	status, ok := errors.AsType[refusedStatus](err)
	return ok && status >= http.StatusInternalServerError
}

func (n *Native) pause(ctx context.Context, d time.Duration) error {
	if n.wait != nil {
		return n.wait(ctx, d)
	}
	return TerraformHooks{}.wait(ctx, d)
}

// OpenPullRequest creates a real native PR/MR; no direct intake or database
// insertion can substitute for the provider's own signed delivery.
func (n *Native) OpenPullRequest(ctx context.Context, branch string) (int, error) {
	path := n.repoPath()
	var body any
	switch n.Provider {
	case "github":
		path += "/pulls"
		body = map[string]any{"title": "VCS lab verification", "head": branch, "base": "main"}
	case "gitlab":
		path += "/merge_requests"
		body = map[string]any{"title": "VCS lab verification", "source_branch": branch, "target_branch": "main"}
	case "bitbucket-cloud":
		path += "/pullrequests"
		body = map[string]any{
			"title":       "VCS lab verification",
			"source":      map[string]any{"branch": map[string]string{"name": branch}},
			"destination": map[string]any{"branch": map[string]string{"name": "main"}},
		}
	case "bitbucket-data-center":
		path += "/pull-requests"
		repo := map[string]any{"slug": n.Repository, "project": map[string]string{"key": n.Namespace}}
		body = map[string]any{
			"title":   "VCS lab verification",
			"fromRef": map[string]any{"id": "refs/heads/" + branch, "repository": repo},
			"toRef":   map[string]any{"id": "refs/heads/main", "repository": repo},
		}
	case "azure-devops":
		path += "/pullrequests?api-version=7.1"
		body = map[string]any{"title": "VCS lab verification", "sourceRefName": "refs/heads/" + branch, "targetRefName": "refs/heads/main"}
	}
	var answer struct {
		ID            int `json:"id"`
		Number        int `json:"number"`
		IID           int `json:"iid"`
		PullRequestID int `json:"pullRequestId"`
	}
	err := n.send(ctx, http.MethodPost, path, body, &answer)
	for attempt := 1; n.Provider == "github" && serverFailed(err) && attempt < openAttempts; attempt++ {
		if waited := n.pause(ctx, openPause); waited != nil {
			return 0, errors.Join(err, waited)
		}
		// GitHub can fail after it opened the request, and refuses a second one.
		var open []struct {
			Number int `json:"number"`
		}
		query := url.Values{"head": {n.Namespace + ":" + branch}, "base": {"main"}, "state": {"open"}}
		if err = n.send(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &open); err != nil {
			continue
		}
		if len(open) > 0 {
			return open[0].Number, nil
		}
		err = n.send(ctx, http.MethodPost, path, body, &answer)
	}
	if err != nil {
		return 0, err
	}
	id := answer.ID
	switch n.Provider {
	case "github":
		id = answer.Number
	case "gitlab":
		id = answer.IID
	case "azure-devops":
		id = answer.PullRequestID
	}
	if id <= 0 {
		return 0, ErrNative
	}
	return id, nil
}

func (n *Native) commentsPath(number int) string {
	id := strconv.Itoa(number)
	switch n.Provider {
	case "github":
		return n.repoPath() + "/issues/" + id + "/comments"
	case "gitlab":
		return n.repoPath() + "/merge_requests/" + id + "/notes"
	case "bitbucket-cloud":
		return n.repoPath() + "/pullrequests/" + id + "/comments"
	case "bitbucket-data-center":
		return n.repoPath() + "/pull-requests/" + id + "/comments"
	default:
		return n.repoPath() + "/pullRequests/" + id + "/threads"
	}
}

// Comment sends ordinary text only. Lab callers do not issue comment commands or
// requested-action/button events, which remain outside this verification scope.
// On Azure DevOps it returns the time Azure DevOps stamped on the comment, which
// the notification history is read against; other providers return the zero time.
func (n *Native) Comment(ctx context.Context, number int, text string) (time.Time, error) {
	if number <= 0 {
		return time.Time{}, ErrNative
	}
	path := n.commentsPath(number)
	var body any
	switch n.Provider {
	case "github", "gitlab":
		body = map[string]string{"body": text}
	case "bitbucket-cloud":
		body = map[string]any{"content": map[string]string{"raw": text}}
	case "bitbucket-data-center":
		body = map[string]string{"text": text}
	case "azure-devops":
		path += "?api-version=7.1"
		body = map[string]any{"comments": []map[string]any{{"parentCommentId": 0, "content": text, "commentType": 1}}, "status": 1}
	}
	if n.Provider != "azure-devops" {
		return time.Time{}, n.send(ctx, http.MethodPost, path, body, nil)
	}
	var thread struct {
		Published string `json:"publishedDate"`
		Comments  []struct {
			Published string `json:"publishedDate"`
		} `json:"comments"`
	}
	if err := n.send(ctx, http.MethodPost, path, body, &thread); err != nil {
		return time.Time{}, err
	}
	stamp := thread.Published
	if len(thread.Comments) > 0 && thread.Comments[0].Published != "" {
		stamp = thread.Comments[0].Published
	}
	// The comment exists whatever its stamp says, so a stamp that cannot be read
	// leaves the zero time instead of failing the scenario.
	created, _ := time.Parse(time.RFC3339Nano, stamp)
	return created, nil
}
