package cloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// registerRuns registers the steps of the runs of Azure integrations:
// Entra ID served to the run containers too, a customer's consent, and
// checks of the passwords and federated credentials Graph holds, of the
// tokens Entra issued and of where a client secret is not.
func (e *entraSteps) registerRuns(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^Entra ID serves the run containers too, verifying federation tokens against the issuer through ([AB])$`,
		e.serveRuns)
	sc.Step(`^the tenant "([^"]+)" consents to the application of the Azure integration "(\w+)"$`, e.consent)
	harness.ProcessOnly(sc, `^the application of the Azure integration "(\w+)" holds (\d+) passwords? and (\d+) federated credentials?$`,
		e.credentials)
	sc.Step(`^the application of the Azure integration "(\w+)" trusts the subjects:$`, e.subjects)
	sc.Step(`^the digest of the Azure integration "(\w+)"'s client secret is kept as "(\w+)"$`, e.digest)
	sc.Step(`^Entra ID issued the application of the Azure integration "(\w+)" a token for its client secret in the tenant "([^"]+)"$`,
		e.issuedSecret)
	sc.Step(`^Entra ID issued the run "(\w+)" tokens for its verified federation tokens through the application of the Azure integration "(\w+)"$`,
		e.issuedFederated)
	harness.ProcessOnly(sc, `^no client secret of an Azure integration is in an answer, a server's log, the database or any of at least (\d+) objects of the scenario's bucket$`,
		e.nowhere)
}

// serveRuns serves the scenario's Entra ID over plain HTTP on the host's
// loopback too, where the run containers reach it, keeping its URL as
// entra.url, and has it discover the federation issuer through replica,
// as issuerClient says. The servers keep reaching it over TLS.
func (e *entraSteps) serveRuns(replica string) error {
	if err := e.need(); err != nil {
		return err
	}
	e.replica = replica
	e.fake.SetIssuerClient(e.issuerClient())
	srv := httptest.NewServer(e.fake)
	e.plain = srv
	u, err := url.Parse(srv.URL)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	e.w.IDs["entra.url"] = srv.URL
	e.w.HostPorts = append(e.w.HostPorts, u.Port())
	return nil
}

// app is the application Graph holds for the integration the scenario
// names name.
func (e *entraSteps) app(name string) (entrafake.Application, error) {
	if err := e.need(); err != nil {
		return entrafake.Application{}, err
	}
	id := e.w.Resolve("{" + name + "}")
	for _, a := range e.fake.Applications() {
		if strings.HasSuffix(a.DisplayName, "-"+id) {
			return a, nil
		}
	}
	return entrafake.Application{}, fmt.Errorf("%w: Graph holds no application of the integration %s", harness.ErrStep, name)
}

// consent records tenant's admin consent to the integration's application.
func (e *entraSteps) consent(tenant, name string) error {
	a, err := e.app(name)
	if err != nil {
		return err
	}
	e.fake.Consent(tenant, a.AppID)
	return nil
}

// credentials checks how many passwords and federated credentials the
// integration's application holds.
func (e *entraSteps) credentials(name string, passwords, federated int) error {
	a, err := e.app(name)
	if err != nil {
		return err
	}
	pw, fc := e.fake.Passwords(a.ID), e.fake.CredentialsOf(a.ID)
	if len(pw) != passwords || len(fc) != federated {
		return fmt.Errorf("%w: the application holds %d passwords and %d federated credentials, want %d and %d: %+v",
			harness.ErrStep, len(pw), len(fc), passwords, federated, fc)
	}
	return nil
}

// subjects checks that the integration's federated credentials trust the
// table's subjects alone, in any order, after the scenario's names
// resolve, each with the issuer and audience of every federation token
// of the account.
func (e *entraSteps) subjects(name string, table *godog.Table) error {
	a, err := e.app(name)
	if err != nil {
		return err
	}
	var want, got []string
	for _, row := range table.Rows {
		want = append(want, e.w.Resolve(row.Cells[0].Value))
	}
	for _, c := range e.fake.CredentialsOf(a.ID) {
		if c.Issuer != "http://infraweave.test" || !slices.Equal(c.Audiences, []string{"infraweave.test/acme"}) ||
			!strings.HasPrefix(c.Name, "infraweave-") {
			return fmt.Errorf("%w: credential %+v", harness.ErrStep, c)
		}
		got = append(got, c.Subject)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: the application trusts %q, want %q", harness.ErrStep, got, want)
	}
	return nil
}

