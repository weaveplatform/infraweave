package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/spacekinds"
)

// ErrProcessOnly is returned on a deployed target for what only a server
// the scenario starts gives it: its database, its settings and other
// process modes, its admin listener, and its restart.
var ErrProcessOnly = errors.New("needs the process target")

// The names every scenario's {name} placeholders resolve before its first
// step: PrefixID is the prefix of every name a scenario creates, SpaceID
// the space it creates them in (the run space a deployment's manifest
// names, or the home account's top space), TopID the home account's top
// space, and each tenant's API key ID is <tenant>.key, the tenant named as
// a deployment's key files name it.
const (
	PrefixID = "prefix"
	SpaceID  = "space"
	TopID    = "top"
	keyID    = ".key"
)

// The tenants as a deployment's key files and the {<tenant>.key} IDs name
// them: the account's admin key, a key of the account bound to no role,
// another account of the organization, and another organization's.
const (
	accountAdminName = "accountAdmin"
	noRoleName       = "noRole"
	otherAccountName = "otherAccount"
	otherOrgName     = "otherOrg"
)

// Target is what a run's scenarios reach infraweave through. Process, the
// default, starts the build's infraweave on each scenario's own database
// and seeds its tenants there. A Deployed target reaches one server the
// run did not start, through its public URL alone.
type Target interface {
	// Name is the target as a suite file names it.
	Name() capabilityprofile.Target
	// server gives w one more server, which steps address as A, then B.
	server(ctx context.Context, w *World, settings map[string]any) (*Server, error)
	// tenant is the named tenant, whose key exchanges on w's servers.
	tenant(ctx context.Context, w *World, name string) (Tenant, error)
	// begin prepares w before the scenario's first step.
	begin(ctx context.Context, w *World) error
	// end removes what the scenario left on the target.
	end(ctx context.Context, w *World) error
}

// Process is the target that starts the build's infraweave as
// subprocesses.
var Process Target = process{}

type process struct{}

func (process) Name() capabilityprofile.Target { return capabilityprofile.TargetProcess }

func (process) server(ctx context.Context, w *World, settings map[string]any) (*Server, error) {
	return w.startProcess(ctx, "all", settings)
}

func (process) tenant(ctx context.Context, w *World, name string) (Tenant, error) {
	t, ok := Tenants[name]
	if !ok {
		return Tenant{}, fmt.Errorf("%w: no tenant %q", ErrStep, name)
	}
	db, err := w.Querier(ctx)
	if err != nil {
		return Tenant{}, err
	}
	if err := t.Seed(ctx, db); err != nil {
		return Tenant{}, fmt.Errorf("seed the %s tenant: %w", name, err)
	}
	return t, nil
}

// begin keeps every name a scenario creates as written: each scenario has
// a database of its own.
func (process) begin(_ context.Context, w *World) error {
	w.IDs[PrefixID], w.IDs[SpaceID], w.IDs[TopID] = "", AccountAdmin.Slug, AccountAdmin.Slug
	for name, t := range Tenants {
		w.IDs[name+keyID] = t.Key
	}
	return nil
}

// end leaves the scenario's database to its drop.
func (process) end(context.Context, *World) error { return nil }

// Deployed is a server the run did not start, at its public URL, with the
// tenants onboarding created on it. Every scenario prefixes the names it
// creates and deletes what it created through the API, so scenarios share
// the server concurrently and leave it as they found it.
type Deployed struct {
	// URL is the server's public HTTPS origin.
	URL string
	// Tenants are the onboarded tenants by name, each with its key's
	// secret.
	Tenants map[string]Tenant
	// RunSpace is the space onboarding created for the run, which {space}
	// names; without one, {space} is the home account's top space.
	RunSpace string
	// transport verifies the server's certificate against the system
	// roots and the run's own certificate authority, when it has one.
	transport http.RoundTripper

	topOnce sync.Once
	top     string
	topErr  error
}

