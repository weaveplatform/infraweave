package cloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// gcpIntegrationSteps serve the Google Cloud IAM and IAM Credentials the
// installation creates each stack's service account in and mints its
// tokens through, over TLS, and its Security Token Service when the
// servers reach it from another cloud.
type gcpIntegrationSteps struct {
	w     *harness.World
	gcp   *gcpSteps
	hosts *hostSteps
	fake  *gcpfake.Fake
	srv   *httptest.Server
	// subject is the host identity the installation's federated token
	// exchanges, empty when the servers are the Google Cloud host's own
	// service account.
	subject string
}

func (g *gcpIntegrationSteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if g.srv != nil {
			g.srv.Close()
		}
		return ctx, nil
	})
	harness.ProcessOnly(sc, `^the installation creates stacks' Google Cloud service accounts in the project "([a-z][a-z0-9-]+)" `+
		`as the servers' service account$`, g.asHost)
	harness.ProcessOnly(sc, `^the installation creates stacks' Google Cloud service accounts in the project "([a-z][a-z0-9-]+)" `+
		`as the service account "([^"]+)", which the servers' AWS role's web identity tokens impersonate through the `+
		`provider "([^"]+)"$`, g.asAWS)
	harness.ProcessOnly(sc, `^the installation creates stacks' Google Cloud service accounts in the project "([a-z][a-z0-9-]+)" `+
		`as the service account "([^"]+)", which the servers' managed identity's tokens for the Entra application "([^"]+)" `+
		`impersonate through the provider "([^"]+)"$`, g.asAzure)
	sc.Step(`^Google Cloud holds (\d+) service accounts?$`, g.holds)
	sc.Step(`^the answer's serviceAccountEmail is the service account Google Cloud created for the stack "([^"]+)" of the `+
		`account "(\w+)", kept as "(\w+)"$`, g.created)
	sc.Step(`^the answer's serviceAccountEmail is "(\w+)" and its tokenScopes are "([^"]*)"$`, g.answer)
	sc.Step(`^the answer's Google Cloud integration is "(\w+)" with the token scopes "([^"]*)"$`, g.stackShows)
	sc.Step(`^Google Cloud created (\d+) service accounts? in all$`, g.creates)
	sc.Step(`^Google Cloud issued the service account "(\w+)" (\d+) tokens? with the scopes "([^"]+)" for 3600 seconds, `+
		`whose digests are kept as "([^"]+)"$`, g.issued)
	sc.Step(`^Google Cloud issued the service account "(\w+)" no token after the (\d+) it issued$`, g.noMore)
	sc.Step(`^Google Cloud refuses the next call with PERMISSION_DENIED$`, g.refuse)
	sc.Step(`^Google Cloud answers the first (\d+) reads of each service account it creates as if it were unknown$`, g.delay)
	sc.Step(`^Google Cloud answered the last read of the service account "(\w+)" after refusing (\d+)$`, g.readAfter)
	sc.Step(`^Google Cloud's Security Token Service exchanged a verified token of the subject "([^"]+)" for the installation's `+
		`service account "([^"]+)"$`, g.exchanged)
	harness.ProcessOnly(sc, `^no token Google Cloud issued is in an answer, a server's log, the database or any of at least `+
		`(\d+) objects of the scenario's bucket$`, g.nowhere)
	g.registerWorker(sc)
}

// serve starts the fake for the installation o names in project and
// gives the servers cloud.gcp with Google's endpoints at it, trusting its
// certificate through ca_file, and identity and its members.
func (g *gcpIntegrationSteps) serve(project string, o gcpfake.Options, identity map[string]any) error {
	if g.fake != nil {
		return fmt.Errorf("%w: the installation already has a Google Cloud project", harness.ErrStep)
	}
	o.Project = project
	g.fake = gcpfake.New(o)
	g.fake.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	g.srv = httptest.NewTLSServer(g.fake)
	ca := filepath.Join(g.w.Dir, "gcp-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: g.srv.Certificate().Raw}), 0o600); err != nil {
		return fmt.Errorf("%w: write Google Cloud's certificate: %w", harness.ErrStep, err)
	}
	settings := map[string]any{
		"project": project, "iam_endpoint": g.srv.URL, "iamcredentials_endpoint": g.srv.URL,
		"sts_endpoint": g.srv.URL, "ca_file": ca,
	}
	for k, v := range identity {
		settings[k] = v
	}
	cloudSettings(g.w)["gcp"] = settings
	return nil
}

