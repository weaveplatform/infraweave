package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/identityfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// The audiences a Google service account's ID tokens are asked for, one
// per cloud, which the AWS roles' and Entra applications' trust name.
const (
	stsAudience   = "sts.amazonaws.com"
	entraAudience = "api://AzureADTokenExchange"
)

// googleSteps host the scenario's servers or launchers on a fake Google
// Cloud, whose metadata server answers their service account's ID
// tokens, and make the AWS roles and the Entra application their
// identities sign in to trust those tokens as the clouds trust Google's.
type googleSteps struct {
	w     *harness.World
	sts   *stsSteps
	entra *entraSteps
	// servers is the servers' host, once they run on Google Cloud, and
	// serversSrv serves it; serverRole is their own AWS role.
	servers    *identityfake.Fake
	serversSrv *httptest.Server
	serverRole string
	// launcherRole is the launchers' own AWS role, once their Google
	// service account assumes one.
	launcherRole string
}

func (g *googleSteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if g.serversSrv != nil {
			g.serversSrv.Close()
		}
		return ctx, err
	})
	sc.Step(`^the servers run on Google Cloud as the service account "(\d+)"$`, g.serversHost)
	sc.Step(`^the servers' AWS identity is the role "(arn:aws:iam::(\d{12}):role/[^"]+)", which their service account assumes$`,
		g.serversRole)
	sc.Step(`^the installation registers an Entra application for Azure integrations, which the servers sign in to as `+
		`their service account$`, g.serversApplication)
	sc.Step(`^the installation's AWS role and Entra application trust the service account "(\d+)" for the audiences `+
		`"([^"]+)" and "([^"]+)"$`, g.trustServers)
	sc.Step(`^every AWS STS call the servers signed was signed by a session their service account opened$`, g.signedByServers)
	sc.Step(`^Entra ID signed the installation in as its service account alone$`, g.signedInAsServers)
	sc.Step(`^no AWS or Azure secret is in the servers' configuration or environment$`, g.noSecrets)
	sc.Step(`^no token of the servers' service account is in an answer, a server's log or the database$`, g.serverTokensNowhere)
	sc.Step(`^the launchers hold only the Google service account "(\d+)"$`, g.launchersHost)
	sc.Step(`^the launchers' AWS identity is the role "(arn:aws:iam::\d{12}:role/[^"]+)", which their Google service `+
		`account assumes$`, g.launchersRole)
	sc.Step(`^the launchers' AWS role trusts the service account "(\d+)" for the audience "([^"]+)"$`, g.trustLaunchers)
	sc.Step(`^each assumption that issued the run "(\w+)" credentials was signed by a session the launchers' Google `+
		`service account opened$`, g.signedByLaunchers)
}

// googleTrust is the trust policy of a role that a Google service
// account whose unique ID is sa assumes with its ID tokens for audience,
// as the deployment documents it: accounts.google.com's sub and aud,
// its azp, name the account, and oaud, the token's aud, the audience.
// ref: decision 0020 § "Hosting on Google Cloud"
func googleTrust(sa, audience string) []byte {
	b, _ := json.Marshal(map[string]any{ // a map of strings always encodes
		"Version": "2012-10-17",
		"Statement": []any{map[string]any{
			"Effect": "Allow", "Principal": map[string]any{"Federated": "accounts.google.com"},
			"Action": "sts:AssumeRoleWithWebIdentity",
			"Condition": map[string]any{"StringEquals": map[string]any{
				"accounts.google.com:sub": sa, "accounts.google.com:aud": sa, "accounts.google.com:oaud": audience,
			}},
		}},
	})
	return b
}

// serversHost serves the servers' Google Cloud host, whose metadata
// server answers ID tokens of the service account sa under the issuer
// the scenario keeps as identity.servers, and points the servers at it.
func (g *googleSteps) serversHost(sa string) error {
	if g.servers != nil {
		return fmt.Errorf("%w: the servers already run on Google Cloud", harness.ErrStep)
	}
	g.servers = identityfake.New("00000000-0000-0000-0000-000000000000", identityHeader, sa)
	g.serversSrv = g.servers.Start()
	u, err := url.Parse(g.serversSrv.URL)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	g.w.IDs["identity.servers"] = g.servers.Issuer(identityfake.Google)
	g.w.Setenv("GCE_METADATA_HOST", u.Host)
	return nil
}

// serversRole serves AWS STS with Google's tokens taken from the
// servers' host, and gives the servers cloud.aws identity gcp with role,
// in account, as their own AWS identity, which trusts no token until
// trustServers. They hold no AWS key.
func (g *googleSteps) serversRole(role, account string) error {
	if g.servers == nil {
		return fmt.Errorf("%w: the servers do not run on Google Cloud", harness.ErrStep)
	}
	g.sts.serve()
	g.sts.account = account
	g.serverRole = role
	g.sts.fake.SetGoogleIssuer(g.servers.Issuer(identityfake.Google))
	cloudSettings(g.w)["aws"] = map[string]any{"sts_endpoint": g.sts.srv.URL, "identity": "gcp", "role_arn": role}
	return nil
}

