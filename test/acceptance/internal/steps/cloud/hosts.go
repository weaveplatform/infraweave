package cloud

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// The access key IDs of the host sessions the servers and the launchers
// hold on AWS, which the fake hands out at its container credentials
// endpoint.
const (
	serverSession   = "ASIASERVERHOSTSESSION"
	launcherSession = "ASIALAUNCHERHOSTSESSN"
)

// hostSteps host the scenario's servers or launchers on Azure, with only
// a managed identity, or on AWS, with only a role's session, and make the
// other cloud's AWS roles and Entra applications trust them as each
// cloud documents.
type hostSteps struct {
	w     *harness.World
	sts   *stsSteps
	entra *entraSteps
	// servers is the servers' Azure host, once they run on Azure, and
	// serversSrv serves it; serverRole is their own AWS role and
	// provider the IAM OIDC provider of their host's issuer.
	servers    *identityfake.Fake
	serversSrv *httptest.Server
	serverRole string
	provider   string
	// launcherRole is the launchers' own AWS role, once their managed
	// identity assumes one, and launcherProvider its OIDC provider.
	launcherRole     string
	launcherProvider string
	// awsRole is the role whose session the servers or launchers hold on
	// AWS, and awsIssuer its account's outbound issuer.
	awsRole   string
	awsIssuer string
}

func (h *hostSteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if h.serversSrv != nil {
			h.serversSrv.Close()
		}
		return ctx, nil
	})
	harness.ProcessOnly(sc, `^the servers run on Azure as the managed identity "([^"]+)"$`, h.serversAzure)
	harness.ProcessOnly(sc, `^the servers' AWS identity is the role "(arn:aws:iam::(\d{12}):role/[^"]+)", which their managed identity `+
		`assumes for the Entra application "([^"]+)"$`, h.serversRole)
	sc.Step(`^the installation's AWS role trusts the managed identity "([^"]+)" for the Entra application "([^"]+)"$`,
		h.trustServers)
	sc.Step(`^every AWS STS call the servers signed was signed by a session their managed identity opened$`,
		h.signedByServers)
	harness.ProcessOnly(sc, `^no token of the servers' managed identity is in an answer, a server's log or the database$`,
		h.managedTokensNowhere)
	harness.ProcessOnly(sc, `^the servers run on AWS as a session of the role "(arn:aws:iam::(\d{12}):role/[^"]+)", whose account's `+
		`outbound identity federation is on$`, h.serversAWS)
	harness.ProcessOnly(sc, `^the installation registers an Entra application for Azure integrations, which the servers sign in to `+
		`(with their AWS role's web identity tokens|with assertions of their own federation issuer|`+
		`with their managed identity's tokens)$`, h.application)
	sc.Step(`^the installation's Entra application trusts the subject "([^"]+)" of the issuer "([^"]+)" for the `+
		`audience "([^"]+)"$`, h.trustApplication)
	sc.Step(`^Entra ID signed the installation in as the subject "([^"]+)" alone$`, h.signedInAs)
	harness.ProcessOnly(sc, `^no web identity token AWS STS issued is in an answer, a server's log or the database$`, h.webTokensNowhere)
	harness.ProcessOnly(sc, `^the launchers hold only the Azure managed identity "([^"]+)"$`, h.launchersAzure)
	harness.ProcessOnly(sc, `^the launchers' AWS identity is the role "(arn:aws:iam::(\d{12}):role/[^"]+)", which their managed `+
		`identity assumes for the Entra application "([^"]+)"$`, h.launchersRole)
	sc.Step(`^the launchers' AWS role trusts the managed identity "([^"]+)" for the Entra application "([^"]+)"$`,
		h.trustLaunchers)
	sc.Step(`^each assumption that issued the run "(\w+)" credentials was signed by a session the launchers' managed `+
		`identity opened$`, h.signedByLaunchers)
	harness.ProcessOnly(sc, `^the launchers run on AWS as a session of the role "(arn:aws:iam::(\d{12}):role/[^"]+)", whose account's `+
		`outbound identity federation is on$`, h.launchersAWS)
	sc.Step(`^Entra ID issued the application of the Azure integration "(\w+)" tokens for the launchers' AWS role$`,
		h.issuedForRole)
	harness.ProcessOnly(sc, `^no web identity token AWS STS issued is in an answer, a server's log, the database or any of at least `+
		`(\d+) objects of the scenario's bucket$`, h.webTokensAbsent)
}

