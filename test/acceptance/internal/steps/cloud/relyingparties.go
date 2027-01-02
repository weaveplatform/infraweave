package cloud

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// relyingPartySteps run a stack's runs against the relying parties of the
// cloud-credential-federation capability profile on either target. On a
// deployed target the relying parties are those the deployment
// manifest's relyingParties section names, which the
// credential-federation roots applied in each cloud; on the process
// target they are the fakes, configured from the relying-party fixtures
// of test/fixtures/federation/<cloud> with the same names, each with a
// value of random content only its principal reads. A run proves which
// relying party admitted it by the SHA-256 of the value it read, and
// each verdict is appended to admissions.json for the lab's
// combinations.json.
type relyingPartySteps struct {
	w   *harness.World
	fed *federationSteps
	// sts, entra, gcpHost and gcp serve the servers' and the launchers'
	// cloud identities on the process target, whose fakes the relying
	// parties share.
	sts     *stsSteps
	entra   *entraSteps
	gcpHost *gcpSteps
	gcp     *gcpIntegrationSteps
	// launcherURI is the container credentials endpoint of the launchers'
	// AWS session, and gcpPlain serves Google Cloud to the run containers.
	launcherURI string
	gcpPlain    *httptest.Server
	// grantees are the principals a grant step let read a relying party,
	// by cloud/name, and integrations the applicationId of each Azure
	// integration and the serviceAccountEmail of each stack's Google Cloud
	// integration, by the name the scenario keeps it as.
	grantees     map[string]string
	integrations map[string]string
	// parties are the scenario's relying parties by cloud.
	parties map[string][]deployment.RelyingParty
	// values are the content the fakes hold for each relying party, by
	// cloud/name, which no step prints.
	values map[string]string
	// pools are the worker pool cloud of each pool the steps made, and
	// stacks the pool of each relying party's stack.
	pools  map[string]string
	stacks map[string]string
	// held is the stack and context a deployed target's scenario holds,
	// deleted when it ends and released after the target's cleanup.
	held *heldStack
	// grants are the endpoints a deployed target's grant steps call; the
	// zero value is the clouds' own.
	grants cloudGrants
	// consented are the applications whose service principal a deployed
	// target's consent created, by application ID.
	consented map[string]azurePrincipal
}

// heldStack is a relying party's stack a scenario holds on a deployed
// target, where the relying party names the stack's slug and scenarios
// running in parallel share one server.
type heldStack struct {
	slug, context string
	integrations  []string
	release       func()
	// retryEvery is the wait between tries of a delete.
	retryEvery time.Duration
}

// relyingPartyFixture is one relying party a fake cloud holds: what a
// manifest names of it, with the value's SHA-256 left to the step that
// gives it a value, and its cloud's configuration of the trust: AWS's
// OIDC provider and the role's trust policy; Entra ID's federated
// credentials of the client; Google Cloud's workload identity provider
// and the service accounts' policies; or, for a role an integration
// assumes, AWS's role. Readers are the IAM members that read a gcp value;
// the principal reads an aws one, and an azure one when the relying party
// grants directly, where a grant step names the reader of one granted at
// run time.
type relyingPartyFixture struct {
	RelyingParty         deployment.RelyingParty         `json:"relyingParty"`
	Account              string                          `json:"account"`
	OIDCProvider         *awsfake.OIDCProvider           `json:"oidcProvider"`
	Trust                json.RawMessage                 `json:"trust"`
	FederatedCredentials []entrafake.FederatedCredential `json:"federatedCredentials"`
	Provider             *gcpfake.Provider               `json:"provider"`
	ServiceAccounts      map[string]gcpfake.Policy       `json:"serviceAccounts"`
	Readers              []string                        `json:"readers"`
	Role                 *awsfake.Role                   `json:"role"`
}

// admission is one entry of admissions.json; its keys are those the
// lab's managed-cloud-platform run reads.
type admission struct {
	CredentialIssuingPath string `json:"credentialIssuingPath"`
	WorkerPoolCloud       string `json:"workerPoolCloud"`
	RunDeploysIntoCloud   string `json:"runDeploysIntoCloud"`
	RelyingParty          string `json:"relyingParty"`
	Expect                string `json:"expect"`
	Run                   string `json:"run"`
	ValueSHA256           string `json:"valueSHA256"` //nolint:tagliatelle // the lab's key
}

// The admissions file, the variable naming the directory it is appended
// to, and the token the steps act with: the accountAdmin key's.
const (
	admissionsFile        = "admissions.json"
	envFederationEvidence = "INFRAWEAVE_TEST_FEDERATION_EVIDENCE"
	relyingPartyToken     = "relyingParties"
)

