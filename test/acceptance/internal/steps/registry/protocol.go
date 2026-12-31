package registry

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"

	"github.com/weaveplatform/infraweave/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// protocolSteps send the requests Terraform and OpenTofu send to the
// registry, and check each answer against api/registry.openapi.yaml.
//
// ref: decision 0014
type protocolSteps struct {
	w *harness.World
	// started is when the scenario began, and pulled each version's
	// last_pulled_at, in unix seconds, as time passing last put it.
	started time.Time
	pulled  map[string]int64
}

func (s *protocolSteps) register(sc *godog.ScenarioContext) {
	s.started, s.pulled = time.Now(), map[string]int64{}
	sc.Step(`^(\d+) seconds pass for the last pull of the version "([\w.-]+)"$`, s.pass)
	sc.Step(`^the answer's lastPulledAt is (?:a time within the scenario's run|where time passing put the version "([\w.-]+)")$`,
		s.lastPulled)
	sc.Step(`^the registry is asked "(GET|HEAD) ([^"]+)" with (no credential|a bearer that is no credential|`+
		`the API key token of the (?:\w+) key|token "(?:\w+)") through ([AB])$`, s.ask)
	sc.Step(`^the protocol answers (\d+)(?: as "([^"]+)")?(?: with the body '(.*)')?$`, s.answers)
	sc.Step(`^the answer's ([A-Za-z-]+) header is "([^"]*)"$`, s.header)
	sc.Step(`^the answer carries no ([A-Za-z-]+) header$`, s.noHeader)
	sc.Step(`^token "(\w+)" releases the versions "([^"]+)" of "([^"]+)" through ([AB])$`, s.release)
	sc.Step(`^the version "(\w[\w.-]*)" of "([^"]+)" is put back to PENDING$`, s.putBack)
	sc.Step(`^token "(\w+)" counts the account's sessions through ([AB]) as "(\w+)"$`, s.countSessions)
	sc.Step(`^token "(\w+)" counts one session more than "(\w+)" through ([AB])$`, s.oneSessionMore)
	sc.Step(`^the protocol lists the versions "([^"]*)" of "([^"]+)"$`, s.lists)
	sc.Step(`^the protocol answers (\d+) with (?:the archive of the version "([\w.-]+)"|the text '(.*)')$`,
		func(ctx context.Context, status int, archive, text string) error {
			if archive == "" {
				return s.answers(status, "text/plain", text)
			}
			if err := s.answers(status, "", ""); err != nil {
				return err
			}
			return s.signedArchive(ctx, archive, 600)
		})
	sc.Step(`^the answer's X-Terraform-Get is a signed URL of the archive of the version "([\w.-]+)", living (\d+) seconds$`,
		s.signedArchive)
}