// entraTrust is the trust policy of a role that a managed identity whose
// object ID is oid assumes with its tokens for the Entra application
// app, as the deployment documents it: the IAM OIDC provider of the
// tenant's v2.0 issuer, whose host and path prefix its condition keys,
// with sub the object ID, aud the identity's own client ID, the token's
// azp, and oaud the application's client ID.
// ref: decision 0020 § "Hosting across AWS and Azure"
func entraTrust(provider, issuer, oid, app string) []byte {
	host := strings.TrimPrefix(strings.TrimPrefix(issuer, "https://"), "http://")
	return []byte(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
		`"Principal":{"Federated":"` + provider + `"},"Action":"sts:AssumeRoleWithWebIdentity",` +
		`"Condition":{"StringEquals":{"` + host + `:sub":"` + oid + `","` + host + `:aud":"` + identityfake.AzureClientID + `","` + host + `:oaud":"` + app + `"}}}]}`)
}

// serversAzure serves the servers' Azure host, an App Service managed
// identity endpoint answering tokens of the object ID oid under the
// issuer the scenario keeps as identity.servers, and points the servers
// at it with no other Azure credential in their environment.
func (h *hostSteps) serversAzure(oid string) error {
	if h.servers != nil {
		return fmt.Errorf("%w: the servers already run on Azure", harness.ErrStep)
	}
	h.servers = identityfake.New(oid, identityHeader, "1")
	h.serversSrv = h.servers.Start()
	h.w.IDs["identity.servers"] = h.servers.Issuer(identityfake.Azure)
	for k, v := range map[string]string{
		"IDENTITY_ENDPOINT": h.serversSrv.URL + "/azure/msi/token", "IDENTITY_HEADER": identityHeader,
		"AZURE_TOKEN_CREDENTIALS": "", "AZURE_TENANT_ID": "", "AZURE_CLIENT_ID": "", "AZURE_CLIENT_SECRET": "",
		"AZURE_FEDERATED_TOKEN_FILE": "", "MSI_ENDPOINT": "", "IMDS_ENDPOINT": "",
	} {
		h.w.Setenv(k, v)
	}
	return nil
}

// serversRole serves AWS STS with an IAM OIDC provider of the servers'
// host's issuer in account, listing their identity, and gives the servers
// cloud.aws identity azure with role as their own AWS identity and app
// as their tokens' audience. The role trusts no token until
// trustServers, and the servers hold no AWS key.
func (h *hostSteps) serversRole(role, account, app string) error {
	if h.servers == nil {
		return fmt.Errorf("%w: the servers do not run on Azure", harness.ErrStep)
	}
	h.sts.serve()
	h.sts.account = account
	h.serverRole = role
	h.provider = h.sts.fake.AddOIDCProvider(account, awsfake.OIDCProvider{
		URL: h.servers.Issuer(identityfake.Azure), ClientIDs: []string{identityfake.AzureClientID},
	})
	cloudSettings(h.w)["aws"] = map[string]any{
		"sts_endpoint": h.sts.srv.URL, "identity": "azure", "role_arn": role, "audience": app,
	}
	return nil
}

// trustServers makes the servers' role trust the managed identity oid's
// tokens for app, in place of what it trusted.
func (h *hostSteps) trustServers(oid, app string) error {
	if h.serverRole == "" {
		return fmt.Errorf("%w: the servers' managed identity assumes no AWS role", harness.ErrStep)
	}
	trust := entraTrust(h.provider, h.servers.Issuer(identityfake.Azure), oid, app)
	if err := h.sts.fake.TrustWebIdentity(h.serverRole, trust); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return nil
}

