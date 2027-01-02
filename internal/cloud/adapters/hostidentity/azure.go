package hostidentity

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/weaveplatform/infraweave/internal/platform/outbound"
)

// The environment that selects Azure's credential: the projected token
// AKS workload identity mounts, the client ID of a user-assigned managed
// identity, and an authority other than the public cloud's.
const (
	federatedTokenFile = "AZURE_FEDERATED_TOKEN_FILE" //nolint:gosec // a variable's name, not a credential
	clientID           = "AZURE_CLIENT_ID"
	authorityHost      = "AZURE_AUTHORITY_HOST"
)

// Azure is the managed identity of the server's Azure host: a virtual
// machine's, App Service's or Container Apps', or AKS workload
// identity's. Its credential is made on first use, from the environment
// then, and kept, so azidentity's token cache lasts across calls; a
// failure to make it is not kept.
type Azure struct {
	opts azcore.ClientOptions

	mu   sync.Mutex
	cred azcore.TokenCredential
}

// NewAzure answers the host's managed identity, reached through client,
// one of its own when nil.
func NewAzure(client *http.Client) *Azure {
	if client == nil {
		return &Azure{opts: azcore.ClientOptions{Transport: outbound.Wrap(outbound.Azure, nil)}}
	}
	return &Azure{opts: azcore.ClientOptions{Transport: outbound.Wrap(outbound.Azure, client)}}
}

// Token asks the managed identity for a token of the scope
// audience/.default. Entra ID issues it for the application that
// audience names, its client ID or one of its identifier URIs, and its
// aud is that application's client ID when the application accepts v2.0
// tokens, as the deployment pins it, so the issuer is
// https://login.microsoftonline.com/{tenant}/v2.0 and the subject the
// identity's object ID.
func (a *Azure) Token(ctx context.Context, audience string) (string, error) {
	cred, err := a.credential()
	if err != nil {
		return "", fmt.Errorf("the Azure managed identity: %w", err)
	}
	scope := strings.TrimSuffix(audience, "/") + "/.default"
	tok, err := cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{scope}})
	if err != nil {
		return "", fmt.Errorf("the Azure managed identity: %w", err)
	}
	return tok.Token, nil
}

func (a *Azure) credential() (azcore.TokenCredential, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cred != nil {
		return a.cred, nil
	}
	var (
		cred azcore.TokenCredential
		err  error
	)
	if os.Getenv(federatedTokenFile) != "" {
		// An authority the environment names is used as it is, with no
		// instance discovery, which would ask the public cloud's authority.
		cred, err = azidentity.NewWorkloadIdentityCredential(&azidentity.WorkloadIdentityCredentialOptions{
			ClientOptions: a.opts, DisableInstanceDiscovery: os.Getenv(authorityHost) != "",
		})
	} else {
		o := &azidentity.ManagedIdentityCredentialOptions{ClientOptions: a.opts}
		if id := os.Getenv(clientID); id != "" {
			o.ID = azidentity.ClientID(id)
		}
		cred, err = azidentity.NewManagedIdentityCredential(o)
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // Token names the source
	}
	a.cred = cred
	return cred, nil
}