// signedArchive checks the last answer's X-Terraform-Get: an absolute URL
// whose path ends in the version kept as name's ID and .tar.gz, whose
// X-Amz-Expires is seconds, and which answers a gzipped archive to a
// client with no credential.
//
// ref: decision 0014 § "Module protocol", § "Signed file URLs"
func (s *protocolSteps) signedArchive(ctx context.Context, name string, seconds int) error {
	raw := s.w.Last().Header.Get("X-Terraform-Get")
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() {
		return fmt.Errorf("%w: X-Terraform-Get %q is no absolute URL", harness.ErrStep, raw)
	}
	if want := s.w.IDs[name] + ".tar.gz"; !strings.HasSuffix(u.Path, "/"+want) {
		return fmt.Errorf("%w: X-Terraform-Get's path %s does not end %s", harness.ErrStep, u.Path, want)
	}
	if got := u.Query().Get("X-Amz-Expires"); got != strconv.Itoa(seconds) {
		return fmt.Errorf("%w: X-Terraform-Get lives %q seconds, want %d", harness.ErrStep, got, seconds)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	resp, err := s.w.SignedClient().Do(req)
	if err != nil {
		return fmt.Errorf("%w: GET X-Terraform-Get: %w", harness.ErrStep, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: GET X-Terraform-Get: %w", harness.ErrStep, err)
	}
	if resp.StatusCode != http.StatusOK || !bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
		return fmt.Errorf("%w: X-Terraform-Get answered %d and %d bytes, not a gzipped archive",
			harness.ErrStep, resp.StatusCode, len(body))
	}
	return nil
}

// release releases each of numbers of module with token through replica,
// keeps each one's ID as the version "v<number>", and waits until each is
// ACTIVE.
func (s *protocolSteps) release(ctx context.Context, token, numbers, module, replica string) error {
	vs := &versionSteps{w: s.w}
	for _, n := range s.w.SlugList(numbers) {
		r, err := s.w.Do(ctx, replica, token, http.MethodPost, "/api/v1/modules/"+module+"/versions",
			json.RawMessage(`{"version":"`+n+`"}`))
		if err != nil && r.Status == 0 {
			return err //nolint:wrapcheck // the harness names the request
		}
		if r.Status != http.StatusCreated {
			return fmt.Errorf("%w: releasing %s answered %d %s", harness.ErrStep, n, r.Status, r.Body)
		}
		if err := vs.keep("v" + n); err != nil {
			return err
		}
		if err := vs.eventually(ctx, token, "v"+n, module, "ACTIVE", replica); err != nil {
			return err
		}
	}
	return nil
}

// putBack sets the state of the version kept as name back to PENDING in
// the database, as a version whose test runs still run is.
func (s *protocolSteps) putBack(ctx context.Context, name, _ string) error {
	id, ok := s.w.IDs[name]
	if !ok {
		return fmt.Errorf("%w: no version %q", harness.ErrStep, name)
	}
	var n int
	if err := s.w.Row(ctx, `WITH v AS (
			UPDATE module_versions SET state = 'PENDING' WHERE id = $1::uuid RETURNING 1)
		SELECT count(*) FROM v`, []any{harness.UUIDOf(id)}, &n); err != nil {
		return err //nolint:wrapcheck // the harness names the query
	}
	if n != 1 {
		return fmt.Errorf("%w: %d versions %s to put back", harness.ErrStep, n, name)
	}
	return nil
}

// sessions counts the sessions of token's account, through replica.
func (s *protocolSteps) sessions(ctx context.Context, token, replica string) (int, error) {
	n, path := 0, "/api/v1/sessions?limit=50"
	for {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, path, nil)
		if err != nil && r.Status == 0 {
			return 0, err //nolint:wrapcheck // the harness names the request
		}
		var page struct {
			Items      []json.RawMessage `json:"items"`
			NextCursor *string           `json:"nextCursor"`
		}
		if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
			return 0, fmt.Errorf("%w: sessions answered %d %s", harness.ErrStep, r.Status, r.Body)
		}
		n += len(page.Items)
		if page.NextCursor == nil {
			return n, nil
		}
		path = "/api/v1/sessions?limit=50&cursor=" + url.QueryEscape(*page.NextCursor)
	}
}

func (s *protocolSteps) countSessions(ctx context.Context, token, replica, name string) error {
	n, err := s.sessions(ctx, token, replica)
	if err != nil {
		return err
	}
	s.w.IDs[name] = strconv.Itoa(n)
	return nil
}

func (s *protocolSteps) oneSessionMore(ctx context.Context, token, name, replica string) error {
	n, err := s.sessions(ctx, token, replica)
	if err != nil {
		return err
	}
	if before, _ := strconv.Atoi(s.w.IDs[name]); n != before+1 {
		return fmt.Errorf("%w: %d sessions, want one more than %d", harness.ErrStep, n, before)
	}
	return nil
}

