package cloud

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The identities the servers and the launchers hold on the process
// target: the servers' AWS account, whose key they hold, their
// Google Cloud service account, whose metadata server they reach, and the project they
// create stacks' service accounts in; and the AWS roles the launchers of
// an azure and a gcp pool assume with their host identity, the audience
// of the managed identity's tokens for AWS, and the scope a stack's
// Google Cloud integration asks for.
const (
	serverAccount          = "111111111111"
	serverServiceAccount   = "998877665544332211000"
	installationProject    = "infraweave-federation"
	launcherAzureRole      = "arn:aws:iam::" + launcherAccount + ":role/workers-azure"
	launcherGCPRole        = "arn:aws:iam::" + launcherAccount + ":role/workers-gcp"
	launcherAWSAudience    = "api://infraweave-launchers"
	gcpReadOnlyScope       = "https://www.googleapis.com/auth/devstorage.read_only"
	gcpEmailScope          = "https://www.googleapis.com/auth/userinfo.email"
	integrationPathPrefix  = "/api/v1/"
	preparationStateFailed = "FAILED"
)

func (r *relyingPartySteps) registerIntegrations(sc *godog.ScenarioContext) {
	sc.Step(`^the servers and the launchers hold this deployment's cloud identities$`, r.identities)
	sc.Step(`^a stack "([^"]+)" on the pool "(\w+)" with an AWS integration whose role the (server|worker) assumes as the `+
		`relying party "([^"]+)"$`, r.awsIntegration)
	sc.Step(`^a stack "([^"]+)" on the pool "(\w+)" with an Azure integration "(\w+)" whose application the `+
		`(server holds the secret of|worker signs in as), reading the relying party "([^"]+)"$`, r.azureIntegration)
	sc.Step(`^the application of the Azure integration "(\w+)" may read the relying party "([^"]+)"$`, r.azureGrant)
	sc.Step(`^a stack "([^"]+)" on the pool "(\w+)" with a Google Cloud integration whose token the server mints, `+
		`reading the relying party "([^"]+)"$`, r.gcpMinted)
	sc.Step(`^a stack "([^"]+)" on the pool "(\w+)" with a Google Cloud integration its worker signs in to as the `+
		`relying party "([^"]+)"$`, r.gcpWorker)
	sc.Step(`^the Google Cloud integration of the stack "([^"]+)" may read the relying party "([^"]+)"$`, r.gcpGrant)
	sc.Step(`^the relying party "([^"]+)" of "(aws|azure|gcp)" refused the run "(\w+)" in preparation, naming its `+
		`integration$`, r.preparationVerdict)
	sc.Step(`^the relying party "([^"]+)" of "aws" refused the attachment of its integration to the server, naming its role$`,
		r.attachmentVerdict)
	sc.Step(`^the relying party "([^"]+)" of "(aws|azure|gcp)" admitted the run "(\w+)" while it planned and while it applied$`,
		r.appliedVerdict)
}

