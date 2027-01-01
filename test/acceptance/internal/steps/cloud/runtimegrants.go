package cloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/google/uuid"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The run-time grants of a deployed target: what a customer's
// administrator does for an integration's principal, made against the
// clouds' own endpoints.
const (
	// blobDataReaderRole is Storage Blob Data Reader's built-in role
	// definition ID, the same in every tenant, and the one role the grant
	// principal may assign.
	blobDataReaderRole = "2a2b9908-6ea1-4ae2-8e65-a410df84e7d1"
	// objectViewerRole is the role a Google Cloud grant binds on a
	// relying party's bucket.
	objectViewerRole = "roles/storage.objectViewer"
	// federatedTokenFile names the file of the GitHub token the grant
	// principal's federated credential trusts, which the lab keeps fresh.
	federatedTokenFile = "AZURE_FEDERATED_TOKEN_FILE" //nolint:gosec // a variable's name, not a credential
	graphScope         = "https://graph.microsoft.com/.default"
	armScope           = "https://management.azure.com/.default"
	storageScope       = "https://www.googleapis.com/auth/devstorage.full_control"
	roleAssignmentsAPI = "2022-04-01"
	// sameKeyValue is Graph's code for an object another already holds:
	// a service principal the tenant already consented to.
	sameKeyValue = "Request_MultipleObjectsWithSameKeyValue"
	// noBackingApplication is the detail code of Graph's refusal of a
	// service principal for an application it has yet to replicate to the
	// replica that answers.
	noBackingApplication = "NoBackingApplicationObject"
)

// cloudGrants are the endpoints and credentials a deployed target's
// grant steps use: Entra ID's authority, Microsoft Graph, Azure Resource
// Manager and Cloud Storage, and the Google Cloud identity of the run.
// The zero value is the clouds' own, with the process's application
// default credentials.
type cloudGrants struct {
	authority, graph, arm, storage string
	// client sends every request; nil is a client with a 30 s timeout.
	client *http.Client
	// gcpTokens is the run's Google Cloud token source; nil is the
	// application default credentials.
	gcpTokens func(ctx context.Context) (oauth2.TokenSource, error)
	// retries and wait bound the consent's wait for Graph to replicate a
	// new application, the role assignment's wait for a new service
	// principal to reach Azure Resource Manager, and the bucket policy's
	// rewrite when another writer changed it or IAM has yet to propagate
	// the new service account it names.
	retries int
	wait    time.Duration
	// settle is how long after the consent a new application's federated
	// credential has to propagate before a worker signs in with it.
	settle time.Duration
}

// orDefault is g with every unset field the clouds' own.
func (g cloudGrants) orDefault() cloudGrants {
	set := func(v *string, def string) {
		if *v == "" {
			*v = def
		}
	}
	set(&g.authority, "https://login.microsoftonline.com/")
	set(&g.graph, "https://graph.microsoft.com")
	set(&g.arm, "https://management.azure.com")
	set(&g.storage, "https://storage.googleapis.com")
	if g.client == nil {
		g.client = &http.Client{Timeout: 30 * time.Second}
	}
	if g.gcpTokens == nil {
		g.gcpTokens = func(ctx context.Context) (oauth2.TokenSource, error) {
			return google.DefaultTokenSource(ctx, storageScope) //nolint:wrapcheck // the caller names the grant
		}
	}
	if g.retries == 0 {
		g.retries = 12
	}
	if g.wait == 0 {
		g.wait = 10 * time.Second
	}
	if g.settle == 0 {
		g.settle = 30 * time.Second
	}
	return g
}

// azurePrincipal is an integration's application in the relying parties'
// tenant: its service principal there and the grant principal's credential.
type azurePrincipal struct {
	id   string
	cred azcore.TokenCredential
}