// signedByServers checks that every AWS STS call the servers signed was
// signed by a session of their role their managed identity opened.
func (h *hostSteps) signedByServers() error {
	if h.servers == nil {
		return fmt.Errorf("%w: the servers do not run on Azure", harness.ErrStep)
	}
	return signedBySessions(h.sts.fake, h.serverRole, h.servers.Subject(identityfake.Azure))
}

// managedTokensNowhere checks that no token the servers' managed
// identity issued is in an answer, a server's log or the database.
func (h *hostSteps) managedTokensNowhere(ctx context.Context) error {
	if h.servers == nil {
		return fmt.Errorf("%w: the servers do not run on Azure", harness.ErrStep)
	}
	return serverTokensNowhere(ctx, h.w, hostTokens(h.servers), "the servers' managed identity")
}

// serversAWS serves AWS STS and gives the servers a session of role in
// account as their host does, through the container credentials
// endpoint, with the account's outbound identity federation on, whose
// issuer the scenario keeps as aws.issuer. They hold no access key.
func (h *hostSteps) serversAWS(role, account string) error {
	h.sts.serve()
	h.sts.account = account
	h.awsRole = role
	uri := h.sts.fake.AddSession(h.sts.srv.URL, serverSession, role, "infraweave-host")
	h.w.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", uri)
	h.awsIssuer = h.sts.fake.EnableOutboundFederation(account, h.sts.srv.URL)
	h.w.IDs["aws.issuer"] = h.awsIssuer
	return nil
}

// application serves Entra ID and Graph as registered does, but with
// cloud.azure identity aws, platform or azure and no secret anywhere: the
// operator's application holds no password, and trusts no token until
// trustApplication. Entra ID discovers the AWS account's issuer and the
// servers' Azure host's directly, and the servers' own through A.
func (h *hostSteps) application(how string) error {
	identity := "aws"
	switch {
	case strings.Contains(how, "federation issuer"):
		identity = "platform"
	case strings.Contains(how, "managed identity"):
		identity = "azure"
		if h.servers == nil {
			return fmt.Errorf("%w: the servers do not run on Azure", harness.ErrStep)
		}
	case h.awsIssuer == "":
		return fmt.Errorf("%w: the servers do not run on AWS", harness.ErrStep)
	}
	e := h.entra
	if err := e.operatorApplication(identity); err != nil {
		return err
	}
	switch identity {
	case "platform":
		e.replica = "A"
	case "azure":
		e.direct = append(e.direct, h.serversSrv.URL)
	default:
		e.direct = append(e.direct, h.sts.srv.URL)
	}
	e.fake.SetIssuerClient(e.issuerClient())
	return nil
}

// trustApplication adds a federated identity credential to the
// operator's application for subject, of issuer, for audience, each
// after the scenario's names resolve.
func (h *hostSteps) trustApplication(subject, issuer, audience string) error {
	if err := h.entra.need(); err != nil {
		return err
	}
	h.entra.fake.AddFederatedCredentials(operatorTenant, operatorClient, entrafake.FederatedCredential{
		Name: "infraweave-servers", Issuer: h.w.Resolve(issuer), Subject: h.w.Resolve(subject),
		Audiences: []string{h.w.Resolve(audience)},
	})
	return nil
}

// signedInAs checks that every sign-in as the operator's application
// was a verified assertion of subject that its federated credential
// matched, and that there was one.
func (h *hostSteps) signedInAs(subject string) error {
	return h.entra.signedInAs(h.w.Resolve(subject))
}

// webTokensNowhere checks that no web identity token AWS STS issued is
// in an answer, a server's log or the database.
func (h *hostSteps) webTokensNowhere(ctx context.Context) error {
	tokens, err := h.webTokens()
	if err != nil {
		return err
	}
	return serverTokensNowhere(ctx, h.w, tokens, "AWS STS's web identity tokens")
}

// webTokensAbsent checks that no web identity token AWS STS issued is in
// an answer, a server's log, the database or any of at least n objects
// of the scenario's bucket.
func (h *hostSteps) webTokensAbsent(ctx context.Context, n int) error {
	tokens, err := h.webTokens()
	if err != nil {
		return err
	}
	return h.entra.absent(ctx, n, tokens, "a web identity token")
}