// current is the value of the integration's newest password.
func (e *entraSteps) current(name string) (entrafake.Application, string, error) {
	a, err := e.app(name)
	if err != nil {
		return a, "", err
	}
	pw := e.fake.Passwords(a.ID)
	if len(pw) == 0 {
		return a, "", fmt.Errorf("%w: the application of %s holds no password", harness.ErrStep, name)
	}
	return a, e.fake.Secret(pw[len(pw)-1].KeyID), nil
}

// digest keeps as name the line a hook prints of the integration's client
// secret: "azure:" and its SHA-256, so a log step finds it without the
// scenario naming the secret.
func (e *entraSteps) digest(name, kept string) error {
	_, secret, err := e.current(name)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(secret))
	e.w.IDs[kept] = "azure: " + hex.EncodeToString(sum[:])
	return nil
}

// issuedSecret checks that Entra issued the integration's application a
// token in tenant for one of its passwords.
func (e *entraSteps) issuedSecret(name, tenant string) error {
	a, err := e.app(name)
	if err != nil {
		return err
	}
	for _, c := range e.fake.Calls() {
		if c.Grant == entrafake.GrantSecret && c.Client == a.AppID && c.Tenant == tenant &&
			c.Status == http.StatusOK && c.Credential != "" {
			return nil
		}
	}
	return fmt.Errorf("%w: Entra issued the application %s no token for a password in %s", harness.ErrStep, a.AppID, tenant)
}

// issuedFederated checks that every token the run kept as run presented
// as the integration's application was verified and matched one of its
// federated credentials, and that there was at least one.
func (e *entraSteps) issuedFederated(run, name string) error {
	a, err := e.app(name)
	if err != nil {
		return err
	}
	id, ok := e.w.IDs[run]
	if !ok {
		return fmt.Errorf("%w: no run %q", harness.ErrStep, run)
	}
	n := 0
	for _, c := range e.fake.Calls() {
		if c.Grant != entrafake.GrantAssertion || c.Claims.String("runId") != id {
			continue
		}
		if c.Status != http.StatusOK || !c.Verified || !strings.HasPrefix(c.Credential, "infraweave-") {
			return fmt.Errorf("%w: Entra answered a token of %s: %+v", harness.ErrStep, run, c)
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("%w: Entra received no token of %s for %s", harness.ErrStep, run, a.AppID)
	}
	return nil
}

// nowhere checks that no password value Graph holds, of any application,
// is in any of at least n objects of the scenario's bucket, which keeps
// the runs' logs, artifacts and saved workspaces, in any answer of the
// scenario, in a server's log or in a dump of the scenario's database.
func (e *entraSteps) nowhere(ctx context.Context, n int) error {
	if err := e.need(); err != nil {
		return err
	}
	var secrets []string
	for _, a := range e.fake.Applications() {
		for _, p := range e.fake.Passwords(a.ID) {
			secrets = append(secrets, e.fake.Secret(p.KeyID))
		}
	}
	if len(secrets) == 0 {
		return fmt.Errorf("%w: Graph holds no password", harness.ErrStep)
	}
	return e.absent(ctx, n, secrets, "a client secret")
}

// absent checks that no value of values, each what the failure names, is
// in any of at least n objects of the scenario's bucket, in any answer of
// the scenario, in a server's log or in a dump of its database.
func (e *entraSteps) absent(ctx context.Context, n int, values []string, what string) error {
	store, err := e.w.Suite.Deps.ObjectStore(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names @objectstore
	}
	db, err := e.w.Database(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names @postgres
	}
	dump, err := db.Dump(ctx)
	if err != nil {
		return fmt.Errorf("dump the scenario's database: %w", err)
	}
	for _, v := range values {
		keys, read, err := store.Containing(ctx, e.w.Bucket, []byte(v))
		switch {
		case err != nil:
			return err //nolint:wrapcheck // names the bucket
		case len(keys) > 0:
			return fmt.Errorf("%w: the objects %q hold %s", harness.ErrStep, keys, what)
		case read < n:
			return fmt.Errorf("%w: the bucket holds %d objects, want at least %d", harness.ErrStep, read, n)
		}
		for i, r := range e.w.Sent {
			if strings.Contains(string(r.Body), v) {
				return fmt.Errorf("%w: answer %d holds %s", harness.ErrStep, i+1, what)
			}
		}
		for i, srv := range e.w.Servers {
			if strings.Contains(string(srv.Stdout()), v) {
				return fmt.Errorf("%w: server %d logged %s", harness.ErrStep, i+1, what)
			}
		}
		if strings.Contains(dump, v) {
			return fmt.Errorf("%w: the database holds %s", harness.ErrStep, what)
		}
	}
	return nil
}