var (
	// admissionsMu orders the scenarios' appends to one admissions file.
	admissionsMu sync.Mutex
	// stackSlots hold one channel per relying party's stack slug, whose
	// one slot a deployed target's scenario holds while it uses the
	// stack.
	stackSlots sync.Map
)

// The launchers' host identities on the process target: the AWS role
// whose session they hold, in its account, the Azure managed identity's
// object ID and the Google service account's unique ID.
const (
	launcherAccount         = "444444444444"
	launcherRole            = "arn:aws:iam::" + launcherAccount + ":role/workers"
	launcherManagedIdentity = "7d7d7d7d-0000-4000-8000-000000000001"
	launcherServiceAccount  = "112233445566778899000"
)

func (r *relyingPartySteps) register(sc *godog.ScenarioContext) {
	r.parties, r.pools, r.stacks, r.values = map[string][]deployment.RelyingParty{}, map[string]string{}, map[string]string{}, map[string]string{}
	r.grantees, r.integrations = map[string]string{}, map[string]string{}
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if r.gcpPlain != nil {
			r.gcpPlain.Close()
		}
		return ctx, errors.Join(err, r.releaseStack(context.WithoutCancel(ctx)))
	})
	sc.Step(`^the relying parties of the cloud "(aws|azure|gcp)" trust this deployment's issuer$`, r.trust)
	sc.Step(`^a worker pool "(\w+)" on the worker pool cloud "(aws|azure|gcp)"$`, r.pool)
	harness.ProcessOnly(sc, `^the launchers started from now on hold a host identity of the worker pool cloud "(aws|azure|gcp)", `+
		`kept as "(\w+)"$`, r.launcherIdentity)
	sc.Step(`^a stack "([^"]+)" on the pool "(\w+)" whose runs present their token to the relying party "([^"]+)" of `+
		`"(aws|azure|gcp)"$`, r.stack)
	sc.Step(`^the relying party "([^"]+)" of "(aws|azure|gcp)" (admitted|refused) the run "(\w+)"$`, r.verdict)
	r.registerIntegrations(sc)
}

// trust takes the relying parties of cloud: the manifest's on a deployed
// target, failing when it names none, and on the process target the
// fakes', served once per scenario.
func (r *relyingPartySteps) trust(cloud string) error {
	if r.w.Deployed() {
		m := r.w.Suite.Deployment
		if m == nil {
			return fmt.Errorf("%w: the deployed target has no deployment manifest", harness.ErrStep)
		}
		for _, p := range m.RelyingParties {
			if p.Cloud == cloud {
				r.parties[cloud] = append(r.parties[cloud], p)
			}
		}
		if len(r.parties[cloud]) == 0 {
			return fmt.Errorf("%w: the deployment manifest names no relying party of %s", harness.ErrStep, cloud)
		}
		return nil
	}
	if r.fed.aws == nil {
		if err := r.fed.serve("B"); err != nil {
			return err
		}
	}
	dir := fixtures + "/" + cloud
	names, err := fs.Glob(repofiles.FS(r.w.Suite.T, dir), "relying-party-*.json")
	if err != nil || len(names) == 0 {
		return fmt.Errorf("%w: no relying-party fixture in %s: %w", harness.ErrStep, dir, err)
	}
	for _, name := range names {
		var fx relyingPartyFixture
		if err := r.fed.decode(cloud+"/"+name, &fx); err != nil {
			return err
		}
		p, err := r.hold(fx)
		if err != nil {
			return fmt.Errorf("%w: the fixture %s/%s: %w", harness.ErrStep, cloud, name, err)
		}
		r.parties[cloud] = append(r.parties[cloud], p)
	}
	return nil
}