// asHost has the installation act in project as the servers'
// Google Cloud host's service account, whose access token the metadata server
// issues.
func (g *gcpIntegrationSteps) asHost(project string) error {
	if g.gcp.servers == nil {
		return fmt.Errorf("%w: the servers do not run on Google Cloud", harness.ErrStep)
	}
	return g.serve(project, gcpfake.Options{Token: g.gcp.servers.AccessToken()}, map[string]any{"identity": "default"})
}

// federate has the installation act in project as the service account
// email, which provider's subject may impersonate once the provider
// takes the issuer's tokens for audience.
func (g *gcpIntegrationSteps) federate(project, email, provider, issuer, audience, subject string, identity map[string]any) error {
	if err := g.serve(project, gcpfake.Options{Account: email}, identity); err != nil {
		return err
	}
	if err := g.fake.AddProvider(gcpfake.Provider{
		Name: provider, AttributeMapping: map[string]string{"google.subject": "assertion.sub"},
		OIDC: gcpfake.OIDC{IssuerURI: issuer, AllowedAudiences: []string{audience}},
	}); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	pool, _, _ := strings.Cut(provider, "/providers/")
	g.fake.AddServiceAccount(email, gcpfake.Policy{Bindings: []gcpfake.Binding{{
		Role: "roles/iam.workloadIdentityUser", Members: []string{"principal://iam.googleapis.com/" + pool + "/subject/" + subject},
	}}})
	g.subject = subject
	return nil
}

// asAWS has the installation act in project as email, which the servers'
// AWS role's outbound web identity tokens impersonate through provider.
// An @objectstore scenario's servers hold the object store's key, which
// the SDK's chain takes before the host's session, so the fake STS knows
// that key as the role, whose ARN is then the tokens' subject as the
// session's is.
func (g *gcpIntegrationSteps) asAWS(ctx context.Context, project, email, provider string) error {
	if g.hosts.awsIssuer == "" {
		return fmt.Errorf("%w: the servers do not run on AWS", harness.ErrStep)
	}
	if slices.Contains(g.w.Tags, "@objectstore") {
		store, err := g.w.Suite.Deps.ObjectStore(ctx)
		if err != nil {
			return err //nolint:wrapcheck // names @objectstore
		}
		g.hosts.sts.fake.AddCaller(store.AccessKey, g.hosts.sts.account, g.hosts.awsRole)
	}
	return g.federate(project, email, provider, g.hosts.awsIssuer, "https://iam.googleapis.com/"+provider, g.hosts.awsRole,
		map[string]any{"identity": "aws", "workload_identity_provider": provider, "service_account": email})
}

// asAzure has the installation act in project as email, which the
// servers' managed identity's tokens for app impersonate through
// provider.
func (g *gcpIntegrationSteps) asAzure(project, email, app, provider string) error {
	if g.hosts.servers == nil {
		return fmt.Errorf("%w: the servers do not run on Azure", harness.ErrStep)
	}
	return g.federate(project, email, provider, g.hosts.servers.Issuer(identityfake.Azure), app,
		g.hosts.servers.Subject(identityfake.Azure),
		map[string]any{"identity": "azure", "workload_identity_provider": provider, "service_account": email, "audience": app})
}

func (g *gcpIntegrationSteps) need() error {
	if g.fake == nil {
		return fmt.Errorf("%w: the installation has no Google Cloud project", harness.ErrStep)
	}
	return nil
}

// holds checks how many service accounts the installation's project
// holds.
func (g *gcpIntegrationSteps) holds(n int) error {
	if err := g.need(); err != nil {
		return err
	}
	if got := len(g.fake.Created()); got != n {
		return fmt.Errorf("%w: the project holds %d service accounts, want %d", harness.ErrStep, got, n)
	}
	return nil
}

// creates checks how many service accounts the installation created in
// all, counting the accounts IAM answered created.
func (g *gcpIntegrationSteps) creates(n int) error {
	if err := g.need(); err != nil {
		return err
	}
	got := 0
	for _, c := range g.fake.Calls() {
		if c.Action == "create" && c.Status == http.StatusOK {
			got++
		}
	}
	if got != n {
		return fmt.Errorf("%w: Google Cloud created %d service accounts, want %d", harness.ErrStep, got, n)
	}
	return nil
}