// webTokens are the web identity tokens AWS STS issued, at least one.
func (h *hostSteps) webTokens() ([]string, error) {
	if h.sts.fake == nil {
		return nil, fmt.Errorf("%w: no AWS STS in this scenario", harness.ErrStep)
	}
	var tokens []string
	for _, c := range h.sts.fake.Calls() {
		if c.Issued.WebIdentityToken != "" {
			tokens = append(tokens, c.Issued.WebIdentityToken)
		}
	}
	if len(tokens) == 0 {
		return nil, fmt.Errorf("%w: AWS STS issued no web identity token", harness.ErrStep)
	}
	return tokens, nil
}

// launchersAzure gives the launchers an Azure host whose managed identity
// endpoint answers tokens of the object ID oid, as workerIdentity does,
// and no metadata server, so the managed identity is the only identity
// they hold.
func (h *hostSteps) launchersAzure(oid string) error {
	if err := h.entra.workerIdentity(oid, "1"); err != nil {
		return err
	}
	h.w.SetLauncherEnv("GCE_METADATA_HOST", "")
	return nil
}

// launchersRole adds an IAM OIDC provider of the launchers' host's issuer
// in account, listing their identity, gives the launchers launcher.cloud.aws
// identity azure with role as their own AWS identity and app as their
// tokens' audience, makes role trust their managed identity's tokens for
// app, and takes role as the launchers' identity that "trusts the
// launchers' identity" names.
func (h *hostSteps) launchersRole(role, account, app string) error {
	if h.sts.fake == nil || h.entra.identity == nil {
		return fmt.Errorf("%w: no AWS STS, or the launchers hold no managed identity", harness.ErrStep)
	}
	h.launcherProvider = h.sts.fake.AddOIDCProvider(account, awsfake.OIDCProvider{
		URL: h.entra.identity.Issuer(identityfake.Azure), ClientIDs: []string{identityfake.AzureClientID},
	})
	h.launcherRole, h.sts.launcher = role, role
	h.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_AWS_IDENTITY", "azure")
	h.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_AWS_ROLE_ARN", role)
	h.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_AWS_AUDIENCE", app)
	return h.trustLaunchers(h.entra.identity.Subject(identityfake.Azure), app)
}

// trustLaunchers makes the launchers' role trust the managed identity
// oid's tokens for app, in place of what it trusted.
func (h *hostSteps) trustLaunchers(oid, app string) error {
	if h.launcherRole == "" {
		return fmt.Errorf("%w: the launchers' managed identity assumes no AWS role", harness.ErrStep)
	}
	trust := entraTrust(h.launcherProvider, h.entra.identity.Issuer(identityfake.Azure), oid, app)
	if err := h.sts.fake.TrustWebIdentity(h.launcherRole, trust); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return nil
}

// signedByLaunchers checks that every call that issued the run kept as
// run credentials was an AssumeRole signed by a session of the
// launchers' role their managed identity opened.
func (h *hostSteps) signedByLaunchers(run string) error {
	if h.entra.identity == nil {
		return fmt.Errorf("%w: the launchers hold no managed identity", harness.ErrStep)
	}
	return h.sts.signedByLauncherSessions(run, h.launcherRole, h.entra.identity.Subject(identityfake.Azure))
}

