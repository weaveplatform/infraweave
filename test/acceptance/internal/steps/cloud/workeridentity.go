package cloud

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// identityHeader is the secret the launchers' managed identity endpoint
// asks for in X-IDENTITY-HEADER, as App Service's does.
const identityHeader = "acceptance-identity-header"

// registerWorkerIdentity registers the steps of Azure integrations that
// trust the identity the launchers hold on their cloud platform.
func (e *entraSteps) registerWorkerIdentity(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^the launchers hold the Azure managed identity "([^"]+)" and the Google service account "(\d+)"$`,
		e.workerIdentity)
	harness.ProcessOnly(sc, `^the launchers' cluster projects them the token of the service account "([^"]+)"$`, e.projected)
	sc.Step(`^the application of the Azure integration "(\w+)" trusts the worker identities:$`, e.trustsWorkers)
	sc.Step(`^Entra ID issued the application of the Azure integration "(\w+)" tokens for the launchers' `+
		`(Azure managed identity|Google service account|Kubernetes service account)$`, e.issuedWorker)
	sc.Step(`^the launchers' (Azure managed identity|Google service account) answered (\d+) tokens?$`, e.answered)
	harness.ProcessOnly(sc, `^no token of the launchers' identities is in an answer, a server's log, the database or any of at least `+
		`(\d+) objects of the scenario's bucket$`, e.identityNowhere)
}

// platformOf is the fake's platform of the identity the scenario names.
func platformOf(kind string) string {
	switch kind {
	case "Google service account":
		return identityfake.GCP
	case "Kubernetes service account":
		return identityfake.Kubernetes
	}
	return identityfake.Azure
}

// entraCA gives the scenario's servers and launchers Entra ID's
// certificate to trust, through the one CA file the scenario's fakes
// fill.
type entraCA struct{ ca []byte }

func (c entraCA) VCS(context.Context, *harness.World) (map[string]any, []byte, error) {
	return nil, c.ca, nil
}

func (entraCA) Stop() {}

// workerIdentity serves the launchers' platform: an App Service managed
// identity endpoint answering tokens of the object ID oid and a Compute
// Engine metadata server answering ID tokens of the unique ID uid, each
// under its own issuer, which the scenario keeps as identity.azure and
// identity.gcp. The launchers and worker controllers the scenario
// starts from now on reach both, and Entra ID over TLS, trusting its
// certificate through launcher.ca_file; the servers' Azure credentials
// are blanked in their environment so azidentity selects the managed
// identity. Entra ID discovers the identities' issuers directly and any
// other through the replica serveRuns names.
func (e *entraSteps) workerIdentity(oid, uid string) error {
	if err := e.need(); err != nil {
		return err
	}
	if e.identity != nil {
		return fmt.Errorf("%w: the launchers already hold an identity", harness.ErrStep)
	}
	e.identity = identityfake.New(oid, identityHeader, uid)
	e.identitySrv = e.identity.Start()
	u, err := url.Parse(e.identitySrv.URL)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	e.w.Fakes = append(e.w.Fakes, entraCA{ca: e.srv.CA})
	e.w.IDs["identity.azure"] = e.identity.Issuer(identityfake.Azure)
	e.w.IDs["identity.gcp"] = e.identity.Issuer(identityfake.GCP)
	for k, v := range map[string]string{
		"IDENTITY_ENDPOINT": e.identitySrv.URL + "/azure/msi/token", "IDENTITY_HEADER": identityHeader,
		"GCE_METADATA_HOST": u.Host, "AZURE_AUTHORITY_HOST": e.srv.URL,
		"AZURE_TOKEN_CREDENTIALS": "", "AZURE_TENANT_ID": "", "AZURE_CLIENT_ID": "", "AZURE_CLIENT_SECRET": "",
		"AZURE_FEDERATED_TOKEN_FILE": "", "MSI_ENDPOINT": "", "IMDS_ENDPOINT": "",
	} {
		e.w.SetLauncherEnv(k, v)
	}
	e.fake.SetIssuerClient(e.issuerClient())
	return nil
}

// projected writes a token of the Kubernetes service account subject to
// the file AZURE_FEDERATED_TOKEN_FILE names in the environment of the
// launchers and worker controllers the scenario starts from now on, as
// the workload identity webhook mounts it, and keeps the cluster's issuer
// as identity.kubernetes.
func (e *entraSteps) projected(subject string) error {
	if e.identity == nil {
		return fmt.Errorf("%w: the launchers' platform is not served", harness.ErrStep)
	}
	file := filepath.Join(e.w.Dir, "azure-identity-token")
	if err := os.WriteFile(file, []byte(e.identity.Project(subject)), 0o600); err != nil {
		return fmt.Errorf("%w: write the projected token: %w", harness.ErrStep, err)
	}
	e.w.IDs["identity.kubernetes"] = e.identity.Issuer(identityfake.Kubernetes)
	e.w.SetLauncherEnv("AZURE_FEDERATED_TOKEN_FILE", file)
	return nil
}

