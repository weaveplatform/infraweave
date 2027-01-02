package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
)

// Password is a password Graph added to an application: its key ID and
// its value, which Graph answers once, when it adds it.
type Password struct {
	KeyID string
	Value string
}

// passwordName is the displayName of every password the installation
// adds, so an operator tells them apart in the Entra admin center.
const passwordName = "infraweave"

// AddPassword adds a password that expires at expires to the application
// whose object ID is id. A 404 is retried as Graph's replication delay of
// an application just created. Graph has no idempotency key for it, so a
// retry after a 5xx may leave a second password, which expires at
// expires unused.
//
// ref: report 12 § "3.1 Behaviour"
func (c *Client) AddPassword(ctx context.Context, id string, expires time.Time) (Password, error) {
	op := "add a password to application " + id
	body := map[string]any{"passwordCredential": map[string]any{
		"displayName": passwordName, "endDateTime": expires.UTC().Format(time.RFC3339),
	}}
	resp, err := c.do(ctx, op, http.MethodPost, "/v1.0/applications/"+url.PathEscape(id)+"/addPassword", body,
		replicationRetries)
	if err != nil {
		return Password{}, err
	}
	defer resp.Body.Close() //nolint:errcheck // a read-only body
	var out struct {
		KeyID      string `json:"keyId"`
		SecretText string `json:"secretText"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.KeyID == "" || out.SecretText == "" {
		return Password{}, &GraphError{
			Op: op, Status: resp.StatusCode, Code: "MalformedAnswer", Message: "the answer names no password",
		}
	}
	return Password{KeyID: out.KeyID, Value: out.SecretText}, nil
}

// RemovePassword removes the password key from the application whose
// object ID is id. A password, or an application, that is gone already
// is no failure: Graph refuses removing one it does not hold, so a refusal
// is checked against the application's passwords.
func (c *Client) RemovePassword(ctx context.Context, id, key string) error {
	op := "remove password " + key + " from application " + id
	resp, err := c.do(ctx, op, http.MethodPost, "/v1.0/applications/"+url.PathEscape(id)+"/removePassword",
		map[string]any{"keyId": key}, 0)
	if err == nil {
		return resp.Body.Close() //nolint:wrapcheck // closing a drained body
	}
	var refused *GraphError
	if !errors.As(err, &refused) || (refused.Status != http.StatusBadRequest && refused.Status != http.StatusNotFound) {
		return err
	}
	keys, lerr := c.Passwords(ctx, id)
	var gone *GraphError
	switch {
	case errors.As(lerr, &gone) && gone.Status == http.StatusNotFound:
		return nil
	case lerr != nil:
		return err
	case slices.Contains(keys, key):
		return err
	}
	return nil
}

// Passwords are the key IDs of the passwords of the application whose
// object ID is id. A 404 is retried as Graph's replication delay of an
// application just created, so RemovePassword does not take a password of
// an application a replica does not hold yet for one that is gone.
func (c *Client) Passwords(ctx context.Context, id string) ([]string, error) {
	op := "list the passwords of application " + id
	resp, err := c.do(ctx, op, http.MethodGet,
		"/v1.0/applications/"+url.PathEscape(id)+"?$select=passwordCredentials", nil, replicationRetries)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // a read-only body
	var out struct {
		Passwords []struct {
			KeyID string `json:"keyId"`
		} `json:"passwordCredentials"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, &GraphError{Op: op, Status: resp.StatusCode, Code: "MalformedAnswer", Message: "the answer is no application"}
	}
	keys := make([]string, 0, len(out.Passwords))
	for _, p := range out.Passwords {
		keys = append(keys, p.KeyID)
	}
	return keys, nil
}

// FederatedCredential is a federated identity credential as Graph holds
// it: an assertion whose iss is Issuer, whose sub is Subject and whose
// aud holds one of Audiences is accepted as the application.
type FederatedCredential struct {
	Name        string   `json:"name"`
	Issuer      string   `json:"issuer"`
	Subject     string   `json:"subject"`
	Audiences   []string `json:"audiences"`
	Description string   `json:"description,omitempty"`
}

// credentialsPath is the federated identity credentials of the
// application whose object ID is id.
func credentialsPath(id string) string {
	return "/v1.0/applications/" + url.PathEscape(id) + "/federatedIdentityCredentials"
}

