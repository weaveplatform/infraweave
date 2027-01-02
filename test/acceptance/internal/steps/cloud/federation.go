package cloud

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// federationSteps serve the token services a run exchanges its OIDC
// federation token at: AWS STS's AssumeRoleWithWebIdentity, Google's
// Security Token Service and IAM Credentials, and Entra ID's token
// endpoint. Each verifies the token against the scenario's served
// discovery document and JWKS before it applies its cloud's matching. The
// relying parties' configuration is read from test/fixtures/federation.
//
// ref: decision 0006 § "OIDC federation token"
// ref: report 12 section 7
type federationSteps struct {
	w *harness.World
	// sts is the scenario's AWS STS for its servers and launchers, which
	// verifies federation tokens too once it is served.
	sts   *stsSteps
	aws   *awsfake.Fake
	gcp   *gcpfake.Fake
	entra *entrafake.Fake
	srvs  []*httptest.Server
}

// fixtures is where the relying parties' configuration is committed.
const fixtures = "test/fixtures/federation"

func (f *federationSteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		for _, s := range f.srvs {
			s.Close()
		}
		return ctx, nil
	})
	harness.ProcessOnly(sc, `^the cloud token services verify federation tokens against the issuer through ([AB])$`, f.serve)
	sc.Step(`^AWS IAM holds the OIDC provider of the fixture "([^"]+)" in the account "(\d{12})"$`, f.awsProvider)
	sc.Step(`^the AWS role "([^"]+)" trusts web identities as the fixture "([^"]+)" says$`, f.awsRole)
	sc.Step(`^Google Cloud holds the workload identity provider of the fixture "([^"]+)"$`, f.gcpProvider)
	sc.Step(`^Google's service account "([^"]+)" has the IAM policy of the fixture "([^"]+)"$`, f.gcpAccount)
	sc.Step(`^Entra ID's application "([^"]+)" of the tenant "([^"]+)" holds the federated credentials of the fixture "([^"]+)"$`,
		f.entraCredentials)
	sc.Step(`^the cloud token services' clocks run "([^"]+)" ahead$`, f.clocks)
	sc.Step(`^token "(\w+)" creates the context "([^"]+)" in the space "([^"]+)", attached to the stack "([^"]+)", `+
		`through ([AB]), mounting the fixtures "([^"]*)" and setting:$`, f.context)
	sc.Step(`^the (AWS|Google Cloud|Entra) token service exchanged the run "(\w+)"'s verified federation token `+
		`with the subject "([^"]+)"$`, f.exchanged)
	sc.Step(`^the (AWS|Google Cloud|Entra) token service refused the run "(\w+)"'s federation token, answering "([^"]+)"$`,
		f.refused)
	sc.Step(`^the AWS token service read the session tags "([^"]*)", passing on "([^"]*)", in the run "(\w+)"'s tokens$`,
		f.tagged)
	sc.Step(`^Google Cloud issued the run "(\w+)" an access token of the service account "([^"]+)"$`, f.impersonated)
	sc.Step(`^Entra ID matched the run "(\w+)"'s verified federation tokens to the federated credentials "([^"]*)"$`,
		f.matched)
}

// toReplica sends every request to a replica's API listener, keeping its
// path and query, as a token service reaches the issuer's host through
// the deployment's ingress.
type toReplica struct {
	w       *harness.World
	replica string
}

func (t toReplica) RoundTrip(r *http.Request) (*http.Response, error) {
	base, err := url.Parse(t.w.Base(t.replica))
	if err != nil {
		return nil, fmt.Errorf("the replica's URL: %w", err)
	}
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host, r.Host = base.Scheme, base.Host, ""
	return http.DefaultTransport.RoundTrip(r) //nolint:wrapcheck // the transport's own error
}