// hold configures the fake of fx's cloud with its trust and a value of
// random content, and answers the relying party with the value's
// SHA-256.
func (r *relyingPartySteps) hold(fx relyingPartyFixture) (deployment.RelyingParty, error) {
	p := fx.RelyingParty
	if p.Stack == "" {
		return p, fmt.Errorf("%w: the relying party %s names no stack", harness.ErrStep, p.Name)
	}
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // crypto/rand never fails
	value := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(value))
	p.Value.SHA256 = hex.EncodeToString(sum[:])
	r.values[p.Cloud+"/"+p.Name] = value
	switch p.Cloud {
	case "aws":
		switch {
		case fx.Role != nil:
			r.fed.aws.AddRole(*fx.Role)
		case fx.OIDCProvider == nil:
			return p, errors.New("no oidcProvider and no role")
		default:
			r.fed.aws.AddOIDCProvider(fx.Account, *fx.OIDCProvider)
			if err := r.fed.aws.TrustWebIdentity(p.Principal["role_arn"], fx.Trust); err != nil {
				return p, fmt.Errorf("the trust policy: %w", err)
			}
		}
		r.fed.aws.AddParameter(p.Value.Locator, value, p.Principal["role_arn"])
	case "azure":
		r.fed.entra.AddFederatedCredentials(p.Principal["tenant_id"], p.Principal["client_id"], fx.FederatedCredentials...)
		container, blob, ok := strings.Cut(strings.TrimPrefix(p.Value.Locator, r.w.IDs["entra.url"]+"/blob/"), "/")
		if !ok {
			return p, fmt.Errorf("the locator %s names no blob of the fake", p.Value.Locator)
		}
		var readers []string
		if p.Grant == deployment.GrantDirect {
			readers = []string{p.Principal["client_id"]}
		}
		r.fed.entra.AddBlob(container, blob, []byte(value), readers...)
	default:
		if fx.Provider == nil && p.Grant == deployment.GrantDirect {
			return p, errors.New("no provider")
		}
		if fx.Provider != nil {
			if err := r.fed.gcp.AddProvider(*fx.Provider); err != nil {
				return p, fmt.Errorf("the provider: %w", err)
			}
		}
		for email, policy := range fx.ServiceAccounts {
			r.fed.gcp.AddServiceAccount(email, policy)
		}
		u, err := url.Parse(p.Value.Locator)
		bucket, object, ok := strings.Cut(strings.TrimPrefix(u.Path, "/storage/v1/b/"), "/o/")
		if err != nil || !ok {
			return p, fmt.Errorf("the locator %s names no object", p.Value.Locator)
		}
		r.fed.gcp.AddObject(bucket, object, []byte(value), fx.Readers...)
	}
	return p, nil
}

// party is the relying party name of cloud the scenario took.
func (r *relyingPartySteps) party(name, cloud string) (deployment.RelyingParty, error) {
	i := slices.IndexFunc(r.parties[cloud], func(p deployment.RelyingParty) bool { return p.Name == name })
	if i < 0 {
		return deployment.RelyingParty{}, fmt.Errorf("%w: no relying party %q of %s in this scenario", harness.ErrStep, name, cloud)
	}
	return r.parties[cloud][i], nil
}

// pool makes name a pool whose runs execute on cloud: on a deployed
// target the first pool the run attached there, and on the process
// target a pool whose launcher holds a host identity of cloud, which the
// pool declares. Either way the steps then act with the accountAdmin
// key's token.
func (r *relyingPartySteps) pool(name, cloud string) godog.Steps {
	r.pools[name] = cloud
	steps := godog.Steps{`the accountAdmin key is exchanged through A for token "` + relyingPartyToken + `"`}
	if r.w.Deployed() {
		return append(steps, `the worker pool "`+name+`" is attached pool 1 on the worker pool cloud "`+cloud+`"`)
	}
	csr, launcher, tok := name+"Key", name+"Launcher", `token "`+relyingPartyToken+`"`
	return append(steps,
		`a certificate signing request for a P-256 key is kept as "`+csr+`"`,
		`the launchers started from now on hold a host identity of the worker pool cloud "`+cloud+`", kept as "`+name+`Host"`,
		tok+` sends "POST /api/v1/worker-pools" with '{"name":"`+name+`","space":"{space}","certificateSigningRequest":"{`+csr+`}"}' through A`,
		`the answer's id names "`+name+`"`,
		tok+` sends "PATCH /api/v1/worker-pools/{`+name+`}" with '{"identity":{"provider":"{`+name+`Host.provider}",`+
			`"issuer":"{`+name+`Host.issuer}","subject":"{`+name+`Host.subject}"}}' through B`,
		`it answers 200`,
		tok+` starts the launcher "`+launcher+`" of the pool "`+name+`" with the key of "`+csr+`" through A`,
		tok+` eventually reads the worker "`+launcher+`" of the pool "`+name+`" as "IDLE" through B`,
	)
}