// deployedAzureConsent consents, as the grant principal the manifest's
// federation section names, to the application app in the relying
// parties' tenant, giving it a service principal there, once in a
// scenario. It never signs in as the operator application, which owns app.
func (r *relyingPartySteps) deployedAzureConsent(ctx context.Context, app string) (azurePrincipal, error) {
	if p, ok := r.consented[app]; ok {
		return p, nil
	}
	f, err := r.azureGrantor()
	if err != nil {
		return azurePrincipal{}, err
	}
	g := r.grants.orDefault()
	cred, err := azidentity.NewClientAssertionCredential(f.TenantID, f.GrantClientID,
		func(context.Context) (string, error) {
			// Read at each call: the file holds a short-lived token the
			// lab renews while the capability profile runs.
			raw, err := os.ReadFile(os.Getenv(federatedTokenFile)) //nolint:gosec,forbidigo // the token file the lab names, not a repository file
			if err != nil {
				return "", fmt.Errorf("read %s: %w", federatedTokenFile, err)
			}
			return strings.TrimSpace(string(raw)), nil
		},
		&azidentity.ClientAssertionCredentialOptions{
			ClientOptions:            azcore.ClientOptions{Cloud: cloud.Configuration{ActiveDirectoryAuthorityHost: g.authority}, Transport: g.client},
			DisableInstanceDiscovery: true,
		})
	if err != nil {
		return azurePrincipal{}, fmt.Errorf("%w: the grant principal's credential: %w", harness.ErrStep, err)
	}
	id, err := g.consent(ctx, cred, app)
	if err != nil {
		return azurePrincipal{}, err
	}
	if r.consented == nil {
		r.consented = map[string]azurePrincipal{}
	}
	r.consented[app] = azurePrincipal{id: id, cred: cred}
	return r.consented[app], nil
}

// azureGrantor is the manifest's azure federation section, which must name
// a grant principal that is not the operator application.
func (r *relyingPartySteps) azureGrantor() (*deployment.FederationAzure, error) {
	f := r.w.Suite.Deployment.Federation
	if f == nil || f.Azure == nil || f.Azure.GrantClientID == "" {
		return nil, fmt.Errorf("%w: the deployment manifest names no azure grant principal", harness.ErrStep)
	}
	if strings.EqualFold(f.Azure.GrantClientID, f.Azure.OperatorClientID) {
		return nil, fmt.Errorf("%w: the manifest's azure grant principal is the operator application, which owns the integrations' applications", harness.ErrStep)
	}
	return f.Azure, nil
}

// deployedAzureGrant assigns the service principal of app in the relying
// parties' tenant Storage Blob Data Reader on p's container, consenting to
// app first when no step has.
func (r *relyingPartySteps) deployedAzureGrant(ctx context.Context, app string, p deployment.RelyingParty) error {
	f, err := r.azureGrantor()
	if err != nil {
		return err
	}
	scope := p.Principal["scope"]
	if !strings.HasPrefix(scope, "/subscriptions/"+f.SubscriptionID+"/") {
		return fmt.Errorf("%w: the relying party %s of azure names no scope in the federation subscription", harness.ErrStep, p.Name)
	}
	principal, err := r.deployedAzureConsent(ctx, app)
	if err != nil {
		return err
	}
	return r.grants.orDefault().assignReader(ctx, principal.cred, scope, f.SubscriptionID, principal.id)
}

// bearer is a token of cred for scope, as an Authorization header.
func bearer(ctx context.Context, cred azcore.TokenCredential, scope string) (string, error) {
	tok, err := cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{scope}})
	if err != nil {
		return "", fmt.Errorf("%w: the grant principal's token for %s: %w", harness.ErrStep, scope, err)
	}
	return "Bearer " + tok.Token, nil
}

// send sends body, as JSON when it is not nil, to u with auth, and
// answers the status and the body.
func (g cloudGrants) send(ctx context.Context, method, u, auth string, body any) (int, []byte, error) {
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, in)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	req.Header.Set("Authorization", auth)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s %s: %w", harness.ErrStep, method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s %s: %w", harness.ErrStep, method, req.URL.Path, err)
	}
	return resp.StatusCode, out, nil
}

// errorCode is the code of a Graph or Azure Resource Manager error body.
func errorCode(body []byte) string {
	code, _ := errorCodes(body)
	return code
}