// identities gives the servers and the launchers, before the servers
// start, the cloud identities a deployment's hold: on a deployed target
// the hosting environment's, which the deployment already holds, and on
// the process target the fakes', which the relying parties share. The
// servers hold an AWS key of serverAccount, the operator's Entra
// application, and their host's Google service account, as which they
// create and mint stacks' service accounts in installationProject. The
// launchers can hold a session of launcherRole, the managed identity and
// the Google service account; a pool's step picks its cloud's. Each fake
// discovers the issuers on the host's loopback directly and the
// installation's through B.
func (r *relyingPartySteps) identities(ctx context.Context) error {
	if r.w.Deployed() {
		return nil
	}
	if err := r.sts.credentials(ctx, serverAccount); err != nil {
		return err
	}
	if err := r.entra.registered(); err != nil {
		return err
	}
	if err := r.gcpHost.serversHost(serverServiceAccount); err != nil {
		return err
	}
	if err := r.gcp.asHost(installationProject); err != nil {
		return err
	}
	if err := r.entra.serveRuns("B"); err != nil {
		return err
	}
	if err := r.entra.workerIdentity(launcherManagedIdentity, launcherServiceAccount); err != nil {
		return err
	}
	s, id := r.sts, r.entra.identity
	base := s.srv.URL
	r.launcherURI = s.fake.AddSession(base, launcherSession, launcherRole, "i-0123456789abcdef0")
	r.w.IDs["identity.aws"] = s.fake.EnableOutboundFederation(launcherAccount, base)
	provider := s.fake.AddOIDCProvider(launcherAccount, awsfake.OIDCProvider{
		URL: id.Issuer(identityfake.Azure), ClientIDs: []string{identityfake.AzureClientID},
	})
	azureTrust := entraTrust(provider, id.Issuer(identityfake.Azure), id.Subject(identityfake.Azure), launcherAWSAudience)
	if err := s.fake.TrustWebIdentity(launcherAzureRole, azureTrust); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	s.fake.SetGCPIssuer(id.Issuer(identityfake.GCP))
	if err := s.fake.TrustWebIdentity(launcherGCPRole, gcpTrust(id.Subject(identityfake.GCP), stsAudience)); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	r.entra.direct = append(r.entra.direct, base)
	r.entra.fake.SetIssuerClient(r.entra.issuerClient())
	r.gcpPlain = httptest.NewServer(r.gcp.fake)
	issuers := &http.Client{Transport: loopbackOrReplica{w: r.w, replica: "B"}, Timeout: 30 * time.Second}
	s.fake.SetIssuerClient(issuers)
	r.gcp.fake.SetIssuerClient(issuers)
	r.fed.aws, r.fed.entra, r.fed.gcp = s.fake, r.entra.fake, r.gcp.fake
	r.w.IDs["aws.sts"], r.w.IDs["gcp.url"] = base, r.gcpPlain.URL
	for _, served := range []string{base, r.gcpPlain.URL} {
		u, err := url.Parse(served)
		if err != nil {
			return fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
		r.w.HostPorts = append(r.w.HostPorts, u.Port())
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.gcp.srv.Certificate().Raw})
	r.w.Fakes = append(r.w.Fakes, entraCA{ca: ca})
	r.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_GCP_STS_ENDPOINT", r.gcp.srv.URL)
	r.w.SetLauncherEnv("INFRAWEAVE_LAUNCHER_CLOUD_GCP_IAMCREDENTIALS_ENDPOINT", r.gcp.srv.URL)
	return nil
}

// loopbackOrReplica sends a request for a URL on the host's loopback
// directly, where the launchers' identities and AWS's outbound issuer
// listen, and any other through the replica, where the installation's
// issuer answers.
type loopbackOrReplica struct {
	w       *harness.World
	replica string
}

func (t loopbackOrReplica) RoundTrip(req *http.Request) (*http.Response, error) {
	if h := req.URL.Hostname(); h == "127.0.0.1" || h == "localhost" {
		return http.DefaultTransport.RoundTrip(req) //nolint:wrapcheck // the transport's own error
	}
	return toReplica(t).RoundTrip(req)
}

// pathParty is the relying party name of cloud, which must be of path.
func (r *relyingPartySteps) pathParty(name, cloud, path string) (deployment.RelyingParty, error) {
	p, err := r.party(name, cloud)
	if err != nil {
		return p, err
	}
	if p.CredentialIssuingPath != path {
		return p, fmt.Errorf("%w: the relying party %s of %s is of %s, not %s", harness.ErrStep, name, cloud, p.CredentialIssuingPath, path)
	}
	return p, nil
}

// send sends body to path through A with the relying-party steps' token,
// which must answer want, and answers the body.
func (r *relyingPartySteps) send(ctx context.Context, method, path string, body any, want int) ([]byte, error) {
	if _, ok := r.w.Tokens[relyingPartyToken]; !ok {
		return nil, fmt.Errorf("%w: no worker pool step exchanged the relying-party steps' token", harness.ErrStep)
	}
	resp, err := r.w.Do(ctx, "A", relyingPartyToken, method, path, body)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the request
	}
	if resp.Status != want {
		return nil, fmt.Errorf("%w: %s %s answered %d %s", harness.ErrStep, method, path, resp.Status, resp.Body)
	}
	return resp.Body, nil
}

// integration creates an integration at kind, below /api/v1/, named for
// the stack slug, and answers its ID and its applicationId; a deployed
// target's scenario deletes it when it ends.
func (r *relyingPartySteps) integration(ctx context.Context, kind string, body map[string]any) (string, string, error) {
	b, err := r.send(ctx, http.MethodPost, integrationPathPrefix+kind, body, http.StatusCreated)
	if err != nil {
		return "", "", err
	}
	var created struct {
		ID            string `json:"id"`
		ApplicationID string `json:"applicationId"`
	}
	if err := json.Unmarshal(b, &created); err != nil || created.ID == "" {
		return "", "", fmt.Errorf("%w: the integration answered %s", harness.ErrStep, b)
	}
	if r.held != nil {
		r.held.integrations = append(r.held.integrations, integrationPathPrefix+kind+"/"+created.ID)
	}
	return created.ID, created.ApplicationID, nil
}