// launcherIdentity gives the launchers started from now on the host
// identity of cloud alone, of those identities serves, and keeps the pool
// identity's provider, issuer and subject under key: a session of an AWS
// role from the container credentials endpoint, whose account's outbound
// identity federation is on; an Azure managed identity; or a
// Google Cloud service account on the metadata server. A launcher on azure or gcp
// reaches AWS as the role its host identity assumes.
func (r *relyingPartySteps) launcherIdentity(cloud, key string) error {
	id := r.entra.identity
	if r.launcherURI == "" || id == nil {
		return fmt.Errorf("%w: the launchers hold no cloud identities in this scenario", harness.ErrStep)
	}
	u, err := url.Parse(r.entra.identitySrv.URL)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	env := map[string]string{
		"AWS_CONTAINER_CREDENTIALS_FULL_URI": "", "IDENTITY_ENDPOINT": "", "IDENTITY_HEADER": "", "GCE_METADATA_HOST": "",
		"INFRAWEAVE_LAUNCHER_CLOUD_AWS_IDENTITY": "", "INFRAWEAVE_LAUNCHER_CLOUD_AWS_ROLE_ARN": "",
		"INFRAWEAVE_LAUNCHER_CLOUD_AWS_AUDIENCE": "",
	}
	var provider, issuer, subject string
	switch cloud {
	case "aws":
		env["AWS_CONTAINER_CREDENTIALS_FULL_URI"] = r.launcherURI
		provider, issuer, subject, r.sts.launcher = "AWS_IAM_ROLE", r.w.IDs["identity.aws"], launcherRole, launcherRole
	case "azure":
		env["IDENTITY_ENDPOINT"], env["IDENTITY_HEADER"] = r.entra.identitySrv.URL+"/azure/msi/token", identityHeader
		env["INFRAWEAVE_LAUNCHER_CLOUD_AWS_IDENTITY"], env["INFRAWEAVE_LAUNCHER_CLOUD_AWS_ROLE_ARN"] = "azure", launcherAzureRole
		env["INFRAWEAVE_LAUNCHER_CLOUD_AWS_AUDIENCE"] = launcherAWSAudience
		provider, issuer, subject = "AZURE_MANAGED_IDENTITY", id.Issuer(identityfake.Azure), id.Subject(identityfake.Azure)
		r.sts.launcher = launcherAzureRole
	default:
		env["GCE_METADATA_HOST"] = u.Host
		env["INFRAWEAVE_LAUNCHER_CLOUD_AWS_IDENTITY"], env["INFRAWEAVE_LAUNCHER_CLOUD_AWS_ROLE_ARN"] = "gcp", launcherGCPRole
		provider, issuer, subject = "GCP_SERVICE_ACCOUNT", id.Issuer(identityfake.GCP), id.Subject(identityfake.GCP)
		r.sts.launcher = launcherGCPRole
	}
	for k, v := range env {
		r.w.SetLauncherEnv(k, v)
	}
	r.w.IDs[key+".provider"], r.w.IDs[key+".issuer"], r.w.IDs[key+".subject"] = provider, issuer, subject
	return nil
}

// stack creates the stack name of the relying party party of cloud, by
// the slug the relying party names, in the run's space on pool, tracking
// the scenario's repository infra, whose beforePlan hook runs
// federation-read.sh with the environment a context attached to the stack
// sets. On a deployed target the scenario holds the slug until it ends.
func (r *relyingPartySteps) stack(ctx context.Context, name, pool, party, cloud string) error {
	p, err := r.party(party, cloud)
	if err != nil {
		return err
	}
	if p.CredentialIssuingPath != deployment.CredentialIssuingPaths[0] {
		return fmt.Errorf("%w: the relying party %s of %s is not of %s", harness.ErrStep, party, cloud, deployment.CredentialIssuingPaths[0])
	}
	return r.createStack(ctx, name, pool, p, "token")
}

// createStack creates the stack name of the relying party p, by the slug
// p names, in the run's space on pool, tracking the scenario's repository
// infra, whose beforePlan and beforeApply hooks run federation-read.sh
// with the exchange mode and the environment a context attached to the
// stack sets, so a tracked run reads the value in both phases. On a
// deployed target the scenario holds the slug until it ends.
func (r *relyingPartySteps) createStack(ctx context.Context, name, pool string, p deployment.RelyingParty, mode string) error {
	party, cloud := p.Name, p.Cloud
	if _, ok := r.pools[pool]; !ok {
		return fmt.Errorf("%w: no worker pool %q of these steps", harness.ErrStep, pool)
	}
	source, ok := r.w.IDs["infra.source"]
	if !ok {
		return fmt.Errorf("%w: no Git repository infra in this scenario", harness.ErrStep)
	}
	if p.Stack == "" {
		return fmt.Errorf("%w: the relying party %s of %s names no stack", harness.ErrStep, party, cloud)
	}
	if r.w.Deployed() {
		if err := r.holdStack(ctx, p.Stack); err != nil {
			return err
		}
	}
	env, files, err := r.environment(p, mode)
	if err != nil {
		return err
	}
	space := r.w.Resolve("{space}")
	hooks, err := json.Marshal([]string{"sh federation-read.sh"})
	if err != nil {
		return fmt.Errorf("the hooks: %w", err)
	}
	body := `{"input":{"name":"` + p.Stack + `",` + source + `,"space":"` + space + `","workerPool":"` + r.w.IDs[pool] +
		`","vendorConfig":{"opentofu":{}},"beforePlan":` + string(hooks) + `,"beforeApply":` + string(hooks) + `},"manageState":true}`
	if err := r.created(ctx, "/api/v1/stacks", json.RawMessage(body), "the stack"); err != nil {
		return err
	}
	r.w.IDs[name], r.stacks[party+"/"+cloud] = p.Stack, pool
	elements := make([]map[string]any, 0, len(env)+len(files))
	for _, k := range sortedKeys(env) {
		elements = append(elements, map[string]any{"id": k, "type": "ENVIRONMENT_VARIABLE", "value": env[k], "writeOnly": false})
	}
	for _, k := range sortedKeys(files) {
		elements = append(elements, map[string]any{
			"id": k, "type": "FILE_MOUNT", "value": base64.StdEncoding.EncodeToString([]byte(files[k])), "writeOnly": false,
		})
	}
	contextName := r.w.Resolve("{prefix}") + p.Stack
	if err := r.created(ctx, "/api/v1/contexts", map[string]any{
		"name": contextName, "space": space, "configAttachments": elements,
		"stackAttachments": []map[string]any{{"stack": p.Stack, "priority": 0}},
	}, "the context"); err != nil {
		return err
	}
	if r.held != nil {
		var created struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(r.w.Last().Body, &created) // a 201 names its context
		r.held.context = created.ID
	}
	return nil
}