// FederatedCredentials are the federated identity credentials of the
// application whose object ID is id. A 404 is retried as Graph's
// replication delay of an application just created.
func (c *Client) FederatedCredentials(ctx context.Context, id string) ([]FederatedCredential, error) {
	op := "list the federated credentials of application " + id
	resp, err := c.do(ctx, op, http.MethodGet, credentialsPath(id), nil, replicationRetries)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // a read-only body
	var out struct {
		Value []FederatedCredential `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, &GraphError{Op: op, Status: resp.StatusCode, Code: "MalformedAnswer", Message: "the answer is no list"}
	}
	return out.Value, nil
}

// AddFederatedCredential adds cred to the application whose object ID is
// id. A refusal of a name the application holds already, as a retried
// add meets, is checked against its credentials and taken as added. A
// 404 is retried as Graph's replication delay of an application just
// created.
func (c *Client) AddFederatedCredential(ctx context.Context, id string, cred FederatedCredential) error {
	op := "add federated credential " + cred.Name + " to application " + id
	resp, err := c.do(ctx, op, http.MethodPost, credentialsPath(id), cred, replicationRetries)
	if err == nil {
		return resp.Body.Close() //nolint:wrapcheck // closing a drained body
	}
	var refused *GraphError
	if !errors.As(err, &refused) || (refused.Status != http.StatusBadRequest && refused.Status != http.StatusConflict) {
		return err
	}
	held, lerr := c.FederatedCredentials(ctx, id)
	if lerr != nil || !slices.ContainsFunc(held, func(h FederatedCredential) bool { return h.Name == cred.Name }) {
		return err
	}
	return nil
}

// DeleteFederatedCredential deletes the federated identity credential
// name of the application whose object ID is id. A 404 is retried as
// Graph's replication delay a few times, then taken as a credential gone
// already, which is no failure.
func (c *Client) DeleteFederatedCredential(ctx context.Context, id, name string) error {
	op := "delete federated credential " + name + " of application " + id
	resp, err := c.do(ctx, op, http.MethodDelete, credentialsPath(id)+"/"+url.PathEscape(name), nil, replicationRetries)
	var gone *GraphError
	if errors.As(err, &gone) && gone.Status == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	return resp.Body.Close() //nolint:wrapcheck // closing a drained body
}

// ServicePrincipal is the object ID of the service principal of the
// application appID in tenant, read through Graph with a token the
// application obtains in tenant with secret. A tenant whose admin has not
// consented answers Entra's refusal of the token, a failure to
// authenticate, which is not retried.
func (c *Client) ServicePrincipal(ctx context.Context, tenant, appID, secret string) (string, error) {
	op := "read the service principal of application " + appID + " in tenant " + tenant
	o, err := c.clientOptions()
	if err != nil {
		return "", &GraphError{Op: op, Err: err}
	}
	cred, err := azidentity.NewClientSecretCredential(tenant, appID, secret, &azidentity.ClientSecretCredentialOptions{
		ClientOptions: o, DisableInstanceDiscovery: c.settings.AuthorityHost != "",
	})
	if err != nil {
		return "", &GraphError{Op: op, Err: fmt.Errorf("azure: the application's credential: %w", err)}
	}
	pl := c.pipelineFor(cred, o)
	filter := "appId eq '" + strings.ReplaceAll(appID, "'", "''") + "'"
	path := "/v1.0/servicePrincipals?$filter=" + strings.ReplaceAll(url.QueryEscape(filter), "+", "%20")
	resp, err := retry(ctx, c, 0, func(ctx context.Context) (*http.Response, *GraphError) {
		return c.send(ctx, pl, op, http.MethodGet, path, nil)
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck // a read-only body
	var out struct {
		Value []struct {
			ID string `json:"id"`
		} `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Value) != 1 || out.Value[0].ID == "" {
		return "", &GraphError{Op: op, Status: resp.StatusCode, Code: "MalformedAnswer", Message: "the answer names no one service principal"}
	}
	return out.Value[0].ID, nil
}

// AddPassword adds a password to the application id that expires at
// expires.
func (a Applications) AddPassword(ctx context.Context, id string, expires time.Time) (integration.ClientSecret, error) {
	p, err := a.C.AddPassword(ctx, id, expires)
	if err != nil {
		return integration.ClientSecret{}, failure(err)
	}
	return integration.ClientSecret{KeyID: p.KeyID, Value: integration.Secret(p.Value)}, nil
}

// RemovePassword removes the password key from the application id.
func (a Applications) RemovePassword(ctx context.Context, id, key string) error {
	return failure(a.C.RemovePassword(ctx, id, key))
}

// Passwords are the key IDs of the application id's passwords.
func (a Applications) Passwords(ctx context.Context, id string) ([]string, error) {
	keys, err := a.C.Passwords(ctx, id)
	return keys, failure(err)
}

// FederatedCredentials are the federated credentials of the application
// id.
func (a Applications) FederatedCredentials(ctx context.Context, id string) ([]integration.FederatedCredential, error) {
	all, err := a.C.FederatedCredentials(ctx, id)
	if err != nil {
		return nil, failure(err)
	}
	out := make([]integration.FederatedCredential, 0, len(all))
	for _, c := range all {
		fc := integration.FederatedCredential{Name: c.Name, Issuer: c.Issuer, Subject: c.Subject, Description: c.Description}
		if len(c.Audiences) > 0 {
			fc.Audience = c.Audiences[0]
		}
		out = append(out, fc)
	}
	return out, nil
}

// AddFederatedCredential adds c to the application id.
func (a Applications) AddFederatedCredential(ctx context.Context, id string, c integration.FederatedCredential) error {
	return failure(a.C.AddFederatedCredential(ctx, id, FederatedCredential{
		Name: c.Name, Issuer: c.Issuer, Subject: c.Subject, Audiences: []string{c.Audience}, Description: c.Description,
	}))
}

// DeleteFederatedCredential deletes the federated credential name of the
// application id.
func (a Applications) DeleteFederatedCredential(ctx context.Context, id, name string) error {
	return failure(a.C.DeleteFederatedCredential(ctx, id, name))
}

// ServicePrincipal is the object ID of the service principal of the
// application appID in tenant.
func (a Applications) ServicePrincipal(ctx context.Context, tenant, appID string, secret integration.Secret) (string, error) {
	id, err := a.C.ServicePrincipal(ctx, tenant, appID, string(secret))
	return id, failure(err)
}