// serve starts the three token services on the host's loopback, where the
// scenario's run containers reach them, each discovering issuers through
// replica, and keeps their URLs as aws.sts, gcp.url and entra.url. A
// scenario that serves AWS STS for its servers and launchers keeps that
// one fake as AWS's token service, so a worker's role assumed with the
// run's token is verified where the launcher calls.
func (f *federationSteps) serve(replica string) error {
	if f.aws != nil {
		return fmt.Errorf("%w: the token services are already served", harness.ErrStep)
	}
	client := &http.Client{Transport: toReplica{w: f.w, replica: replica}, Timeout: 30 * time.Second}
	f.aws, f.gcp, f.entra = awsfake.New(), gcpfake.New(gcpfake.Options{}), entrafake.New()
	served := map[string]http.Handler{"aws.sts": f.aws, "gcp.url": f.gcp, "entra.url": f.entra}
	if f.sts.fake != nil {
		f.aws = f.sts.fake
		f.w.IDs["aws.sts"] = f.sts.srv.URL
		delete(served, "aws.sts")
	}
	f.aws.SetIssuerClient(client)
	f.gcp.SetIssuerClient(client)
	f.entra.SetIssuerClient(client)
	for name, h := range served {
		srv := httptest.NewServer(h)
		f.srvs = append(f.srvs, srv)
		u, err := url.Parse(srv.URL)
		if err != nil {
			return fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
		f.w.IDs[name] = srv.URL
		f.w.HostPorts = append(f.w.HostPorts, u.Port())
	}
	return nil
}

// fixture is the fixture at path below test/fixtures/federation, with
// the scenario's names resolved.
func (f *federationSteps) fixture(path string) ([]byte, error) {
	b, err := repofiles.Read(f.w.Suite.T, fixtures+"/"+path)
	if err != nil {
		return nil, fmt.Errorf("%w: the fixture %s: %w", harness.ErrStep, path, err)
	}
	return []byte(f.w.Resolve(string(b))), nil
}

func (f *federationSteps) decode(path string, into any) error {
	b, err := f.fixture(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, into); err != nil {
		return fmt.Errorf("%w: the fixture %s: %w", harness.ErrStep, path, err)
	}
	return nil
}

func (f *federationSteps) served() error {
	if f.aws == nil {
		return fmt.Errorf("%w: no token service in this scenario", harness.ErrStep)
	}
	return nil
}

func (f *federationSteps) awsProvider(path, account string) error {
	if err := f.served(); err != nil {
		return err
	}
	var p awsfake.OIDCProvider
	if err := f.decode(path, &p); err != nil {
		return err
	}
	f.aws.AddOIDCProvider(account, p)
	return nil
}

func (f *federationSteps) awsRole(role, path string) error {
	if err := f.served(); err != nil {
		return err
	}
	b, err := f.fixture(path)
	if err != nil {
		return err
	}
	return f.aws.TrustWebIdentity(role, b) //nolint:wrapcheck // names the policy's fault
}

func (f *federationSteps) gcpProvider(path string) error {
	if err := f.served(); err != nil {
		return err
	}
	var p gcpfake.Provider
	if err := f.decode(path, &p); err != nil {
		return err
	}
	return f.gcp.AddProvider(p) //nolint:wrapcheck // names the provider's fault
}

func (f *federationSteps) gcpAccount(email, path string) error {
	if err := f.served(); err != nil {
		return err
	}
	var p gcpfake.Policy
	if err := f.decode(path, &p); err != nil {
		return err
	}
	f.gcp.AddServiceAccount(email, p)
	return nil
}

func (f *federationSteps) entraCredentials(app, tenant, path string) error {
	if err := f.served(); err != nil {
		return err
	}
	var creds []entrafake.FederatedCredential
	if err := f.decode(path, &creds); err != nil {
		return err
	}
	f.entra.AddFederatedCredentials(tenant, app, creds...)
	return nil
}

// clocks moves the time each token service checks a token's exp at by
// ahead.
func (f *federationSteps) clocks(ahead string) error {
	if err := f.served(); err != nil {
		return err
	}
	d, err := time.ParseDuration(ahead)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	now := func() time.Time { return time.Now().Add(d) }
	f.aws.SetClock(now)
	f.gcp.SetClock(now)
	f.entra.SetClock(now)
	return nil
}

// context creates a context in space, attached to stack, whose readable
// mounted files are the fixtures files names, comma-separated, each
// mounted by its base name with the scenario's names resolved, and whose
// readable environment variables are the table's, with their values
// resolved.
func (f *federationSteps) context(ctx context.Context, tok, name, space, stack, replica, files string, table *godog.Table) error {
	elements := []map[string]any{}
	for _, row := range table.Rows {
		if len(row.Cells) != 2 {
			return fmt.Errorf("%w: a variable row has %d cells, want 2", harness.ErrStep, len(row.Cells))
		}
		elements = append(elements, map[string]any{
			"id": row.Cells[0].Value, "type": "ENVIRONMENT_VARIABLE", "value": f.w.Resolve(row.Cells[1].Value), "writeOnly": false,
		})
	}
	for path := range strings.SplitSeq(files, ",") {
		if path = strings.TrimSpace(path); path == "" {
			continue
		}
		b, err := f.fixture(path)
		if err != nil {
			return err
		}
		elements = append(elements, map[string]any{
			"id": filepath.Base(path), "type": "FILE_MOUNT", "value": base64.StdEncoding.EncodeToString(b), "writeOnly": false,
		})
	}
	body, err := json.Marshal(map[string]any{
		"name": name, "space": f.w.Resolve(space), "configAttachments": elements,
		"stackAttachments": []map[string]any{{"stack": stack, "priority": 0}},
	})
	if err != nil {
		return fmt.Errorf("the context: %w", err)
	}
	if _, err := f.w.Do(ctx, replica, tok, http.MethodPost, "/api/v1/contexts", json.RawMessage(body)); err != nil {
		return err //nolint:wrapcheck // names the request
	}
	if r := f.w.Last(); r.Status != http.StatusCreated {
		return fmt.Errorf("%w: the context answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return nil
}

// exchange is one token service's answer to a run's token: whether it
// verified the token, whether it issued credentials, the subject it read,
// the federated credential it matched, the refusal it answered, and the
// AWS session tags it read, as sorted key=value pairs, with the keys
// they pass on.
type exchange struct {
	verified, issued    bool
	subject, credential string
	refusal             string
	tags, transitive    string
}

// exchanges are the answers cloud gave to the tokens of the run kept as
// run, attributed by the runId claim, in arrival order; Google's are its
// token exchanges.
func (f *federationSteps) exchanges(cloud, run string) ([]exchange, error) {
	if err := f.served(); err != nil {
		return nil, err
	}
	id, ok := f.w.IDs[run]
	if !ok {
		return nil, fmt.Errorf("%w: no run %q", harness.ErrStep, run)
	}
	var out []exchange
	switch cloud {
	case "AWS":
		for _, c := range f.aws.Calls() {
			if c.Action == "AssumeRoleWithWebIdentity" && c.Claims.String("runId") == id {
				out = append(out, exchange{
					verified: c.Verified, issued: c.Status == http.StatusOK, subject: c.Claims.String("sub"),
					refusal: strings.TrimSuffix(c.Code+": "+c.Message, ": "),
					tags:    pairs(c.Tags), transitive: strings.Join(c.TransitiveTagKeys, ", "),
				})
			}
		}
	case "Google Cloud":
		for _, c := range f.gcp.Calls() {
			if c.Action == "token" && c.Claims.String("runId") == id {
				out = append(out, exchange{
					verified: c.Verified, issued: c.Status == http.StatusOK, subject: c.Subject, refusal: c.Error,
				})
			}
		}
	default:
		for _, c := range f.entra.Calls() {
			if c.Grant == entrafake.GrantAssertion && c.Claims.String("runId") == id {
				out = append(out, exchange{
					verified: c.Verified, issued: c.Status == http.StatusOK, subject: c.Claims.String("sub"),
					credential: c.Credential, refusal: c.Error,
				})
			}
		}
	}
	return out, nil
}

// exchanged checks that cloud issued credentials for a verified token of
// the run whose subject is subject, after the scenario's names resolve.
func (f *federationSteps) exchanged(cloud, run, subject string) error {
	all, err := f.exchanges(cloud, run)
	if err != nil {
		return err
	}
	subject = f.w.Resolve(subject)
	for _, e := range all {
		if e.issued && e.verified && e.subject == subject {
			return nil
		}
	}
	return fmt.Errorf("%w: %s exchanged no verified token of %s with the subject %q: %+v", harness.ErrStep, cloud, run, subject, all)
}

// pairs is tags as key=value pairs sorted by key, comma-separated.
func pairs(tags map[string]string) string {
	out := make([]string, 0, len(tags))
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		out = append(out, k+"="+tags[k])
	}
	return strings.Join(out, ", ")
}

// tagged checks that AWS read the session tags want, with the scenario's
// names resolved, and the transitive keys passing in every verified
// token of the run it received, at least one; empty wants none.
func (f *federationSteps) tagged(want, passing, run string) error {
	all, err := f.exchanges("AWS", run)
	if err != nil {
		return err
	}
	want = f.w.Resolve(want)
	verified := 0
	for _, e := range all {
		if !e.verified {
			continue
		}
		verified++
		if e.tags != want || e.transitive != passing {
			return fmt.Errorf("%w: AWS read the session tags %q passing on %q in a token of %s, want %q passing on %q",
				harness.ErrStep, e.tags, e.transitive, run, want, passing)
		}
	}
	if verified == 0 {
		return fmt.Errorf("%w: AWS verified no token of %s: %+v", harness.ErrStep, run, all)
	}
	return nil
}

// refused checks that cloud refused every token of the run it received,
// at least one, and that a refusal's answer holds want.
func (f *federationSteps) refused(cloud, run, want string) error {
	all, err := f.exchanges(cloud, run)
	if err != nil {
		return err
	}
	if len(all) == 0 {
		return fmt.Errorf("%w: %s received no token of %s", harness.ErrStep, cloud, run)
	}
	held := false
	for _, e := range all {
		if e.issued {
			return fmt.Errorf("%w: %s exchanged a token of %s: %+v", harness.ErrStep, cloud, run, all)
		}
		held = held || strings.Contains(e.refusal, want)
	}
	if !held {
		return fmt.Errorf("%w: %s refused %s answering %+v, not %q", harness.ErrStep, cloud, run, all, want)
	}
	return nil
}

// impersonated checks that IAM Credentials issued an access token of the
// service account email to a principal whose token was the run's.
func (f *federationSteps) impersonated(run, email string) error {
	if err := f.served(); err != nil {
		return err
	}
	id := f.w.IDs[run]
	for _, c := range f.gcp.Calls() {
		if c.Action == "generateAccessToken" && c.Status == http.StatusOK && c.ServiceAccount == email &&
			c.Claims.String("runId") == id {
			return nil
		}
	}
	return fmt.Errorf("%w: Google Cloud issued %s no access token of %s", harness.ErrStep, run, email)
}

// matched checks the federated credentials Entra ID matched the run's
// verified tokens to, comma-separated, in order, each token issued.
func (f *federationSteps) matched(run, want string) error {
	all, err := f.exchanges("Entra", run)
	if err != nil {
		return err
	}
	got := make([]string, 0, len(all))
	for _, e := range all {
		if !e.issued || !e.verified {
			return fmt.Errorf("%w: Entra ID refused a token of %s: %+v", harness.ErrStep, run, e)
		}
		got = append(got, e.credential)
	}
	if strings.Join(got, ", ") != want {
		return fmt.Errorf("%w: %s matched %q, want %q", harness.ErrStep, run, strings.Join(got, ", "), want)
	}
	return nil
}