// awsIntegration creates the stack of the relying party party of aws on
// pool with an AWS integration of the party's role, assumed by the server
// with the external ID it generates, or by the launcher with the party's
// custom external ID, attached for read and write. The run reads the
// value with the credentials it is handed.
func (r *relyingPartySteps) awsIntegration(ctx context.Context, name, pool, who, party string) error {
	path := deployment.CredentialIssuingPaths[1]
	if who == "worker" {
		path = deployment.CredentialIssuingPaths[2]
	}
	p, err := r.pathParty(party, "aws", path)
	if err != nil {
		return err
	}
	if err := r.createStack(ctx, name, pool, p, "none"); err != nil {
		return err
	}
	body := map[string]any{
		"name": p.Stack, "space": r.w.Resolve("{space}"), "roleArn": p.Principal["role_arn"],
		"generateCredentialsInWorker": who == "worker", "labels": []string{},
	}
	if who == "worker" {
		body["externalID"] = p.Principal["external_id"]
	}
	id, _, err := r.integration(ctx, "aws-integrations", body)
	if err != nil {
		return err
	}
	r.integrations["aws/"+p.Name] = "AWS integration " + p.Stack + " could not assume role " + p.Principal["role_arn"]
	attach := "/api/v1/stacks/" + p.Stack + "/aws-integrations/" + id
	if who == "server" && p.Expect == deployment.ExpectRefused {
		// The server assumes the role when the integration is attached, so
		// a role that refuses it refuses the attachment.
		b, err := r.send(ctx, http.MethodPut, attach, map[string]bool{"read": true, "write": true}, http.StatusUnprocessableEntity)
		r.integrations["aws/"+p.Name+".attachment"] = string(b)
		return err
	}
	_, err = r.send(ctx, http.MethodPut, attach, map[string]bool{"read": true, "write": true}, http.StatusOK)
	return err
}

// attachmentVerdict checks that AWS refused the server the role of the
// relying party party when its integration was attached, the answer
// naming the role, and appends the refusal, of no run, to
// admissions.json.
func (r *relyingPartySteps) attachmentVerdict(party string) error {
	p, err := r.pathParty(party, "aws", deployment.CredentialIssuingPaths[1])
	if err != nil {
		return err
	}
	answer, ok := r.integrations["aws/"+p.Name+".attachment"]
	pool := r.stacks[party+"/aws"]
	if !ok || p.Expect != deployment.ExpectRefused {
		return fmt.Errorf("%w: no refused attachment of the relying party %s of aws", harness.ErrStep, party)
	}
	if !strings.Contains(answer, "role "+p.Principal["role_arn"]+" refused the installation") {
		return fmt.Errorf("%w: the attachment was refused without naming %s: %s", harness.ErrStep, p.Principal["role_arn"], answer)
	}
	return r.admit(admission{
		CredentialIssuingPath: p.CredentialIssuingPath, WorkerPoolCloud: r.pools[pool], RunDeploysIntoCloud: "aws",
		RelyingParty: p.Name, Expect: deployment.ExpectRefused,
	})
}