// launchersAWS gives the launchers and worker controllers the scenario
// starts from now on a session of role in account as their host does,
// through the container credentials endpoint, with no access key, and
// turns on the account's outbound identity federation, whose issuer the
// scenario keeps as identity.aws. The launchers reach Entra ID over TLS,
// trusting its certificate, with no Azure credential of their own, and
// Entra ID discovers the account's issuer directly.
func (h *hostSteps) launchersAWS(role, account string) error {
	e := h.entra
	if err := e.need(); err != nil {
		return err
	}
	if h.sts.fake == nil {
		return fmt.Errorf("%w: no AWS STS in this scenario", harness.ErrStep)
	}
	h.awsRole = role
	h.awsIssuer = h.sts.fake.EnableOutboundFederation(account, h.sts.srv.URL)
	h.w.IDs["identity.aws"] = h.awsIssuer
	uri := h.sts.fake.AddSession(h.sts.srv.URL, launcherSession, role, "i-0123456789abcdef0")
	e.w.Fakes = append(e.w.Fakes, entraCA{ca: e.srv.CA})
	for k, v := range map[string]string{
		"AWS_CONTAINER_CREDENTIALS_FULL_URI": uri, "AWS_ACCESS_KEY_ID": "", "AWS_SECRET_ACCESS_KEY": "",
		"AZURE_AUTHORITY_HOST": e.srv.URL, "AZURE_TOKEN_CREDENTIALS": "", "AZURE_TENANT_ID": "", "AZURE_CLIENT_ID": "",
		"AZURE_CLIENT_SECRET": "", "AZURE_FEDERATED_TOKEN_FILE": "", "IDENTITY_ENDPOINT": "", "IDENTITY_HEADER": "",
	} {
		h.w.SetLauncherEnv(k, v)
	}
	e.direct = append(e.direct, h.sts.srv.URL)
	e.fake.SetIssuerClient(e.issuerClient())
	return nil
}