// serversApplication serves Entra ID and Graph as registered does, but
// with cloud.azure identity gcp and no secret anywhere: the operator's
// application holds no password, and trusts no token until trustServers.
func (g *googleSteps) serversApplication() error {
	if g.servers == nil {
		return fmt.Errorf("%w: the servers do not run on Google Cloud", harness.ErrStep)
	}
	e := g.entra
	e.fake = entrafake.New()
	e.fake.AddFederatedCredentials(operatorTenant, operatorClient)
	e.srv = e.fake.Start()
	ca := filepath.Join(e.w.Dir, "entra-ca.pem")
	if err := os.WriteFile(ca, e.srv.CA, 0o600); err != nil {
		return fmt.Errorf("%w: write Entra's certificate: %w", harness.ErrStep, err)
	}
	cloudSettings(e.w)["azure"] = map[string]any{
		"tenant_id": operatorTenant, "client_id": operatorClient, "identity": "gcp",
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

// trustServers makes the installation's AWS role trust the service
// account sa's tokens for awsAudience, and the operator's application a
// federated credential of the servers' issuer for sa and entraAud.
func (g *googleSteps) trustServers(sa, awsAudience, entraAud string) error {
	if g.serverRole == "" || g.entra.fake == nil {
		return fmt.Errorf("%w: the servers have no AWS role or Entra application to trust them", harness.ErrStep)
	}
	if err := g.sts.fake.TrustWebIdentity(g.serverRole, googleTrust(sa, awsAudience)); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	g.entra.fake.AddFederatedCredentials(operatorTenant, operatorClient, entrafake.FederatedCredential{
		Name: "infraweave-servers", Issuer: g.servers.Issuer(identityfake.Google), Subject: sa,
		Audiences: []string{entraAud},
	})
	return nil
}

// signedByServers checks that the servers' service account opened a
// session of their role with a verified token of its own, and that every
// call the servers signed was signed by such a session: none with a key
// of their own.
func (g *googleSteps) signedByServers() error {
	sessions := map[string]bool{}
	signed := 0
	for _, c := range g.sts.fake.Calls() {
		switch {
		case c.Action == "AssumeRoleWithWebIdentity" && c.RoleARN == g.serverRole:
			if c.AccessKeyID != "" || !c.Verified || c.Claims.String("sub") != g.servers.Subject(identityfake.Google) ||
				c.SessionName != "infraweave-server" {
				return fmt.Errorf("%w: the servers' web identity call %+v", harness.ErrStep, c)
			}
			sessions[c.Issued.AccessKeyID] = c.Issued.AccessKeyID != ""
		case c.AccessKeyID != "":
			if !sessions[c.AccessKeyID] {
				return fmt.Errorf("%w: %s of %s was signed by %q, no session of the servers' service account",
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

// signedInAsServers checks that every sign-in as the operator's
// application was a verified token of the servers' service account that
// the application's federated credential matched, and that there was
// one.
func (g *googleSteps) signedInAsServers() error {
	if err := g.entra.need(); err != nil {
		return err
	}
	n := 0
	for _, c := range g.entra.fake.Calls() {
		if c.Client != operatorClient && c.Tenant != operatorTenant || c.Grant == "" {
			continue
		}
		if c.Grant != entrafake.GrantAssertion || c.Status != http.StatusOK || !c.Verified ||
			c.Credential != "infraweave-servers" || c.Claims.String("sub") != g.servers.Subject(identityfake.Google) {
			return fmt.Errorf("%w: a sign-in as the operator's application: %+v", harness.ErrStep, c)
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("%w: the installation never signed in to Entra ID", harness.ErrStep)
	}
	return nil
}

// noSecrets checks the servers' environment and cloud settings for an
// AWS key, an Entra client secret or certificate, and a Google service
// account key file.
func (g *googleSteps) noSecrets() error {
	for _, kv := range g.w.Environment() {
		name, value, _ := strings.Cut(kv, "=")
		if value != "" && slices.Contains([]string{
			"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_WEB_IDENTITY_TOKEN_FILE",
			"AZURE_CLIENT_SECRET", "AZURE_CLIENT_CERTIFICATE_PATH", "AZURE_FEDERATED_TOKEN_FILE",
			"GOOGLE_APPLICATION_CREDENTIALS",
		}, name) {
			return fmt.Errorf("%w: the servers' environment sets %s", harness.ErrStep, name)
		}
	}
	b, err := json.Marshal(g.w.Settings["cloud"])
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	for _, word := range []string{"secret", "key", "password", "certificate"} {
		if strings.Contains(strings.ToLower(string(b)), word) {
			return fmt.Errorf("%w: the servers' cloud settings name a %s: %s", harness.ErrStep, word, b)
		}
	}
	return nil
}

// serverTokensNowhere checks that no token the servers' metadata server
// issued is in an answer, a server's log or the database.
func (g *googleSteps) serverTokensNowhere(ctx context.Context) error {
	if g.servers == nil {
		return fmt.Errorf("%w: the servers do not run on Google Cloud", harness.ErrStep)
	}
	var tokens []string
	for _, c := range g.servers.Calls() {
		if c.Token != "" {
			tokens = append(tokens, c.Token)
		}
	}
	if len(tokens) == 0 {
		return fmt.Errorf("%w: the servers' service account issued no token", harness.ErrStep)
	}
	db, err := g.w.Database(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names @postgres
	}
	dump, err := db.Dump(ctx)
	if err != nil {
		return fmt.Errorf("dump the scenario's database: %w", err)
	}
	for _, tok := range tokens {
		for i, r := range g.w.Sent {
			if strings.Contains(string(r.Body), tok) {
				return fmt.Errorf("%w: answer %d holds a token", harness.ErrStep, i+1)
			}
		}
		for i, srv := range g.w.Servers {
			if strings.Contains(string(srv.Stdout()), tok) {
				return fmt.Errorf("%w: server %d logged a token", harness.ErrStep, i+1)
			}
		}
		if strings.Contains(dump, tok) {
			return fmt.Errorf("%w: the database holds a token", harness.ErrStep)
		}
	}
	return nil
}

// launchersHost gives the launchers a Google Cloud host whose metadata
// server answers ID tokens of the service account sa, as
// workerIdentity does, and no managed identity endpoint, so the service
// account is the only identity they hold.
func (g *googleSteps) launchersHost(sa string) error {
	if err := g.entra.workerIdentity("00000000-0000-0000-0000-000000000000", sa); err != nil {
		return err
	}
	g.w.SetLauncherEnv("IDENTITY_ENDPOINT", "")
	g.w.SetLauncherEnv("IDENTITY_HEADER", "")
	return nil
}

// launchersRole makes AWS STS take the launchers' host's Google tokens,
// gives the launchers launcher.cloud.aws identity gcp with role as their
// own AWS identity, which trusts their service account's tokens for
// sts.amazonaws.com, and takes role as the launchers' identity that
// "trusts the launchers' identity" names.
func (g *googleSteps) launchersRole(role string) error {
	if g.sts.fake == nil || g.entra.identity == nil {
		return fmt.Errorf("%w: no AWS STS, or the launchers hold no Google service account", harness.ErrStep)
	}
	g.sts.fake.SetGoogleIssuer(g.entra.identity.Issuer(identityfake.Google))
	g.launcherRole, g.sts.launcher = role, role
	g.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_AWS_IDENTITY", "gcp")
	g.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_AWS_ROLE_ARN", role)
	return g.trustLaunchers(g.entra.identity.Subject(identityfake.Google), stsAudience)
}

// trustLaunchers makes the launchers' role trust the service account
// sa's tokens for audience, in place of what it trusted.
func (g *googleSteps) trustLaunchers(sa, audience string) error {
	if g.launcherRole == "" {
		return fmt.Errorf("%w: the launchers' Google service account assumes no AWS role", harness.ErrStep)
	}
	if err := g.sts.fake.TrustWebIdentity(g.launcherRole, googleTrust(sa, audience)); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return nil
}

// signedByLaunchers checks that every call that issued the run kept as
// run credentials was an AssumeRole signed by a session of the
// launchers' role that their service account opened with a verified
// token for sts.amazonaws.com.
func (g *googleSteps) signedByLaunchers(run string) error {
	sessions := map[string]bool{}
	for _, c := range g.sts.fake.Calls() {
		if c.Action == "AssumeRoleWithWebIdentity" && c.RoleARN == g.launcherRole && c.Verified &&
			c.Claims.String("sub") == g.entra.identity.Subject(identityfake.Google) &&
			slices.Equal(c.Claims.Audiences(), []string{stsAudience}) && c.Issued.AccessKeyID != "" {
			sessions[c.Issued.AccessKeyID] = true
		}
	}
	calls, err := g.sts.issued(run)
	if err != nil {
		return err
	}
	if len(calls) == 0 {
		return fmt.Errorf("%w: AWS STS issued the run %s no credentials", harness.ErrStep, run)
	}
	for _, c := range calls {
		if c.Action != "AssumeRole" || !sessions[c.AccessKeyID] {
			return fmt.Errorf("%w: %s of %s was signed by %q, no session of the launchers' service account",
				harness.ErrStep, c.Action, c.RoleARN, c.AccessKeyID)
		}
	}
	return nil
}