// lists checks that the last answer is a 200 versions document of source
// listing want in that order, each entry with exactly the members of the
// entries Spacelift answers: root with dependencies, path and providers,
// each provider with name, namespace, source and version, submodules and
// version.
//
// ref: Spacelift as observed, 2026-12-19
func (s *protocolSteps) lists(want, source string) error {
	r := s.w.Last()
	var doc struct {
		Modules []struct {
			Source   string                       `json:"source"`
			Versions []map[string]json.RawMessage `json:"versions"`
		} `json:"modules"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &doc) != nil || len(doc.Modules) != 1 {
		return fmt.Errorf("%w: not a versions document: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	if doc.Modules[0].Source != source {
		return fmt.Errorf("%w: the source is %q, want %q", harness.ErrStep, doc.Modules[0].Source, source)
	}
	got := []string{}
	for _, v := range doc.Modules[0].Versions {
		if err := entryShaped(v); err != nil {
			return fmt.Errorf("%w: %s", err, r.Body)
		}
		var n string
		_ = json.Unmarshal(v["version"], &n)
		got = append(got, n)
	}
	if w := s.w.SlugList(want); !slices.Equal(got, w) {
		return fmt.Errorf("%w: the versions are %v, want %v", harness.ErrStep, got, w)
	}
	return nil
}

// entryShaped checks one versions entry's members.
func entryShaped(v map[string]json.RawMessage) error {
	if err := members(v, "root", "submodules", "version"); err != nil {
		return err
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(v["root"], &root); err != nil {
		return fmt.Errorf("%w: root is no object", harness.ErrStep)
	}
	if err := members(root, "dependencies", "path", "providers"); err != nil {
		return err
	}
	// ref: report 15 § 9, the observed versions entry
	if string(root["path"]) != `""` {
		return fmt.Errorf("%w: the root's path is %s, want \"\"", harness.ErrStep, root["path"])
	}
	var providers []map[string]json.RawMessage
	if err := json.Unmarshal(root["providers"], &providers); err != nil {
		return fmt.Errorf("%w: providers is no list", harness.ErrStep)
	}
	for _, p := range providers {
		if err := members(p, "name", "namespace", "source", "version"); err != nil {
			return err
		}
	}
	return nil
}

// members checks that obj has exactly the members names.
func members(obj map[string]json.RawMessage, names ...string) error {
	got := slices.Sorted(maps.Keys(obj))
	if !slices.Equal(got, names) {
		return fmt.Errorf("%w: members %v, want %v", harness.ErrStep, got, names)
	}
	return nil
}

// protocolBases are the registry protocols' base paths.
var protocolBases = []string{"/registry/modules/v1/", "/registry/providers/v1/"}

// registryDocument is api/registry.openapi.yaml, loaded once, and the
// router that finds each request's operation in it.
var registryDocument = sync.OnceValues(func() (routers.Router, error) {
	// kin-openapi decodes no HTML, which the login's page is.
	openapi3filter.RegisterBodyDecoder("text/html", openapi3filter.PlainBodyDecoder)
	doc, err := openapi3.NewLoader().LoadFromData(api.Registry)
	if err != nil {
		return nil, fmt.Errorf("api/registry.openapi.yaml: %w", err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		return nil, fmt.Errorf("api/registry.openapi.yaml: %w", err)
	}
	r, err := legacy.NewRouter(doc)
	if err != nil {
		return nil, fmt.Errorf("api/registry.openapi.yaml: %w", err)
	}
	return r, nil
})

// catchAll is the document's operation of method on the catch-all path of
// the protocol whose base path is base.
func catchAll(method, base string) (*routers.Route, map[string]string, error) {
	doc, err := openapi3.NewLoader().LoadFromData(api.Registry)
	if err != nil {
		return nil, nil, fmt.Errorf("api/registry.openapi.yaml: %w", err)
	}
	item := doc.Paths.Value(base + "*")
	if item == nil || item.GetOperation(method) == nil {
		return nil, nil, fmt.Errorf("%w: api/registry.openapi.yaml has no %s %s*", harness.ErrStep, method, base)
	}
	return &routers.Route{
		Spec: doc, Path: base + "*", PathItem: item, Method: method, Operation: item.GetOperation(method),
	}, map[string]string{}, nil
}

// APIKeyToken is the registry's form of an API key: the unpadded base64
// of api:<id>:<secret>, as a credentials block's token holds it.
//
// ref: report 15 § 9.5
func APIKeyToken(id, secret string) string {
	return base64.RawStdEncoding.EncodeToString([]byte("api:" + id + ":" + secret))
}

// bearer is the Authorization header's value a credential phrase names,
// empty for no credential.
func (s *protocolSteps) bearer(ctx context.Context, credential string) (string, error) {
	switch {
	case credential == "no credential":
		return "", nil
	case credential == "a bearer that is no credential":
		return "Bearer not-a-credential", nil
	case strings.HasPrefix(credential, "the API key token of the "):
		name := strings.TrimSuffix(strings.TrimPrefix(credential, "the API key token of the "), " key")
		t, err := s.w.Tenant(ctx, name)
		if err != nil {
			return "", err //nolint:wrapcheck // the harness names the tenant
		}
		return "Bearer " + APIKeyToken(t.Key, t.Secret()), nil
	}
	name := strings.TrimSuffix(strings.TrimPrefix(credential, `token "`), `"`)
	tok, ok := s.w.Tokens[name]
	if !ok {
		return "", fmt.Errorf("%w: no token %q", harness.ErrStep, name)
	}
	return "Bearer " + tok, nil
}

// ask sends method path, with each {name} resolved, through replica with
// credential, keeps the answer, and fails when the registry document's
// operation for the request does not describe it.
func (s *protocolSteps) ask(ctx context.Context, method, path, credential, replica string) error {
	auth, err := s.bearer(ctx, credential)
	if err != nil {
		return err
	}
	path = s.w.Resolve(path)
	req, err := http.NewRequestWithContext(ctx, method, s.w.Base(replica)+path, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w", harness.ErrStep, method, path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w", harness.ErrStep, method, path, err)
	}
	s.w.Sent = append(s.w.Sent, harness.Response{Status: resp.StatusCode, Header: resp.Header, Body: body})
	return described(ctx, req, resp, body)
}

// described checks that the registry document describes the answer resp,
// whose body is body, to req: its status, content type, headers and body.
func described(ctx context.Context, req *http.Request, resp *http.Response, body []byte) error {
	router, err := registryDocument()
	if err != nil {
		return err
	}
	// The document's paths are the server's own, so the operation is
	// found by path alone, whatever host the request went to.
	at := req.Clone(ctx)
	at.URL.Scheme, at.URL.Host, at.Host = "", "", ""
	route, params, err := router.FindRoute(at)
	if err == nil && slices.Contains(slices.Collect(maps.Values(params)), "") {
		// kin-openapi's router matches a path that ends before a pattern's
		// last segments, which the server's does not serve as one.
		err = fmt.Errorf("%w: %s ends before %s does", harness.ErrStep, at.URL.Path, route.Path)
	}
	for _, base := range protocolBases {
		// The document names a protocol's catch-all by the router's
		// pattern, which kin-openapi's router matches no path to.
		if err != nil && strings.HasPrefix(at.URL.Path, base) {
			route, params, err = catchAll(req.Method, base)
			break
		}
	}
	if err != nil {
		return fmt.Errorf("%w: api/registry.openapi.yaml has no operation for %s %s, answered %d %s",
			harness.ErrStep, req.Method, req.URL.Path, resp.StatusCode, body)
	}
	in := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: at, PathParams: params, Route: route},
		Status:                 resp.StatusCode,
		Header:                 resp.Header,
		Body:                   io.NopCloser(bytes.NewReader(body)),
		Options:                &openapi3filter.Options{IncludeResponseStatus: true},
	}
	if err := openapi3filter.ValidateResponse(ctx, in); err != nil {
		return fmt.Errorf("%w: api/registry.openapi.yaml does not describe the answer to %s %s, %d %s %s: %w",
			harness.ErrStep, req.Method, req.URL.Path, resp.StatusCode, resp.Header.Get("Content-Type"), body, err)
	}
	return nil
}

// answers checks the last answer's status, and when given its media type
// and its exact body, with each {name} resolved.
func (s *protocolSteps) answers(status int, media, body string) error {
	r := s.w.Last()
	if r.Status != status {
		return fmt.Errorf("%w: answered %d, want %d: %s %s", harness.ErrStep, r.Status, status,
			r.Header.Get("Content-Type"), r.Body)
	}
	if status == http.StatusNoContent && len(r.Body) != 0 {
		return fmt.Errorf("%w: a 204 with the body %q", harness.ErrStep, r.Body)
	}
	if media != "" {
		if got, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); got != media {
			return fmt.Errorf("%w: answered %q, want %q: %s", harness.ErrStep, got, media, r.Body)
		}
	}
	if body != "" {
		if got, want := strings.TrimRight(string(r.Body), "\n"), s.w.Resolve(body); got != want {
			return fmt.Errorf("%w: the body is %q, want %q", harness.ErrStep, got, want)
		}
	}
	return nil
}

// header checks the last answer's header name.
func (s *protocolSteps) header(name, want string) error {
	if got := s.w.Last().Header.Values(name); len(got) != 1 || got[0] != want {
		return fmt.Errorf("%w: %s is %q, want %q", harness.ErrStep, name, got, want)
	}
	return nil
}

// noHeader checks that the last answer carries no header name.
func (s *protocolSteps) noHeader(name string) error {
	if got := s.w.Last().Header.Values(name); len(got) != 0 {
		return fmt.Errorf("%w: %s is %q, want none", harness.ErrStep, name, got)
	}
	return nil
}

// pass moves the stored last pull of the version kept as name back by
// seconds, as if they had passed since, and keeps where it put it.
func (s *protocolSteps) pass(ctx context.Context, seconds int, name string) error {
	var at int64
	if err := s.w.Row(ctx, `UPDATE module_versions
		SET last_pulled_at = last_pulled_at - make_interval(secs => $2)
		WHERE id = $1::uuid AND last_pulled_at IS NOT NULL
		RETURNING floor(extract(epoch FROM last_pulled_at))::bigint`,
		[]any{harness.UUIDOf(s.w.IDs[name]), seconds}, &at); err != nil {
		return fmt.Errorf("%w: move the last pull of %s: %w", harness.ErrStep, name, err)
	}
	s.pulled[name] = at
	return nil
}

// lastPulled checks the last answer's lastPulledAt: a unix time between
// the scenario's start and now, or, when name is given, the time pass
// last put the version kept as name at.
func (s *protocolSteps) lastPulled(name string) error {
	r := s.w.Last()
	var doc struct {
		LastPulledAt *int64 `json:"lastPulledAt"`
	}
	if err := json.Unmarshal(r.Body, &doc); err != nil || doc.LastPulledAt == nil {
		return fmt.Errorf("%w: lastPulledAt is unset: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	got := *doc.LastPulledAt
	if name != "" {
		if want, ok := s.pulled[name]; !ok || got != want {
			return fmt.Errorf("%w: lastPulledAt is %d, want %d", harness.ErrStep, got, want)
		}
		return nil
	}
	if now := time.Now().Unix(); got < s.started.Unix() || got > now {
		return fmt.Errorf("%w: lastPulledAt %d is outside the scenario's run, %d to %d", harness.ErrStep, got,
			s.started.Unix(), now)
	}
	return nil
}