// issuerClient is the client Entra ID discovers issuers with: the
// launchers' identities' and those under a URL in e.direct directly, and
// the rest through the replica
// serveRuns names, or directly before it names one.
func (e *entraSteps) issuerClient() *http.Client {
	return &http.Client{Transport: issuers{e: e}, Timeout: 30 * time.Second}
}

type issuers struct{ e *entraSteps }

func (i issuers) RoundTrip(r *http.Request) (*http.Response, error) {
	direct := i.e.replica == "" || (i.e.identitySrv != nil && strings.HasPrefix(r.URL.String(), i.e.identitySrv.URL+"/"))
	for _, base := range i.e.direct {
		direct = direct || strings.HasPrefix(r.URL.String(), base+"/")
	}
	if direct {
		return http.DefaultTransport.RoundTrip(r) //nolint:wrapcheck // the transport's own error
	}
	return toReplica{w: i.e.w, replica: i.e.replica}.RoundTrip(r)
}

// trustsWorkers checks that the integration's federated credentials are
// the table's issuers and subjects alone, in any order, after the
// scenario's names resolve, each for api://AzureADTokenExchange.
func (e *entraSteps) trustsWorkers(name string, table *godog.Table) error {
	a, err := e.app(name)
	if err != nil {
		return err
	}
	var want, got []string
	for _, row := range table.Rows {
		want = append(want, e.w.Resolve(row.Cells[0].Value)+" "+e.w.Resolve(row.Cells[1].Value))
	}
	for _, c := range e.fake.CredentialsOf(a.ID) {
		if !slices.Equal(c.Audiences, []string{"api://AzureADTokenExchange"}) || !strings.HasPrefix(c.Name, "infraweave-") {
			return fmt.Errorf("%w: credential %+v", harness.ErrStep, c)
		}
		got = append(got, c.Issuer+" "+c.Subject)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: the application trusts %q, want %q", harness.ErrStep, got, want)
	}
	return nil
}

// issuedWorker checks that Entra issued a token for each client
// assertion it received as the integration's application, each a
// verified token a federated credential matched, and that at least one
// was a token of the launchers' identity of kind.
func (e *entraSteps) issuedWorker(name, kind string) error {
	a, err := e.app(name)
	if err != nil {
		return err
	}
	if e.identity == nil {
		return fmt.Errorf("%w: the launchers hold no identity", harness.ErrStep)
	}
	platform := platformOf(kind)
	n := 0
	for _, c := range e.fake.Calls() {
		if c.Grant != entrafake.GrantAssertion || c.Client != a.AppID {
			continue
		}
		if c.Status != http.StatusOK || !c.Verified || !strings.HasPrefix(c.Credential, "infraweave-") {
			return fmt.Errorf("%w: Entra answered an assertion of %s: %+v", harness.ErrStep, a.AppID, c)
		}
		if c.Claims.String("iss") == e.identity.Issuer(platform) && c.Claims.String("sub") == e.identity.Subject(platform) {
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("%w: Entra received no assertion of the %s as %s", harness.ErrStep, kind, a.AppID)
	}
	return nil
}

// answered checks how many tokens the launchers' identity of kind
// issued, so a scenario shows which identity its launchers asked.
func (e *entraSteps) answered(kind string, n int) error {
	if e.identity == nil {
		return fmt.Errorf("%w: the launchers hold no identity", harness.ErrStep)
	}
	got := 0
	for _, c := range e.identity.Calls() {
		if c.Platform == platformOf(kind) && c.Token != "" {
			got++
		}
	}
	if got != n {
		return fmt.Errorf("%w: the %s answered %d tokens, want %d", harness.ErrStep, kind, got, n)
	}
	return nil
}

// identityNowhere checks that no token the launchers' identities issued
// is in any of at least n objects of the scenario's bucket, an answer, a
// server's log or the database, as nowhere does for client secrets.
func (e *entraSteps) identityNowhere(ctx context.Context, n int) error {
	if e.identity == nil {
		return fmt.Errorf("%w: the launchers hold no identity", harness.ErrStep)
	}
	var tokens []string
	for _, c := range e.identity.Calls() {
		if c.Token != "" {
			tokens = append(tokens, c.Token)
		}
	}
	if len(tokens) == 0 {
		return fmt.Errorf("%w: the launchers' identities issued no token", harness.ErrStep)
	}
	return e.absent(ctx, n, tokens, "an identity token")
}