// issuedForRole checks that Entra issued a token for each client
// assertion it received as the integration's application, each a
// verified token a federated credential matched, and that at least one
// was a web identity token of the launchers' AWS role.
func (h *hostSteps) issuedForRole(name string) error {
	a, err := h.entra.app(name)
	if err != nil {
		return err
	}
	n := 0
	for _, c := range h.entra.fake.Calls() {
		if c.Grant != entrafake.GrantAssertion || c.Client != a.AppID {
			continue
		}
		if c.Status != http.StatusOK || !c.Verified || !strings.HasPrefix(c.Credential, "infraweave-") {
			return fmt.Errorf("%w: Entra answered an assertion of %s: %+v", harness.ErrStep, a.AppID, c)
		}
		if c.Claims.String("iss") == h.awsIssuer && c.Claims.String("sub") == h.awsRole {
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("%w: Entra received no assertion of the AWS role as %s", harness.ErrStep, a.AppID)
	}
	return nil
}

// operatorApplication serves Entra ID and Graph as registered does, but
// with cloud.azure identity set to identity and no secret anywhere: the
// operator's application holds no password, and trusts no token until a
// step adds a federated credential.
func (e *entraSteps) operatorApplication(identity string) error {
	e.fake = entrafake.New()
	e.fake.AddFederatedCredentials(operatorTenant, operatorClient)
	e.srv = e.fake.Start()
	ca := filepath.Join(e.w.Dir, "entra-ca.pem")
	if err := os.WriteFile(ca, e.srv.CA, 0o600); err != nil {
		return fmt.Errorf("%w: write Entra's certificate: %w", harness.ErrStep, err)
	}
	cloudSettings(e.w)["azure"] = map[string]any{
		"tenant_id": operatorTenant, "client_id": operatorClient, "identity": identity,
		"authority_host": e.srv.URL + "/", "graph_endpoint": e.srv.URL, "ca_file": ca,
	}
	for _, k := range []string{
		"AZURE_TOKEN_CREDENTIALS", "AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET",
		"AZURE_FEDERATED_TOKEN_FILE", "AZURE_CLIENT_CERTIFICATE_PATH", "AZURE_USERNAME", "AZURE_PASSWORD",
	} {
		e.w.Setenv(k, "")
	}
	return nil
}

// signedInAs checks that every sign-in as the operator's application was
// a verified assertion of subject that the infraweave-servers federated
// credential matched, and that there was one.
func (e *entraSteps) signedInAs(subject string) error {
	if err := e.need(); err != nil {
		return err
	}
	n := 0
	for _, c := range e.fake.Calls() {
		if c.Client != operatorClient && c.Tenant != operatorTenant || c.Grant == "" {
			continue
		}
		if c.Grant != entrafake.GrantAssertion || c.Status != http.StatusOK || !c.Verified ||
			c.Credential != "infraweave-servers" || c.Claims.String("sub") != subject {
			return fmt.Errorf("%w: a sign-in as the operator's application: %+v", harness.ErrStep, c)
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("%w: the installation never signed in to Entra ID", harness.ErrStep)
	}
	return nil
}

// signedBySessions checks that sub opened a session of role with a
// verified token of its own, and that every call signed with a key was
// signed by such a session: none with a key of the signer's own.
func signedBySessions(fake *awsfake.Fake, role, sub string) error {
	sessions := map[string]bool{}
	signed := 0
	for _, c := range fake.Calls() {
		switch {
		case c.Action == "AssumeRoleWithWebIdentity" && c.RoleARN == role:
			if c.AccessKeyID != "" || !c.Verified || c.Claims.String("sub") != sub || c.SessionName != "infraweave-server" {
				return fmt.Errorf("%w: the servers' web identity call %+v", harness.ErrStep, c)
			}
			sessions[c.Issued.AccessKeyID] = c.Issued.AccessKeyID != ""
		case c.AccessKeyID != "":
			if !sessions[c.AccessKeyID] {
				return fmt.Errorf("%w: %s of %s was signed by %q, no session of the servers' host identity",
					harness.ErrStep, c.Action, c.RoleARN, c.AccessKeyID)
			}
			signed++
		}
	}
	if signed == 0 {
		return fmt.Errorf("%w: the servers signed no AWS STS call", harness.ErrStep)
	}
	return nil
}

// signedByLauncherSessions checks that every call that issued the run
// kept as run credentials was an AssumeRole signed by a session of role
// that sub opened with a verified token.
func (s *stsSteps) signedByLauncherSessions(run, role, sub string, audiences ...string) error {
	sessions := map[string]bool{}
	for _, c := range s.fake.Calls() {
		if c.Action == "AssumeRoleWithWebIdentity" && c.RoleARN == role && c.Verified &&
			c.Claims.String("sub") == sub && c.Issued.AccessKeyID != "" &&
			(len(audiences) == 0 || slices.Equal(c.Claims.Audiences(), audiences)) {
			sessions[c.Issued.AccessKeyID] = true
		}
	}
	calls, err := s.issued(run)
	if err != nil {
		return err
	}
	if len(calls) == 0 {
		return fmt.Errorf("%w: AWS STS issued the run %s no credentials", harness.ErrStep, run)
	}
	for _, c := range calls {
		if c.Action != "AssumeRole" || !sessions[c.AccessKeyID] {
			return fmt.Errorf("%w: %s of %s was signed by %q, no session of the launchers' host identity",
				harness.ErrStep, c.Action, c.RoleARN, c.AccessKeyID)
		}
	}
	return nil
}

// hostTokens are the tokens a host's identity issued, the ones a step
// checks reached no answer, log or row.
func hostTokens(host *identityfake.Fake) []string {
	var tokens []string
	for _, c := range host.Calls() {
		if c.Token != "" {
			tokens = append(tokens, c.Token)
		}
	}
	return tokens
}

// serverTokensNowhere checks that tokens, at least one, of the identity
// who names, are in no answer, server log or the database.
func serverTokensNowhere(ctx context.Context, w *harness.World, tokens []string, who string) error {
	if len(tokens) == 0 {
		return fmt.Errorf("%w: %s issued no token", harness.ErrStep, who)
	}
	db, err := w.Database(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names @postgres
	}
	dump, err := db.Dump(ctx)
	if err != nil {
		return fmt.Errorf("dump the scenario's database: %w", err)
	}
	for _, tok := range tokens {
		for i, r := range w.Sent {
			if strings.Contains(string(r.Body), tok) {
				return fmt.Errorf("%w: answer %d holds a token of %s", harness.ErrStep, i+1, who)
			}
		}
		for i, srv := range w.Servers {
			if strings.Contains(string(srv.Stdout()), tok) {
				return fmt.Errorf("%w: server %d logged a token of %s", harness.ErrStep, i+1, who)
			}
		}
		if strings.Contains(dump, tok) {
			return fmt.Errorf("%w: the database holds a token of %s", harness.ErrStep, who)
		}
	}
	return nil
}