// NewDeployed is the deployed target at the HTTPS origin publicURL, whose
// certificate the system roots or the PEM certificates in roots verify,
// with the tenants whose key files keyFiles names.
func NewDeployed(tb testing.TB, publicURL string, roots []byte, keyFiles map[string]string) (*Deployed, error) {
	if _, ok := keyFiles[accountAdminName]; !ok {
		return nil, fmt.Errorf("%w: no key file of the %s tenant", deployment.ErrManifest, accountAdminName)
	}
	tenants := map[string]Tenant{}
	for name, file := range keyFiles {
		t, err := readKeyFile(tb, file)
		if err != nil {
			return nil, fmt.Errorf("%w: the %s tenant's key file: %w", deployment.ErrManifest, name, err)
		}
		tenants[name] = t
	}
	return newDeployed(publicURL, roots, tenants)
}

// newDeployed is the deployed target at publicURL, verified as NewDeployed
// says, with tenants.
func newDeployed(publicURL string, roots []byte, tenants map[string]Tenant) (*Deployed, error) {
	u, err := url.Parse(publicURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%w: the deployed server's URL %q is not an HTTPS origin", deployment.ErrManifest, publicURL)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if len(roots) > 0 && !pool.AppendCertsFromPEM(roots) {
		return nil, fmt.Errorf("%w: the deployed server's certificate authority holds no certificate", deployment.ErrManifest)
	}
	return &Deployed{
		URL:     u.Scheme + "://" + u.Host,
		Tenants: tenants,
		transport: &http.Transport{
			TLSClientConfig:   &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
			ForceAttemptHTTP2: true,
		},
	}, nil
}

// keyFileLimit bounds a key file, which holds one ID and one secret.
const keyFileLimit = 4 << 10

// readKeyFile reads a tenant's private key file: a JSON object of the
// key's id and secret, readable and writable by its owner alone. Windows
// reports no owner-only mode, so there every key file is refused, as
// test/deps refuses the manifest.
func readKeyFile(tb testing.TB, file string) (Tenant, error) {
	info, err := os.Stat(file)
	if err != nil {
		return Tenant{}, fmt.Errorf("read: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > keyFileLimit {
		return Tenant{}, errors.New("not a private (0600) regular file of at most 4 KiB")
	}
	raw, err := repofiles.Read(tb, file)
	if err != nil {
		return Tenant{}, fmt.Errorf("read: %w", err)
	}
	var key struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&key) != nil || key.ID == "" || key.Secret == "" {
		return Tenant{}, errors.New("not a JSON object of a key's id and secret")
	}
	return Tenant{Key: key.ID, secret: key.Secret}, nil
}

func (*Deployed) Name() capabilityprofile.Target { return capabilityprofile.TargetDeployed }

// server gives every step that starts a server the deployed one, so the
// steps that address A and B both reach it. A server of the scenario's own
// settings, or reaching the scenario's fakes, is the process target's.
func (d *Deployed) server(ctx context.Context, w *World, settings map[string]any) (*Server, error) {
	// A setting of nil, such as Start's rate_limit when the scenario sets
	// no budget, leaves the server's default.
	configured := slices.ContainsFunc(slices.Collect(maps.Values(settings)), func(v any) bool {
		r := reflect.ValueOf(v)
		return r.IsValid() && (r.Kind() != reflect.Map || !r.IsNil())
	})
	if configured || len(w.Settings) > 0 {
		return nil, fmt.Errorf("%w: a server with the scenario's own settings", ErrProcessOnly)
	}
	// Every area's fakes are registered on each scenario; only one its
	// tags start gives settings.
	for _, f := range w.Fakes {
		settings, ca, err := f.VCS(ctx, w)
		if err != nil {
			return nil, err
		}
		if len(settings) > 0 || len(ca) > 0 {
			return nil, fmt.Errorf("%w: a server that trusts the scenario's fakes", ErrProcessOnly)
		}
	}
	srv := &Server{URL: d.URL}
	if w.API == nil {
		home, err := d.tenant(ctx, w, accountAdminName)
		if err != nil {
			return nil, err
		}
		if w.API, w.homeToken, err = d.client(ctx, w.client, home); err != nil {
			return nil, err
		}
	}
	w.Servers = append(w.Servers, srv)
	w.APIs, w.APITokens = append(w.APIs, w.API), append(w.APITokens, w.homeToken)
	return srv, nil
}