// azureIntegration creates the Azure integration name in the relying
// parties' tenant, whose application the server holds a client secret of
// or the worker signs in as with its pool's identity, and the stack of
// the relying party party of azure on pool, attached for read and write
// in the relying parties' subscription. The tenant then consents to
// the application, as its administrator does before a run can sign in as
// it, whatever role it is assigned; on a deployed target the grant
// principal consents, and a worker's sign-in waits for the federated
// credential Entra ID was just given to propagate.
// ref: https://learn.microsoft.com/entra/workload-id/workload-identity-federation-considerations#time-for-federated-credential-changes-to-propagate
func (r *relyingPartySteps) azureIntegration(ctx context.Context, stack, pool, name, how, party string) error {
	path, credential, mode := deployment.CredentialIssuingPaths[1], "CLIENT_SECRET", "client-secret"
	if how == "worker signs in as" {
		path, credential, mode = deployment.CredentialIssuingPaths[2], "WORKER_IDENTITY", "oidc-file"
	}
	p, err := r.pathParty(party, "azure", path)
	if err != nil {
		return err
	}
	tenant, subscription := p.Principal["tenant_id"], p.Principal["subscription_id"]
	if r.w.Deployed() {
		f := r.w.Suite.Deployment.Federation
		if f == nil || f.Azure == nil {
			return fmt.Errorf("%w: the deployment manifest names no azure federation section", harness.ErrStep)
		}
		tenant, subscription = f.Azure.TenantID, f.Azure.SubscriptionID
	}
	if err := r.createStack(ctx, stack, pool, p, mode); err != nil {
		return err
	}
	id, app, err := r.integration(ctx, "azure-integrations", map[string]any{
		"name": p.Stack, "space": r.w.Resolve("{space}"), "tenantID": tenant, "credentialType": credential,
		"labels": []string{},
	})
	if err != nil {
		return err
	}
	if app == "" {
		return fmt.Errorf("%w: the Azure integration %s names no applicationId", harness.ErrStep, name)
	}
	r.w.IDs[name], r.integrations[name], r.integrations[name+".tenant"] = id, app, tenant
	r.integrations["azure/"+p.Name] = "Azure integration " + p.Stack
	if _, err := r.send(ctx, http.MethodPut, "/api/v1/stacks/"+p.Stack+"/azure-integrations/"+id,
		map[string]any{"read": true, "write": true, "subscriptionId": subscription}, http.StatusOK); err != nil {
		return err
	}
	if !r.w.Deployed() {
		r.entra.fake.Consent(tenant, app)
		return nil
	}
	if _, err := r.deployedAzureConsent(ctx, app); err != nil {
		return err
	}
	if credential != "WORKER_IDENTITY" {
		return nil
	}
	return sleep(ctx, r.grants.orDefault().settle)
}

// runTimeParty is the relying party party of cloud, which a grant step
// grants: one granted at run time.
func (r *relyingPartySteps) runTimeParty(party, cloud string) (deployment.RelyingParty, error) {
	p, err := r.party(party, cloud)
	if err != nil {
		return p, err
	}
	if p.Grant != deployment.GrantGrantedAtRunTime {
		return p, fmt.Errorf("%w: the relying party %s of %s is granted %s, not %s", harness.ErrStep, party, cloud, p.Grant,
			deployment.GrantGrantedAtRunTime)
	}
	return p, nil
}

// azureGrant lets the application of the Azure integration name read the
// relying party party's blob, as a customer's administrator does: on a
// deployed target the grant principal assigns its service principal in
// the tenant Storage Blob Data Reader on the party's container; on the process target the fake grants the
// role on the blob's container.
func (r *relyingPartySteps) azureGrant(ctx context.Context, name, party string) error {
	p, err := r.runTimeParty(party, "azure")
	if err != nil {
		return err
	}
	app, ok := r.integrations[name]
	if !ok {
		return fmt.Errorf("%w: no Azure integration %q of these steps", harness.ErrStep, name)
	}
	if r.w.Deployed() {
		if err := r.deployedAzureGrant(ctx, app, p); err != nil {
			return err
		}
		r.grantees["azure/"+p.Name] = app
		return nil
	}
	container, blob, ok := strings.Cut(strings.TrimPrefix(p.Value.Locator, r.w.IDs["entra.url"]+"/blob/"), "/")
	if !ok || !r.fed.entra.GrantBlob(container, blob, app) {
		return fmt.Errorf("%w: Azure Storage holds no blob at %s", harness.ErrStep, p.Value.Locator)
	}
	r.grantees["azure/"+p.Name] = app
	return nil
}

// gcpMinted creates the stack of the relying party party of gcp on pool
// with the Google Cloud integration whose access tokens, with the scopes
// gcpTokenScopes, the server mints as the service account it creates
// for the stack, and keeps that account's email for the grant step.
func (r *relyingPartySteps) gcpMinted(ctx context.Context, name, pool, party string) error {
	p, err := r.pathParty(party, "gcp", deployment.CredentialIssuingPaths[1])
	if err != nil {
		return err
	}
	if err := r.createStack(ctx, name, pool, p, "none"); err != nil {
		return err
	}
	b, err := r.send(ctx, http.MethodPut, "/api/v1/stacks/"+p.Stack+"/gcp-service-account",
		map[string]any{"tokenScopes": gcpTokenScopes}, http.StatusOK)
	if err != nil {
		return err
	}
	var created struct {
		ServiceAccountEmail string `json:"serviceAccountEmail"`
	}
	if err := json.Unmarshal(b, &created); err != nil || created.ServiceAccountEmail == "" {
		return fmt.Errorf("%w: the Google Cloud integration answered %s", harness.ErrStep, b)
	}
	r.integrations["gcp:"+name] = created.ServiceAccountEmail
	r.integrations["gcp/"+p.Name] = "Google Cloud integration gcp:" + p.Stack
	return nil
}