// errorCodes are the code of a Graph or Azure Resource Manager error
// body and the codes of its details.
func errorCodes(body []byte) (string, []string) {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Details []struct {
				Code string `json:"code"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &e) // a body that is no error has no code
	details := make([]string, 0, len(e.Error.Details))
	for _, d := range e.Error.Details {
		details = append(details, d.Code)
	}
	return e.Error.Code, details
}

// errorMessage is the message of a Google Cloud error body.
func errorMessage(body []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &e) // a body that is no error has no message
	return e.Error.Message
}

// consent creates the service principal of app in the tenant, as an
// administrator's consent does, and answers its object ID; a service
// principal the tenant already holds is read back. The integration's
// application was created moments before, so Graph's refusal that it has
// no backing object is its replication delay, waited out within the
// grants' retries.
func (g cloudGrants) consent(ctx context.Context, cred azcore.TokenCredential, app string) (string, error) {
	auth, err := bearer(ctx, cred, graphScope)
	if err != nil {
		return "", err
	}
	var status int
	var body []byte
	for attempt := 1; ; attempt++ {
		status, body, err = g.send(ctx, http.MethodPost, g.graph+"/v1.0/servicePrincipals", auth, map[string]string{"appId": app})
		if err != nil {
			return "", err
		}
		if _, details := errorCodes(body); status != http.StatusBadRequest || !slices.Contains(details, noBackingApplication) || attempt >= g.retries {
			break
		}
		if err := sleep(ctx, g.wait); err != nil {
			return "", err
		}
	}
	var created struct {
		ID    string `json:"id"`
		Value []struct {
			ID string `json:"id"`
		} `json:"value"`
	}
	switch {
	case status == http.StatusCreated:
	case (status == http.StatusBadRequest || status == http.StatusConflict) && errorCode(body) == sameKeyValue:
		// Graph reads a space in $filter as %20, not +.
		filter := strings.ReplaceAll(url.QueryEscape("appId eq '"+app+"'"), "+", "%20")
		status, body, err = g.send(ctx, http.MethodGet, g.graph+"/v1.0/servicePrincipals?$filter="+filter, auth, nil)
		if err != nil {
			return "", err
		}
		if status != http.StatusOK || json.Unmarshal(body, &created) != nil || len(created.Value) != 1 {
			return "", fmt.Errorf("%w: the tenant holds a service principal of the integration's application, which reads back %d %s",
				harness.ErrStep, status, body)
		}
		return created.Value[0].ID, nil
	default:
		return "", fmt.Errorf("%w: consenting to the integration's application answered %d %s", harness.ErrStep, status, body)
	}
	if json.Unmarshal(body, &created) != nil || created.ID == "" {
		return "", fmt.Errorf("%w: the created service principal names no id: %s", harness.ErrStep, body)
	}
	return created.ID, nil
}

// assignReader assigns the service principal sp Storage Blob Data Reader
// on scope, waiting for a new service principal to reach Azure Resource
// Manager. The assignment's name derives from scope and sp, so an
// assignment that exists already is the one this grant makes; it is a
// version 8 UUID of SHA-256, since fips140=only refuses the SHA-1 of a
// version 5 one.
func (g cloudGrants) assignReader(ctx context.Context, cred azcore.TokenCredential, scope, subscription, sp string) error {
	name := uuid.NewHash(sha256.New(), uuid.NameSpaceURL, []byte(scope+"|"+sp+"|"+blobDataReaderRole), 8)
	u := g.arm + scope + "/providers/Microsoft.Authorization/roleAssignments/" + name.String() + "?api-version=" + roleAssignmentsAPI
	body := map[string]any{"properties": map[string]string{
		"roleDefinitionId": "/subscriptions/" + subscription + "/providers/Microsoft.Authorization/roleDefinitions/" + blobDataReaderRole,
		"principalId":      sp, "principalType": "ServicePrincipal",
	}}
	for attempt := 1; ; attempt++ {
		auth, err := bearer(ctx, cred, armScope)
		if err != nil {
			return err
		}
		status, answer, err := g.send(ctx, http.MethodPut, u, auth, body)
		if err != nil {
			return err
		}
		switch code := errorCode(answer); {
		case status == http.StatusCreated, status == http.StatusOK, status == http.StatusConflict && code == "RoleAssignmentExists":
			return nil
		case status == http.StatusBadRequest && code == "PrincipalNotFound" && attempt < g.retries:
			if err := sleep(ctx, g.wait); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: assigning Storage Blob Data Reader answered %d %s", harness.ErrStep, status, answer)
		}
	}
}

// sleep waits d or until ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", harness.ErrStep, ctx.Err())
	}
}

// bucketPolicy is a Cloud Storage bucket's IAM policy, as the JSON API
// reads and writes it.
type bucketPolicy struct {
	Kind       string          `json:"kind,omitempty"`
	ResourceID string          `json:"resourceId,omitempty"`
	Version    int             `json:"version,omitempty"`
	Etag       string          `json:"etag"`
	Bindings   []bucketBinding `json:"bindings"`
}

type bucketBinding struct {
	Role      string          `json:"role"`
	Members   []string        `json:"members"`
	Condition json.RawMessage `json:"condition,omitempty"`
}

// deployedGCPGrant binds roles/storage.objectViewer for the service
// account email on p's bucket, as the run's Google Cloud identity: it
// reads the bucket's policy, adds the member to the role's unconditional
// binding and writes the policy back under the etag it read, reading
// again when another writer changed it in between, or when Cloud Storage
// answers that the service account the server just created does not
// exist, or that a member the policy shows as deleted is not: IAM
// propagates a new account within a minute or more, and until then a
// policy can name one as deleted.
// ref: https://docs.cloud.google.com/iam/docs/service-accounts-create
// ref: https://docs.cloud.google.com/iam/docs/access-change-propagation
func (r *relyingPartySteps) deployedGCPGrant(ctx context.Context, email string, p deployment.RelyingParty) error {
	g := r.grants.orDefault()
	u, err := url.Parse(p.Value.Locator)
	bucket, _, ok := strings.Cut(strings.TrimPrefix(u.Path, "/storage/v1/b/"), "/o/")
	if err != nil || !ok || bucket == "" {
		return fmt.Errorf("%w: the locator %s names no bucket", harness.ErrStep, p.Value.Locator)
	}
	ts, err := g.gcpTokens(ctx)
	if err != nil {
		return fmt.Errorf("%w: the run's Google Cloud identity: %w", harness.ErrStep, err)
	}
	policyURL := g.storage + "/storage/v1/b/" + url.PathEscape(bucket) + "/iam"
	member := "serviceAccount:" + email
	for attempt := 1; ; attempt++ {
		tok, err := ts.Token()
		if err != nil {
			return fmt.Errorf("%w: the run's Google Cloud token: %w", harness.ErrStep, err)
		}
		auth := "Bearer " + tok.AccessToken
		// Version 3 reads conditional bindings whole, so the write keeps them.
		status, body, err := g.send(ctx, http.MethodGet, policyURL+"?optionsRequestedPolicyVersion=3", auth, nil)
		if err != nil {
			return err
		}
		var pol bucketPolicy
		if status != http.StatusOK || json.Unmarshal(body, &pol) != nil {
			return fmt.Errorf("%w: reading the policy of the bucket %s answered %d %s", harness.ErrStep, bucket, status, body)
		}
		if !addMember(&pol, objectViewerRole, member) {
			return nil
		}
		status, body, err = g.send(ctx, http.MethodPut, policyURL, auth, pol)
		if err != nil {
			return err
		}
		switch {
		case status == http.StatusOK:
			return nil
		case status == http.StatusPreconditionFailed && attempt < g.retries:
		case status == http.StatusBadRequest && unpropagated(errorMessage(body), email) && attempt < g.retries:
			if err := sleep(ctx, g.wait); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: writing the policy of the bucket %s answered %d %s", harness.ErrStep, bucket, status, body)
		}
	}
}

// unpropagated reports whether message is a refusal Cloud Storage gives only
// until IAM has propagated a new service account: email itself, or any
// member the bucket's policy names as deleted.
func unpropagated(message, email string) bool {
	return message == "Service account "+email+" does not exist." ||
		strings.HasPrefix(message, "Deleted member '") && strings.HasSuffix(message, "' is not deleted.")
}

// addMember adds member to role's unconditional binding of pol, making
// one when there is none, and reports whether pol changed.
func addMember(pol *bucketPolicy, role, member string) bool {
	for i, b := range pol.Bindings {
		if b.Role != role || len(b.Condition) > 0 {
			continue
		}
		if slices.Contains(b.Members, member) {
			return false
		}
		pol.Bindings[i].Members = append(slices.Clone(b.Members), member)
		return true
	}
	pol.Bindings = append(pol.Bindings, bucketBinding{Role: role, Members: []string{member}})
	return true
}