// client is a client of the server through doer holding a token of t's
// key, and the token.
func (d *Deployed) client(ctx context.Context, doer sdk.Doer, t Tenant) (*sdk.Client, string, error) {
	anon, err := sdk.New(d.URL, sdk.WithRetry(sdk.NoRetry), sdk.WithHTTPClient(doer))
	if err != nil {
		return nil, "", fmt.Errorf("sdk: %w", err)
	}
	tok, err := t.Exchange(ctx, anon)
	if err != nil {
		return nil, "", err
	}
	c, err := sdk.New(d.URL, sdk.WithRetry(sdk.NoRetry), sdk.WithToken(tok), sdk.WithHTTPClient(doer))
	if err != nil {
		return nil, "", fmt.Errorf("sdk: %w", err)
	}
	return c, tok, nil
}

func (d *Deployed) tenant(_ context.Context, _ *World, name string) (Tenant, error) {
	t, ok := d.Tenants[name]
	if !ok {
		return Tenant{}, fmt.Errorf("%w: the deployment onboarded no %s tenant", ErrStep, name)
	}
	return t, nil
}

// begin gives w a client that records what the scenario creates, a fresh
// prefix, the home account's top space and the space it creates in: the
// run space, or the top space when the deployment names none.
func (d *Deployed) begin(ctx context.Context, w *World) error {
	w.client = &http.Client{Transport: &ledger{base: d.transport, w: w}, Timeout: deployedTimeout}
	var random [4]byte
	if _, err := rand.Read(random[:]); err != nil {
		return fmt.Errorf("scenario prefix: %w", err)
	}
	w.IDs[PrefixID] = scenarioPrefix + hex.EncodeToString(random[:]) + "-"
	top, err := d.topSpace(ctx)
	if err != nil {
		return err
	}
	w.IDs[TopID], w.IDs[SpaceID] = top, top
	if d.RunSpace != "" {
		w.IDs[SpaceID] = d.RunSpace
	}
	for name, t := range d.Tenants {
		w.IDs[name+keyID] = t.Key
	}
	return nil
}

// deployedTimeout bounds one request to the deployed server, as the
// scenario's servers' own clients are bounded.
const deployedTimeout = 60 * time.Second

// topSpace is the ID of the one space the home key reads without a
// parent: the account's top space.
func (d *Deployed) topSpace(ctx context.Context) (string, error) {
	d.topOnce.Do(func() {
		c, _, err := d.client(ctx, &http.Client{Transport: d.transport, Timeout: deployedTimeout}, d.Tenants[accountAdminName])
		if err != nil {
			d.topErr = fmt.Errorf("the deployed server's top space: %w", err)
			return
		}
		resp, err := c.Do(ctx, http.MethodGet, "/api/v1/spaces", nil)
		if err != nil {
			d.topErr = fmt.Errorf("the deployed server's top space: %w", err)
			return
		}
		var page struct {
			Items []struct {
				ID          string  `json:"id"`
				ParentSpace *string `json:"parentSpace"`
			} `json:"items"`
		}
		var tops []string
		if json.Unmarshal(resp.Body, &page) == nil {
			for _, s := range page.Items {
				if s.ParentSpace == nil {
					tops = append(tops, s.ID)
				}
			}
		}
		if len(tops) != 1 {
			d.topErr = fmt.Errorf("%w: the home key reads %d top spaces on the deployed server", ErrStep, len(tops))
			return
		}
		d.top = tops[0]
	})
	return d.top, d.topErr
}

