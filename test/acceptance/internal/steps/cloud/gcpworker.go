package cloud

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/gcpfake"
	"github.com/weaveplatform/infraweave/internal/cloud/identityfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// gcpAudiencePrefix is what a workload identity provider's default
// audience starts with, followed by its full resource name: the aud an
// AWS role's or a Google service account's token carries.
const gcpAudiencePrefix = "https://iam.googleapis.com/"

// registerWorker registers the steps of Google Cloud integrations whose
// token the launchers generate: the customer's Security Token Service and
// IAM Credentials the launchers reach over TLS, the providers that trust
// the launchers' identity, and the service accounts they may impersonate.
func (g *gcpIntegrationSteps) registerWorker(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^the launchers reach Google Cloud's Security Token Service and IAM Credentials$`, g.serveLaunchers)
	sc.Step(`^Google Cloud's provider "([^"]+)" trusts the launchers' (AWS role|Azure managed identity|Google service account)`+
		`(?: for the audience "([^"]+)")?$`, g.trustLaunchers)
	sc.Step(`^Google Cloud holds the service account "([^"]+)", kept as "(\w+)", which (the launchers' (?:AWS role|Azure managed `+
		`identity|Google service account) through the provider "[^"]+"|no one) may impersonate$`, g.customerAccount)
	sc.Step(`^every exchange at Google Cloud's Security Token Service took a verified token of the launchers' `+
		`(AWS role|Azure managed identity|Google service account) for the provider "([^"]+)", and there was one$`, g.exchangedLaunchers)
	harness.ProcessOnly(sc, `^the servers hold no Google Cloud project or credential$`, g.serversHoldNone)
}

// serveLaunchers serves the customer's Security Token Service and IAM
// Credentials over TLS, holding no provider and no service account yet,
// and points the launchers' launcher.cloud.gcp endpoints at them, trusting
// their certificate through launcher.ca_file. The servers' settings name
// no Google Cloud: the launchers alone call it. The fake discovers the
// launchers' identities' issuers, which listen on the host's loopback,
// directly.
func (g *gcpIntegrationSteps) serveLaunchers() error {
	if g.fake != nil {
		return fmt.Errorf("%w: Google Cloud is already served", harness.ErrStep)
	}
	g.fake = gcpfake.New(gcpfake.Options{})
	g.fake.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	g.srv = httptest.NewTLSServer(g.fake)
	g.w.Fakes = append(g.w.Fakes, entraCA{ca: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: g.srv.Certificate().Raw})})
	g.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_GCP_STS_ENDPOINT", g.srv.URL)
	g.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_GCP_IAMCREDENTIALS_ENDPOINT", g.srv.URL)
	return nil
}

// launcherIdentity is the issuer and subject of the launchers' identity
// of kind, as the scenario's hosting steps serve it.
func (g *gcpIntegrationSteps) launcherIdentity(kind string) (issuer, subject string, err error) {
	if kind == "AWS role" {
		if g.hosts.awsIssuer == "" {
			return "", "", fmt.Errorf("%w: the launchers do not run on AWS", harness.ErrStep)
		}
		return g.hosts.awsIssuer, g.hosts.awsRole, nil
	}
	id := g.hosts.entra.identity
	if id == nil {
		return "", "", fmt.Errorf("%w: the launchers hold no identity", harness.ErrStep)
	}
	platform := identityfake.Azure
	if kind == "Google service account" {
		platform = identityfake.GCP
	}
	return id.Issuer(platform), id.Subject(platform), nil
}

// trustLaunchers adds the workload identity provider name, which maps
// google.subject from the token's sub and takes the tokens of the
// launchers' identity of kind's issuer for audience, the provider's
// default audience when empty.
func (g *gcpIntegrationSteps) trustLaunchers(name, kind, audience string) error {
	if err := g.need(); err != nil {
		return err
	}
	issuer, _, err := g.launcherIdentity(kind)
	if err != nil {
		return err
	}
	if audience == "" {
		audience = gcpAudiencePrefix + name
	}
	if err := g.fake.AddProvider(gcpfake.Provider{
		Name: name, AttributeMapping: map[string]string{"google.subject": "assertion.sub"},
		OIDC: gcpfake.OIDC{IssuerURI: issuer, AllowedAudiences: []string{audience}},
	}); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return nil
}

// customerAccount adds the customer's service account email, kept as
// name, whose policy grants roles/iam.workloadIdentityUser to the
// launchers' identity's subject in the provider's pool as who names it,
// or to no one.
func (g *gcpIntegrationSteps) customerAccount(email, name, who string) error {
	if err := g.need(); err != nil {
		return err
	}
	var policy gcpfake.Policy
	if who != "no one" {
		rest := strings.TrimPrefix(who, "the launchers' ")
		kind, provider, _ := strings.Cut(rest, " through the provider ")
		_, subject, err := g.launcherIdentity(kind)
		if err != nil {
			return err
		}
		pool, _, _ := strings.Cut(strings.Trim(provider, `"`), "/providers/")
		policy.Bindings = []gcpfake.Binding{{
			Role: "roles/iam.workloadIdentityUser", Members: []string{"principal://iam.googleapis.com/" + pool + "/subject/" + subject},
		}}
	}
	g.fake.AddServiceAccount(email, policy)
	g.w.IDs[name] = email
	return nil
}

// exchangedLaunchers checks that every exchange the Security Token
// Service received took a verified token of the launchers' identity of
// kind for provider, that one was answered with a token, and that every
// impersonation that issued a token was by that identity through it.
func (g *gcpIntegrationSteps) exchangedLaunchers(kind, provider string) error {
	if err := g.need(); err != nil {
		return err
	}
	_, subject, err := g.launcherIdentity(kind)
	if err != nil {
		return err
	}
	exchanges := 0
	for _, c := range g.fake.Calls() {
		switch {
		case c.Action == "token":
			if !c.Verified || c.Subject != subject || c.Provider != provider {
				return fmt.Errorf("%w: an exchange took %q through %q, verified %t: %s", harness.ErrStep, c.Subject, c.Provider,
					c.Verified, c.Error)
			}
			if c.Status == http.StatusOK {
				exchanges++
			}
		case c.Action == "generateAccessToken" && c.Token != "":
			if c.Subject != subject || c.Provider != provider {
				return fmt.Errorf("%w: %s was impersonated by %q through %q", harness.ErrStep, c.ServiceAccount, c.Subject, c.Provider)
			}
		}
	}
	if exchanges == 0 {
		return fmt.Errorf("%w: the Security Token Service answered no exchange of %s with a token", harness.ErrStep, subject)
	}
	return nil
}

// serversHoldNone checks that the servers' settings hold no cloud.gcp
// and their environment no Google Cloud credential or metadata server,
// so nothing of Google Cloud's reaches a run from them.
func (g *gcpIntegrationSteps) serversHoldNone() error {
	if s, ok := g.w.Settings["cloud"]["gcp"]; ok {
		b, _ := json.Marshal(s) // settings decoded from YAML always encode
		return fmt.Errorf("%w: the servers' settings hold cloud.gcp %s", harness.ErrStep, b)
	}
	for _, kv := range g.w.Environment() {
		name, value, _ := strings.Cut(kv, "=")
		if value != "" && (name == "GOOGLE_APPLICATION_CREDENTIALS" || name == "GCE_METADATA_HOST" ||
			name == "GOOGLE_OAUTH_ACCESS_TOKEN") {
			return fmt.Errorf("%w: the servers' environment sets %s", harness.ErrStep, name)
		}
	}
	return nil
}