// gcpWorker creates the stack of the relying party party of gcp on pool
// with the Google Cloud integration whose access tokens its worker
// generates: it exchanges its pool's identity through the party's
// workload identity provider and impersonates the party's service
// account, asking an azure pool's managed identity for the party's
// audience.
func (r *relyingPartySteps) gcpWorker(ctx context.Context, name, pool, party string) error {
	p, err := r.pathParty(party, "gcp", deployment.CredentialIssuingPaths[2])
	if err != nil {
		return err
	}
	if err := r.createStack(ctx, name, pool, p, "none"); err != nil {
		return err
	}
	body := map[string]any{
		"generateCredentialsInWorker": true, "workloadIdentityProvider": p.Principal["workload_identity_provider"],
		"serviceAccountEmail": p.Principal["service_account"], "tokenScopes": gcpTokenScopes,
	}
	if r.pools[pool] == "azure" {
		body["audience"] = p.Principal["audience"]
	}
	if _, err := r.send(ctx, http.MethodPut, "/api/v1/stacks/"+p.Stack+"/gcp-service-account", body, http.StatusOK); err != nil {
		return err
	}
	r.integrations["gcp/"+p.Name] = "Google Cloud integration gcp:" + p.Stack
	return nil
}

// gcpGrant lets the service account of the Google Cloud integration of
// the stack name read the relying party party's object, as a grant of
// roles/storage.objectViewer on its bucket does: on a deployed target
// the run's Google Cloud identity adds the binding to the bucket's
// policy; on the process target the fake grants it.
func (r *relyingPartySteps) gcpGrant(ctx context.Context, name, party string) error {
	p, err := r.runTimeParty(party, "gcp")
	if err != nil {
		return err
	}
	email, ok := r.integrations["gcp:"+name]
	if !ok {
		return fmt.Errorf("%w: no Google Cloud integration of the stack %q of these steps", harness.ErrStep, name)
	}
	if r.w.Deployed() {
		if err := r.deployedGCPGrant(ctx, email, p); err != nil {
			return err
		}
		r.grantees["gcp/"+p.Name] = email
		return nil
	}
	u, err := url.Parse(p.Value.Locator)
	bucket, object, ok := strings.Cut(strings.TrimPrefix(u.Path, "/storage/v1/b/"), "/o/")
	if err != nil || !ok || !r.fed.gcp.GrantObject(bucket, object, "serviceAccount:"+email) {
		return fmt.Errorf("%w: Cloud Storage holds no object at %s", harness.ErrStep, p.Value.Locator)
	}
	r.grantees["gcp/"+p.Name] = email
	return nil
}