// end deletes everything the scenario created through the deployed server,
// newest first with the stacks and modules before what they use, and reads
// each back as not found: with the home key's
// token, and, when that answers not found for a member another tenant's
// token created, with the creator's token. A member of another
// organization is not found by the home key, so its own readback alone
// shows it gone.
func (d *Deployed) end(ctx context.Context, w *World) error {
	created := w.created()
	if len(created) == 0 {
		return nil
	}
	c := w.API
	if c == nil {
		return fmt.Errorf("%w: the scenario created %d resources and holds no token to delete them", ErrStep, len(created))
	}
	slices.Reverse(created)
	slices.SortStableFunc(created, func(a, b createdResource) int {
		switch first, second := attaches(a.path), attaches(b.path); {
		case first == second:
			return 0
		case first:
			return -1
		default:
			return 1
		}
	})
	var err error
	for _, r := range created {
		clients := []*sdk.Client{c}
		if r.token != "" && r.token != w.homeToken {
			creator, cerr := w.Client("A", r.token)
			if cerr != nil {
				err = errors.Join(err, cerr)
				continue
			}
			clients = append(clients, creator)
		}
		err = errors.Join(err, deleteCreated(ctx, clients, r.path))
	}
	return err
}

// deleteCreated deletes the resource at path, which a scenario may have
// deleted already, with the first of clients that finds it, and reads it
// back through that client as not found.
func deleteCreated(ctx context.Context, clients []*sdk.Client, path string) error {
	var c *sdk.Client
	var resp *sdk.Response
	var err error
	for _, c = range clients {
		if resp, err = c.Do(ctx, http.MethodDelete, path, nil); resp == nil || resp.Status != http.StatusNotFound {
			break
		}
	}
	if resp == nil {
		return fmt.Errorf("cleanup: DELETE %s: %w", path, err)
	}
	if resp.Status >= 300 && resp.Status != http.StatusNotFound {
		return fmt.Errorf("%w: cleanup: DELETE %s answered %d: %s", ErrStep, path, resp.Status, resp.Body)
	}
	resp, err = c.Do(ctx, http.MethodGet, path, nil)
	if resp == nil {
		return fmt.Errorf("cleanup: GET %s: %w", path, err)
	}
	if resp.Status != http.StatusNotFound {
		return fmt.Errorf("%w: cleanup left %s behind: GET answered %d", ErrStep, path, resp.Status)
	}
	return nil
}

// cleaned are the collections whose members a scenario creates by a POST
// answered 201 with the member's id, and deletes at /<collection>/<id>: the
// spaces, the kinds that keep one from being deleted and the role bindings.
var cleaned = func() *regexp.Regexp {
	collections := []string{"spaces", "api-key-role-bindings"}
	for _, k := range spacekinds.All {
		collections = append(collections, k.Collections...)
	}
	return regexp.MustCompile(`^/api/v1/(` + strings.Join(collections, "|") + `)$`)
}()

// attaches reports whether path is of a kind others are attached to: the
// server refuses to delete a policy, a context, a worker pool or an
// integration a stack or a module still uses.
func attaches(path string) bool {
	collection, _, _ := strings.Cut(strings.TrimPrefix(path, "/api/v1/"), "/")
	return slices.ContainsFunc(spacekinds.All, func(k spacekinds.Kind) bool {
		return k.Attaches && slices.Contains(k.Collections, collection)
	})
}

// ledger is the transport of a scenario's requests to the deployed server,
// which records each member of a cleaned collection it creates, with the
// token that created it.
type ledger struct {
	base http.RoundTripper
	w    *World
}

func (l *ledger) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := l.base.RoundTrip(req)
	if err != nil || req.Method != http.MethodPost || resp.StatusCode != http.StatusCreated ||
		!cleaned.MatchString(req.URL.Path) {
		return resp, err //nolint:wrapcheck // the transport's own error
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("read the answer to POST %s: %w", req.URL.Path, err)
	}
	var created struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &created) == nil && created.ID != "" {
		token, _ := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
		l.w.create(req.URL.Path+"/"+url.PathEscape(created.ID), token)
	}
	return resp, nil
}

// scenarioPrefix begins every prefix a deployed target gives a scenario.
const scenarioPrefix = "acc-"