// gcpView is a StackIntegrationGcp as an answer holds it.
type gcpView struct {
	Activated           bool     `json:"activated"`
	ServiceAccountEmail *string  `json:"serviceAccountEmail"`
	TokenScopes         []string `json:"tokenScopes"`
}

// integration is the last answer's StackIntegrationGcp.
func (g *gcpIntegrationSteps) integration() (gcpView, error) {
	var v gcpView
	r := g.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &v) != nil {
		return v, fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return v, nil
}

// created checks that the last answer, an activated integration, names
// the one service account the project holds for the stack slug, whose
// account ID is iw- and the stack's ULID in lower case, display name the
// slug and description infraweave-<account>-<ULID>, and keeps its email
// as name.
func (g *gcpIntegrationSteps) created(slug, account, name string) error {
	if err := g.need(); err != nil {
		return err
	}
	v, err := g.integration()
	if err != nil {
		return err
	}
	if !v.Activated || v.ServiceAccountEmail == nil {
		return fmt.Errorf("%w: the integration is not activated: %s", harness.ErrStep, g.w.Last().Body)
	}
	for _, sa := range g.fake.Created() {
		if sa.Email != *v.ServiceAccountEmail {
			continue
		}
		id, _, _ := strings.Cut(sa.Email, "@")
		ulid, ok := strings.CutPrefix(id, "iw-")
		if !ok || len(ulid) != 26 || ulid != strings.ToLower(ulid) || sa.DisplayName != slug ||
			sa.Description != "infraweave-"+account+"-"+strings.ToUpper(ulid) {
			return fmt.Errorf("%w: the service account is %+v", harness.ErrStep, sa)
		}
		g.w.IDs[name] = sa.Email
		return nil
	}
	return fmt.Errorf("%w: the project holds no service account %s", harness.ErrStep, *v.ServiceAccountEmail)
}

// answer checks the last answer's account, the one kept as name or none
// when name is none, and its scopes, comma-separated.
func (g *gcpIntegrationSteps) answer(name, scopes string) error {
	v, err := g.integration()
	if err != nil {
		return err
	}
	return v.is(g.w, name, scopes)
}

// is checks v: activated with the account kept as name and the scopes
// want, comma-separated, or not activated with no account and no scopes
// when name is none.
func (v gcpView) is(w *harness.World, name, want string) error {
	if name == "none" {
		if v.Activated || v.ServiceAccountEmail != nil || v.TokenScopes == nil || len(v.TokenScopes) != 0 {
			return fmt.Errorf("%w: the integration is %+v", harness.ErrStep, v)
		}
		return nil
	}
	if !v.Activated || v.ServiceAccountEmail == nil || *v.ServiceAccountEmail != w.IDs[name] ||
		!slices.Equal(v.TokenScopes, splitList(want)) {
		return fmt.Errorf("%w: the integration is %+v", harness.ErrStep, v)
	}
	return nil
}

// stackShows checks the Google Cloud integration the last answer, a
// stack, shows in its integrations.
func (g *gcpIntegrationSteps) stackShows(name, scopes string) error {
	var v struct {
		Integrations *struct {
			GCP gcpView `json:"gcp"`
		} `json:"integrations"`
	}
	r := g.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &v) != nil || v.Integrations == nil {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return v.Integrations.GCP.is(g.w, name, scopes)
}