// preparationVerdict checks that the run failed in preparation, its last
// transition's note naming the integration of the relying party party
// of cloud, which refused it, and appends the refusal to
// admissions.json.
func (r *relyingPartySteps) preparationVerdict(ctx context.Context, party, cloud, run string) error {
	p, err := r.party(party, cloud)
	if err != nil {
		return err
	}
	if p.Expect != deployment.ExpectRefused {
		return fmt.Errorf("%w: the relying party %s of %s expects %s, not refused", harness.ErrStep, party, cloud, p.Expect)
	}
	pool, ok := r.stacks[party+"/"+cloud]
	label := r.integrations[cloud+"/"+p.Name]
	if !ok || label == "" {
		return fmt.Errorf("%w: no stack with an integration of the relying party %s of %s", harness.ErrStep, party, cloud)
	}
	b, err := r.send(ctx, http.MethodGet, "/api/v1/runs/"+r.w.IDs[run], nil, http.StatusOK)
	if err != nil {
		return err
	}
	var got struct {
		History []transition `json:"history"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		return fmt.Errorf("%w: no run's history in %s", harness.ErrStep, b)
	}
	if err := refusedByIntegration(got.History, label); err != nil {
		return fmt.Errorf("%w: %s", err, b)
	}
	if !r.w.Deployed() && r.served(p) {
		return fmt.Errorf("%w: the %s fake served %s's value", harness.ErrStep, cloud, p.Name)
	}
	return r.admit(admission{
		CredentialIssuingPath: p.CredentialIssuingPath, WorkerPoolCloud: r.pools[pool], RunDeploysIntoCloud: cloud,
		RelyingParty: p.Name, Expect: deployment.ExpectRefused, Run: r.w.IDs[run],
	})
}

// transition is one entry of a run's history.
type transition struct {
	State string  `json:"state"`
	Note  *string `json:"note"`
}

// ownRoleRefused are the words of a note for a launcher whose host
// identity could not assume the launcher's own AWS role, the words of
// internal/agent/cloudauth's HostRefused.
const ownRoleRefused = "could not assume its AWS role"

// refusedByIntegration checks that history ends with a failure in
// preparation whose note names label, the integration of the relying
// party that refused the run. A launcher that could not assume its own
// role fails the preparation with a note naming the integration too,
// before the relying party's role is asked, so that note is no refusal
// by the relying party.
func refusedByIntegration(history []transition, label string) error {
	if len(history) < 2 {
		return fmt.Errorf("%w: no run's history", harness.ErrStep)
	}
	last, before := history[len(history)-1], history[len(history)-2]
	if last.State != preparationStateFailed || before.State != "PREPARING" || last.Note == nil || !strings.Contains(*last.Note, label) {
		return fmt.Errorf("%w: the run did not fail in preparation naming %q", harness.ErrStep, label)
	}
	if strings.Contains(*last.Note, ownRoleRefused) {
		return fmt.Errorf("%w: the run failed in preparation because the launcher's own role refused its host identity, "+
			"so the relying party behind %q was never asked", harness.ErrStep, label)
	}
	return nil
}

// gcpTokenScopes are the scopes of a run's Google Cloud access token: the
// read of the relying party's object, and the one tokeninfo needs to
// name the token's service account, which is how the run's hook proves
// who was admitted. Without the second, tokeninfo answers a valid token
// with no email.
var gcpTokenScopes = []string{gcpReadOnlyScope, gcpEmailScope}

// appliedPhases are the phases of a tracked run whose hooks each read a
// relying party's value with the credential the phase was handed.
var appliedPhases = []string{"PLANNING", "APPLYING"}

// appliedVerdict checks a tracked run's planning and applying logs for
// the admission of the relying party party of cloud, each as its
// principal with its value's SHA-256. On the process target the fake must
// also have served the value to the principal once in each phase. The
// admission is appended to admissions.json.
func (r *relyingPartySteps) appliedVerdict(ctx context.Context, party, cloud, run string) error {
	p, err := r.party(party, cloud)
	if err != nil {
		return err
	}
	pool, ok := r.stacks[party+"/"+cloud]
	if !ok {
		return fmt.Errorf("%w: no stack of the relying party %s of %s", harness.ErrStep, party, cloud)
	}
	if p.Expect != deployment.ExpectGranted {
		return fmt.Errorf("%w: the relying party %s of %s expects %s, not %s", harness.ErrStep, party, cloud, p.Expect, deployment.ExpectGranted)
	}
	p = r.granted(p)
	var hash string
	for _, state := range appliedPhases {
		text, err := r.phaseLog(ctx, run, state)
		if err != nil {
			return err
		}
		if hash, err = logVerdict(p, deployment.ExpectGranted, text); err != nil {
			return fmt.Errorf("the %s log: %w", state, err)
		}
	}
	if !r.w.Deployed() {
		if p.CredentialIssuingPath == deployment.CredentialIssuingPaths[0] {
			if err := r.fakeVerdict(p, deployment.ExpectGranted, run); err != nil {
				return err
			}
		}
		if n := r.reads(p); n < len(appliedPhases) {
			return fmt.Errorf("%w: the %s fake served %s's value to its principal %d times, not once in each of %v",
				harness.ErrStep, cloud, p.Name, n, appliedPhases)
		}
	}
	return r.admit(admission{
		CredentialIssuingPath: p.CredentialIssuingPath, WorkerPoolCloud: r.pools[pool], RunDeploysIntoCloud: cloud,
		RelyingParty: p.Name, Expect: deployment.ExpectGranted, Run: r.w.IDs[run], ValueSHA256: hash,
	})
}