// Leftovers are what the home key reads on the deployed server that a
// scenario created and its cleanup left: the spaces, and the members
// of every kind that keeps one, whose names carry a scenario's prefix, and
// the member key's
// role bindings, which only a scenario gives it.
func (d *Deployed) Leftovers(ctx context.Context) ([]string, error) {
	c, _, err := d.client(ctx, &http.Client{Transport: d.transport, Timeout: deployedTimeout}, d.Tenants[accountAdminName])
	if err != nil {
		return nil, err
	}
	type list struct {
		collection, method, path string
		body                     any
	}
	lists := []list{{collection: "spaces", method: http.MethodGet, path: "spaces"}}
	for _, k := range spacekinds.All {
		for _, c := range k.Lists {
			if k.Searched {
				lists = append(lists, list{collection: c, method: http.MethodPost, path: c + "/search", body: struct{}{}})
				continue
			}
			lists = append(lists, list{collection: c, method: http.MethodGet, path: c})
		}
	}
	var out []string
	for _, l := range lists {
		collection := l.collection
		resp, err := c.Do(ctx, l.method, "/api/v1/"+l.path, l.body)
		if err != nil {
			return nil, fmt.Errorf("list the %s: %w", collection, err)
		}
		type member struct {
			Name string `json:"name"`
		}
		var page struct {
			Items []member `json:"items"`
			// A search answers only IDs, which are made from the names.
			Edges []struct {
				Node struct {
					ID string `json:"id"`
				} `json:"node"`
			} `json:"edges"`
		}
		if err := json.Unmarshal(resp.Body, &page); err != nil {
			return nil, fmt.Errorf("list the %s: %w", collection, err)
		}
		for _, e := range page.Edges {
			page.Items = append(page.Items, member{Name: e.Node.ID})
		}
		for _, item := range page.Items {
			if strings.HasPrefix(item.Name, scenarioPrefix) {
				out = append(out, collection+": "+item.Name)
			}
		}
	}
	if member, ok := d.Tenants[noRoleName]; ok {
		path := "/api/v1/api-keys/" + url.PathEscape(member.Key) + "/api-key-role-bindings"
		resp, err := c.Do(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, fmt.Errorf("list the member key's role bindings: %w", err)
		}
		var bindings []json.RawMessage
		if err := json.Unmarshal(resp.Body, &bindings); err != nil {
			return nil, fmt.Errorf("list the member key's role bindings: %w", err)
		}
		for range bindings {
			out = append(out, "a role binding of the member key")
		}
	}
	return out, nil
}

// LabTarget is the target the suite file of the deployment m's suite
// names.
func LabTarget(tb testing.TB, m *deployment.Manifest) (Target, error) {
	catalog, err := capabilityprofile.Load()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", deployment.ErrManifest, err)
	}
	s, err := catalog.ByID(m.CapabilityProfile)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", deployment.ErrManifest, err)
	}
	return labTarget(tb, m, s)
}

// labTarget is the target suite s names, of the deployment m. A deployed
// target is m's platform: its public URL, verified against the system
// roots and the certificate authority its caFile names, and its tenants'
// key files.
func labTarget(tb testing.TB, m *deployment.Manifest, s capabilityprofile.Definition) (Target, error) {
	if s.Target != capabilityprofile.TargetDeployed {
		return Process, nil
	}
	if m.Platform == nil {
		return nil, fmt.Errorf("%w: deployment manifest platform: suite %s targets a deployed server, and the run deployed none",
			deployment.ErrManifest, s.ID())
	}
	roots, err := repofiles.Read(tb, m.Platform.CAFile)
	if err != nil {
		return nil, fmt.Errorf("%w: the platform's certificate authority: %w", deployment.ErrManifest, err)
	}
	d, err := NewDeployed(tb, m.Platform.PublicURL, roots, m.Platform.KeyFiles)
	if err != nil {
		return nil, err
	}
	d.RunSpace = m.Platform.RunSpace
	return d, nil
}