// tokens are the generateAccessToken calls that issued the account kept
// as name a token, in order.
func (g *gcpIntegrationSteps) tokens(name string) ([]gcpfake.Call, error) {
	if err := g.need(); err != nil {
		return nil, err
	}
	email := g.w.IDs[name]
	var out []gcpfake.Call
	for _, c := range g.fake.Calls() {
		if c.Action == "generateAccessToken" && c.ServiceAccount == email && c.Token != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

// issued checks that Google Cloud issued the account kept as account n
// tokens, each with scopes, comma-separated, and a lifetime of 3600
// seconds, and keeps the line a hook prints of each, "gcp:" and its
// SHA-256, under names, comma-separated, in order.
func (g *gcpIntegrationSteps) issued(account string, n int, scopes, names string) error {
	calls, err := g.tokens(account)
	if err != nil {
		return err
	}
	keep := splitList(names)
	if len(calls) != n || len(keep) != n {
		return fmt.Errorf("%w: Google Cloud issued %d tokens, want %d kept as %q", harness.ErrStep, len(calls), n, names)
	}
	for i, c := range calls {
		if !slices.Equal(c.Scopes, splitList(scopes)) || c.Lifetime != "3600s" {
			return fmt.Errorf("%w: token %d has the scopes %q for %s", harness.ErrStep, i+1, c.Scopes, c.Lifetime)
		}
		sum := sha256.Sum256([]byte(c.Token))
		g.w.IDs[keep[i]] = "gcp: " + hex.EncodeToString(sum[:])
	}
	return nil
}

// noMore checks that Google Cloud issued the account kept as account no
// token beyond the n it had.
func (g *gcpIntegrationSteps) noMore(account string, n int) error {
	calls, err := g.tokens(account)
	if err != nil {
		return err
	}
	if len(calls) != n {
		return fmt.Errorf("%w: Google Cloud issued %d tokens, want %d", harness.ErrStep, len(calls), n)
	}
	return nil
}

// refuse has Google Cloud answer the next call 403 PERMISSION_DENIED.
func (g *gcpIntegrationSteps) refuse() error {
	if err := g.need(); err != nil {
		return err
	}
	g.fake.FailNext(gcpfake.FaultDenied, 1)
	return nil
}

// delay has IAM answer the first n reads of each account it creates from
// now on 404 NOT_FOUND, as it does until it has replicated one.
func (g *gcpIntegrationSteps) delay(n int) error {
	if err := g.need(); err != nil {
		return err
	}
	g.fake.DelayReads(n)
	return nil
}

// readAfter checks that the installation read the account kept as name
// until Google Cloud answered it, refused of the reads having failed.
func (g *gcpIntegrationSteps) readAfter(name string, refused int) error {
	if err := g.need(); err != nil {
		return err
	}
	var got []int
	for _, c := range g.fake.Calls() {
		if c.Action == "get" && c.ServiceAccount == g.w.IDs[name] {
			got = append(got, c.Status)
		}
	}
	want := append(slices.Repeat([]int{http.StatusNotFound}, refused), http.StatusOK)
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: Google Cloud answered the reads of %s with %v, want %v", harness.ErrStep, name, got, want)
	}
	return nil
}

// exchanged checks that every token exchange Google's Security Token
// Service answered took a verified token of subject, that there was one,
// and that the installation's account email minted every token the
// installation's calls carried: the impersonation of email by that
// subject.
func (g *gcpIntegrationSteps) exchanged(subject, email string) error {
	if err := g.need(); err != nil {
		return err
	}
	subject = g.w.Resolve(subject)
	exchanges, impersonations := 0, 0
	for _, c := range g.fake.Calls() {
		switch {
		case c.Action == "token" && c.Status == http.StatusOK:
			if !c.Verified || c.Subject != subject {
				return fmt.Errorf("%w: an exchange took %q, verified %t", harness.ErrStep, c.Subject, c.Verified)
			}
			exchanges++
		case c.Action == "generateAccessToken" && c.ServiceAccount == email && c.Status == http.StatusOK:
			if c.Subject != subject {
				return fmt.Errorf("%w: %s was impersonated by %q", harness.ErrStep, email, c.Subject)
			}
			impersonations++
		}
	}
	if exchanges == 0 || impersonations == 0 {
		return fmt.Errorf("%w: %d exchanges and %d impersonations of %s", harness.ErrStep, exchanges, impersonations, email)
	}
	return nil
}

// nowhere checks that no access token Google Cloud issued, a stack's or
// the installation's, nor the installation's host token, is in an
// answer, a server's log, the database or any of at least n objects of
// the scenario's bucket.
func (g *gcpIntegrationSteps) nowhere(ctx context.Context, n int) error {
	if err := g.need(); err != nil {
		return err
	}
	var tokens []string
	for _, c := range g.fake.Calls() {
		if c.Token != "" {
			tokens = append(tokens, c.Token)
		}
	}
	if len(tokens) == 0 {
		return fmt.Errorf("%w: Google Cloud issued no token", harness.ErrStep)
	}
	if g.gcp.servers != nil {
		tokens = append(tokens, g.gcp.servers.AccessToken())
	}
	return g.hosts.entra.absent(ctx, n, tokens, "a Google Cloud access token")
}