// created sends a POST of body to path through A, which must answer 201.
func (r *relyingPartySteps) created(ctx context.Context, path string, body any, what string) error {
	if _, ok := r.w.Tokens[relyingPartyToken]; !ok {
		return fmt.Errorf("%w: no worker pool step exchanged the relying-party steps' token", harness.ErrStep)
	}
	resp, err := r.w.Do(ctx, "A", relyingPartyToken, http.MethodPost, path, body)
	if err != nil {
		return err //nolint:wrapcheck // names the request
	}
	if resp.Status != http.StatusCreated {
		return fmt.Errorf("%w: %s answered %d %s", harness.ErrStep, what, resp.Status, resp.Body)
	}
	return nil
}

// holdStack waits for the slot of slug, which a scenario holds from the
// stack's creation until the target's cleanup when the scenario ends.
func (r *relyingPartySteps) holdStack(ctx context.Context, slug string) error {
	if r.held != nil {
		return fmt.Errorf("%w: the scenario holds the stack %s already", harness.ErrStep, r.held.slug)
	}
	v, _ := stackSlots.LoadOrStore(slug, make(chan struct{}, 1))
	slot, _ := v.(chan struct{})
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("%w: waiting for the stack %s: %w", harness.ErrStep, slug, ctx.Err())
	}
	r.held = &heldStack{slug: slug, release: func() { <-slot }, retryEvery: 10 * time.Second}
	return nil
}

// releaseTries is how often a delete the server answers 503 is sent. An
// Azure integration's delete needs Microsoft Graph, and one left behind
// refuses the next scenario of its name and the run space's deletion.
const releaseTries = 6

// releaseStack deletes the held stack, its integrations and then its
// context, which the server refuses to delete while a stack is attached
// to it. Another scenario takes the slug once the target's cleanup has
// ended: that cleanup deletes the stack by its path again, which is the
// path of the next holder's stack.
func (r *relyingPartySteps) releaseStack(ctx context.Context) error {
	h := r.held
	if h == nil {
		return nil
	}
	r.held = nil
	r.w.AfterCleanup(h.release)
	var errs []error
	for _, path := range append(append([]string{"/api/v1/stacks/" + h.slug}, h.integrations...), "/api/v1/contexts/"+h.context) {
		if strings.HasSuffix(path, "/") {
			continue
		}
		resp, err := r.w.Do(ctx, "A", relyingPartyToken, http.MethodDelete, path, nil)
		for try := 1; err == nil && resp.Status == http.StatusServiceUnavailable && try < releaseTries; try++ {
			if err = sleep(ctx, h.retryEvery); err == nil {
				resp, err = r.w.Do(ctx, "A", relyingPartyToken, http.MethodDelete, path, nil)
			}
		}
		if err == nil && resp.Status != http.StatusOK && resp.Status != http.StatusNoContent && resp.Status != http.StatusNotFound {
			err = fmt.Errorf("%w: deleting %s answered %d %s", harness.ErrStep, path, resp.Status, resp.Body)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// workspace is where a run's container finds its mounted files and its
// OIDC federation token.
const workspace = "/mnt/workspace/"

// environment is what federation-read.sh needs to reach p: the variables
// its cloud's exchange script reads, the value's locator and the
// endpoints, the fakes' on the process target and the clouds' own on a
// deployed one, and the files it mounts.
func (r *relyingPartySteps) environment(p deployment.RelyingParty, mode string) (map[string]string, map[string]string, error) {
	env := map[string]string{
		"FEDERATION_CLOUD": p.Cloud, "FEDERATION_EXCHANGE": mode, "FEDERATION_VALUE_LOCATOR": p.Value.Locator,
		"FEDERATION_READ_ATTEMPTS": "1",
	}
	if p.Grant == deployment.GrantGrantedAtRunTime {
		// A role assignment or IAM grant made at run time reaches the
		// cloud's data plane within minutes.
		env["FEDERATION_READ_ATTEMPTS"] = "30"
	}
	files := map[string]string{}
	deployed := r.w.Deployed()
	switch {
	case p.Cloud == "aws":
		region := p.Principal["region"]
		env["AWS_REGION"] = region
		if mode == "token" {
			env["AWS_ROLE_ARN"], env["AWS_WEB_IDENTITY_TOKEN_FILE"] = p.Principal["role_arn"], workspace+"infraweave.oidc"
			env["AWS_ROLE_SESSION_NAME"] = "infraweave"
		}
		env["AWS_ENDPOINT_URL_STS"], env["AWS_ENDPOINT_URL_SSM"] = r.w.IDs["aws.sts"], r.w.IDs["aws.sts"]
		if deployed {
			env["AWS_ENDPOINT_URL_STS"] = "https://sts." + region + ".amazonaws.com"
			env["AWS_ENDPOINT_URL_SSM"] = "https://ssm." + region + ".amazonaws.com"
		}
	case p.Cloud == "azure":
		if mode == "token" {
			env["ARM_CLIENT_ID"], env["ARM_TENANT_ID"], env["ARM_USE_OIDC"] = p.Principal["client_id"], p.Principal["tenant_id"], "true"
			env["ARM_OIDC_TOKEN_FILE_PATH"] = workspace + "infraweave.oidc"
		}
		env["AZURE_TOKEN_SCOPE"] = entrafake.StorageScope
		env["AZURE_AUTHORITY_HOST"] = r.w.IDs["entra.url"]
		if deployed {
			env["AZURE_AUTHORITY_HOST"] = "https://login.microsoftonline.com"
		}
	case mode == "none":
		if !deployed {
			env["FEDERATION_TOKENINFO_URL"] = r.w.IDs["gcp.url"] + "/tokeninfo"
		}
	default:
		config, err := gcpCredentials(p, r.w.IDs["gcp.url"], deployed)
		if err != nil {
			return nil, nil, err
		}
		files["gcp-credentials.json"] = config
		env["GOOGLE_APPLICATION_CREDENTIALS"] = workspace + "gcp-credentials.json"
	}
	return env, files, nil
}

// gcpCredentials is the external account credential configuration of p's
// workload identity provider over the run's token file, impersonating p's
// service account when it names one, at the fake's base or at Google's
// own endpoints when deployed.
func gcpCredentials(p deployment.RelyingParty, base string, deployed bool) (string, error) {
	provider := p.Principal["workload_identity_provider"]
	if provider == "" {
		return "", fmt.Errorf("%w: the relying party %s names no workload identity provider", harness.ErrStep, p.Name)
	}
	sts, iam := base+"/v1/token", base+"/v1/projects/-/serviceAccounts/"
	if deployed {
		sts, iam = "https://sts.googleapis.com/v1/token", "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/"
	}
	config := map[string]any{
		"universe_domain": "googleapis.com", "type": "external_account", "audience": "//iam.googleapis.com/" + provider,
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt", "token_url": sts,
		"credential_source": map[string]any{"file": workspace + "infraweave.oidc", "format": map[string]string{"type": "text"}},
	}
	if sa := p.Principal["service_account"]; sa != "" {
		config["service_account_impersonation_url"] = iam + sa + ":generateAccessToken"
	}
	b, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", fmt.Errorf("the credential configuration: %w", err)
	}
	return string(b), nil
}

// The lines federation-read.sh prints.
var (
	admittedLine = regexp.MustCompile(`federation: admitted (\S+)`)
	valueLine    = regexp.MustCompile(`federation: value sha256 ([0-9a-f]{64})`)
	refusedLine  = regexp.MustCompile(`federation: refused (\S+)`)
)

// verdict checks the run's planning log for the relying party's verdict:
// admitted as its principal with its value's SHA-256, or refused. On the
// process target the fake must also have exchanged the run's verified
// token, and read the value to the principal, or refused the token after
// verifying it. The verdict is appended to admissions.json.
func (r *relyingPartySteps) verdict(ctx context.Context, party, cloud, verdict, run string) error {
	p, err := r.party(party, cloud)
	if err != nil {
		return err
	}
	pool, ok := r.stacks[party+"/"+cloud]
	if !ok {
		return fmt.Errorf("%w: no stack of the relying party %s of %s", harness.ErrStep, party, cloud)
	}
	want := deployment.ExpectGranted
	if verdict == "refused" {
		want = deployment.ExpectRefused
	}
	if p.Expect != want {
		return fmt.Errorf("%w: the relying party %s of %s expects %s, not %s", harness.ErrStep, party, cloud, p.Expect, want)
	}
	p = r.granted(p)
	text, err := r.phaseLog(ctx, run, "PLANNING")
	if err != nil {
		return err
	}
	hash, err := logVerdict(p, want, text)
	if err != nil {
		return err
	}
	switch {
	case r.w.Deployed():
	case p.CredentialIssuingPath == deployment.CredentialIssuingPaths[0]:
		if err := r.fakeVerdict(p, want, run); err != nil {
			return err
		}
	case (want == deployment.ExpectGranted) != r.served(p):
		return fmt.Errorf("%w: the %s fake served %s's value to its principal: %t", harness.ErrStep, cloud, p.Name, r.served(p))
	}
	return r.admit(admission{
		CredentialIssuingPath: p.CredentialIssuingPath, WorkerPoolCloud: r.pools[pool], RunDeploysIntoCloud: cloud,
		RelyingParty: p.Name, Expect: want, Run: r.w.IDs[run], ValueSHA256: hash,
	})
}

// granted is p with the principal a grant step let read it, the
// integration's application or service account, in its principal's
// client_id or service_account.
func (r *relyingPartySteps) granted(p deployment.RelyingParty) deployment.RelyingParty {
	grantee, ok := r.grantees[p.Cloud+"/"+p.Name]
	if !ok {
		return p
	}
	principal := maps.Clone(p.Principal)
	if principal == nil {
		principal = map[string]string{}
	}
	key := "client_id"
	if p.Cloud == "gcp" {
		key = "service_account"
	}
	principal[key] = grantee
	p.Principal = principal
	return p
}

// logVerdict checks text, a run's planning log, for p's verdict want, and
// answers the hash of the value a granted run read.
// A relying party no step grants refuses the read of a run that signed in,
// so a refused sign-in is not its refusal.
func logVerdict(p deployment.RelyingParty, want, text string) (string, error) {
	admitted, value, refused := admittedLine.FindStringSubmatch(text), valueLine.FindStringSubmatch(text), refusedLine.FindStringSubmatch(text)
	if want == deployment.ExpectRefused {
		if refused == nil || value != nil {
			return "", fmt.Errorf("%w: the run's log holds no refusal of %s, or a value:\n%s", harness.ErrStep, p.Name, text)
		}
		if p.Grant == deployment.GrantNever && admitted == nil {
			return "", fmt.Errorf("%w: the run was refused its sign-in, not the value of %s: %s", harness.ErrStep, p.Name, refused[1])
		}
		return "", nil
	}
	switch {
	case refused != nil:
		return "", fmt.Errorf("%w: %s refused the run, answering %s", harness.ErrStep, p.Name, refused[1])
	case admitted == nil || value == nil:
		return "", fmt.Errorf("%w: the run's log holds no admission by %s and value:\n%s", harness.ErrStep, p.Name, text)
	case !principalOf(p, admitted[1]):
		return "", fmt.Errorf("%w: the run was admitted as %s, not as %s's principal %v", harness.ErrStep, admitted[1], p.Name, p.Principal)
	case value[1] != p.Value.SHA256:
		return "", fmt.Errorf("%w: the run read a value whose SHA-256 is %s, not %s's", harness.ErrStep, value[1], p.Name)
	}
	return value[1], nil
}

// principalOf reports whether admitted, the principal federation-read.sh
// printed, is p's: a session of p's AWS role, p's Azure client, or p's
// Google service account, or its workload identity provider when it
// reads with the federated token itself.
func principalOf(p deployment.RelyingParty, admitted string) bool {
	switch p.Cloud {
	case "aws":
		role := p.Principal["role_arn"]
		account := strings.Split(role, ":")
		if len(account) < 6 {
			return false
		}
		name := role[strings.LastIndex(role, "/")+1:]
		return strings.HasPrefix(admitted, "arn:aws:sts::"+account[4]+":assumed-role/"+name+"/")
	case "azure":
		return admitted == p.Principal["client_id"]
	default:
		if sa := p.Principal["service_account"]; sa != "" {
			return admitted == sa
		}
		return admitted == p.Principal["workload_identity_provider"]
	}
}

// fakeVerdict checks that the fake of p's cloud verified the run's token
// and exchanged it and served p's value to the principal, for a granted
// verdict, or refused it, for a refused one.
func (r *relyingPartySteps) fakeVerdict(p deployment.RelyingParty, want, run string) error {
	service := map[string]string{"aws": "AWS", "azure": "Entra", "gcp": "Google Cloud"}[p.Cloud]
	exchanged, err := r.fed.exchanges(service, run)
	if err != nil {
		return err
	}
	granted := slices.ContainsFunc(exchanged, func(e exchange) bool { return e.verified && e.issued })
	refused := slices.ContainsFunc(exchanged, func(e exchange) bool { return e.verified && !e.issued })
	switch {
	case want == deployment.ExpectRefused && (!refused || granted):
		return fmt.Errorf("%w: the %s token service did not refuse the run's verified token: %+v", harness.ErrStep, service, exchanged)
	case want == deployment.ExpectRefused:
		return nil
	case !granted:
		return fmt.Errorf("%w: the %s token service exchanged no verified token of the run: %+v", harness.ErrStep, service, exchanged)
	case !r.served(p):
		return fmt.Errorf("%w: the %s fake served %s's value to no request of its principal", harness.ErrStep, service, p.Name)
	}
	return nil
}

// served reports whether the fake of p's cloud answered a read of p's
// value with it, to p's principal.
func (r *relyingPartySteps) served(p deployment.RelyingParty) bool { return r.reads(p) > 0 }

// reads counts the reads of p's value the fake of p's cloud answered with
// it, to p's principal.
func (r *relyingPartySteps) reads(p deployment.RelyingParty) int {
	switch p.Cloud {
	case "aws":
		return countFunc(r.fed.aws.Calls(), func(c awsfake.Call) bool {
			return c.Action == "GetParameter" && c.Parameter == p.Value.Locator && c.Status == http.StatusOK &&
				c.RoleARN == p.Principal["role_arn"]
		})
	case "azure":
		path := strings.TrimPrefix(p.Value.Locator, r.w.IDs["entra.url"])
		return countFunc(r.fed.entra.Calls(), func(c entrafake.Call) bool {
			return c.Path == path && c.Status == http.StatusOK && c.Client == p.Principal["client_id"]
		})
	default:
		return countFunc(r.fed.gcp.Calls(), func(c gcpfake.Call) bool {
			if c.Action != "objects.get" || c.Status != http.StatusOK {
				return false
			}
			if sa := p.Principal["service_account"]; sa != "" {
				return c.ServiceAccount == sa
			}
			return c.Provider == p.Principal["workload_identity_provider"]
		})
	}
}

// phaseLog is the run's whole log of the phase state, PLANNING or
// APPLYING, as the relying-party steps' token reads it through A.
func (r *relyingPartySteps) phaseLog(ctx context.Context, run, state string) (string, error) {
	id, ok := r.w.IDs[run]
	if !ok {
		return "", fmt.Errorf("%w: no run %q", harness.ErrStep, run)
	}
	var lines []string
	next := ""
	for range 100 {
		path := "/api/v1/runs/" + id + "/logs?sanitize=true&state=" + state
		if next != "" {
			path += "&token=" + url.QueryEscape(next)
		}
		resp, err := r.w.Do(ctx, "A", relyingPartyToken, http.MethodGet, path, nil)
		if err != nil {
			return "", err //nolint:wrapcheck // names the request
		}
		var page struct {
			Messages []struct {
				Message string `json:"message"`
			} `json:"messages"`
			NextToken string `json:"nextToken"`
			Finished  bool   `json:"finished"`
		}
		if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &page) != nil {
			return "", fmt.Errorf("%w: the log answered %d %s", harness.ErrStep, resp.Status, resp.Body)
		}
		for _, m := range page.Messages {
			lines = append(lines, m.Message)
		}
		if page.Finished {
			return strings.Join(lines, "\n"), nil
		}
		next = page.NextToken
	}
	return "", fmt.Errorf("%w: the %s log did not finish in 100 pages", harness.ErrStep, state)
}

// admit appends a to admissions.json in the directory
// INFRAWEAVE_TEST_FEDERATION_EVIDENCE names, or the scenario's own
// directory when it names none.
func (r *relyingPartySteps) admit(a admission) error {
	dir := os.Getenv(envFederationEvidence)
	if dir == "" {
		dir = r.w.Dir
	}
	admissionsMu.Lock()
	defer admissionsMu.Unlock()
	file := filepath.Join(dir, admissionsFile)
	var all []admission
	switch raw, err := os.ReadFile(file); { //nolint:gosec,forbidigo // the evidence directory the run names, not a repository file
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	default:
		if err := json.Unmarshal(raw, &all); err != nil {
			return fmt.Errorf("%w: %s is not a list of admissions: %w", harness.ErrStep, file, err)
		}
	}
	out, err := json.MarshalIndent(append(all, a), "", "  ")
	if err != nil {
		return fmt.Errorf("the admissions: %w", err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if err := os.WriteFile(file, append(out, '\n'), 0o600); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return nil
}

// countFunc counts the elements of s that match.
func countFunc[E any](s []E, match func(E) bool) int {
	n := 0
	for _, e := range s {
		if match(e) {
			n++
		}
	}
	return n
}

// sortedKeys are m's keys in order, so a context's attachments are too.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
