package workeridentity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"cloud.google.com/go/compute/metadata"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
)

// Provider is where a worker obtains its identity's token, as its pool
// declares.
type Provider string

const (
	AzureManaged             Provider = "AZURE_MANAGED_IDENTITY"
	GCPServiceAccount        Provider = "GCP_SERVICE_ACCOUNT"
	AWSRole                  Provider = "AWS_IAM_ROLE"
	KubernetesServiceAccount Provider = "KUBERNETES_SERVICE_ACCOUNT"
)

// Source answers a token of the worker's own identity whose aud is
// audience.
type Source interface {
	Token(ctx context.Context, audience string) (string, error)
}

// Sources are the Source of each provider.
type Sources map[Provider]Source

// ErrProvider is a provider no Source answers for.
var ErrProvider = errors.New("the worker has no source of its identity's token for the provider")

// ErrEmpty is a source that answered no token.
var ErrEmpty = errors.New("the worker's identity answered an empty token")

// New answers Azure, which calls its platform through client, the azcore
// default when nil; Google Cloud, through the metadata package's own client,
// which reaches the metadata server directly, past any proxy the
// environment names; AWS, through the AWS SDK's own client; and
// Kubernetes, which reads the Pod's projected token.
func New(client *http.Client) Sources {
	return Sources{
		AzureManaged: NewAzure(client), GCPServiceAccount: NewGCP(nil), AWSRole: NewAWS(),
		KubernetesServiceAccount: Kubernetes{},
	}
}

// Token answers a token of p's source for audience.
func (s Sources) Token(ctx context.Context, p Provider, audience string) (string, error) {
	src, ok := s[p]
	if !ok {
		return "", fmt.Errorf("%w %s", ErrProvider, p)
	}
	tok, err := src.Token(ctx, audience)
	if err != nil {
		return "", err //nolint:wrapcheck // each source names its platform
	}
	if tok == "" {
		return "", ErrEmpty
	}
	return tok, nil
}

// The environment that selects Azure's credential: the projected token
// AKS workload identity mounts, which is also the Kubernetes source's, and
// the client ID of a user-assigned managed identity.
const (
	federatedTokenFile = "AZURE_FEDERATED_TOKEN_FILE" //nolint:gosec // a variable's name, not a credential
	clientID           = "AZURE_CLIENT_ID"
)

// Azure is the managed identity of the worker's Azure host. Its
// credential is made on first use, from the environment then, and kept,
// so azidentity's token cache lasts across runs; a failure to make it is
// not kept.
type Azure struct {
	opts azcore.ClientOptions

	mu   sync.Mutex
	cred azcore.TokenCredential
}

// NewAzure answers the Azure source, which calls through client, the
// azcore default when nil.
func NewAzure(client *http.Client) *Azure {
	a := &Azure{}
	if client != nil {
		a.opts.Transport = client
	}
	return a
}

// Token asks the host's managed identity for a token of the scope
// audience/.default.
func (a *Azure) Token(ctx context.Context, audience string) (string, error) {
	cred, err := a.credential()
	if err != nil {
		return "", fmt.Errorf("the Azure managed identity: %w", err)
	}
	tok, err := cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{audience + "/.default"}})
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
			ClientOptions: a.opts, DisableInstanceDiscovery: os.Getenv("AZURE_AUTHORITY_HOST") != "",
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

// GCP is the service account of the worker's Google Cloud host, as
// its metadata server answers it.
type GCP struct {
	md *metadata.Client
}

// NewGCP answers the GCP source, which reads the metadata server
// through client, the metadata package's default when nil.
func NewGCP(client *http.Client) *GCP {
	return &GCP{md: metadata.NewClient(client)}
}

// Token asks the metadata server for an ID token of the default service
// account whose aud is audience, in the full format, which names the
// account's unique ID as sub.
func (g *GCP) Token(ctx context.Context, audience string) (string, error) {
	q := url.Values{"audience": {audience}, "format": {"full"}}
	tok, err := g.md.GetWithContext(ctx, "instance/service-accounts/default/identity?"+q.Encode())
	if err != nil {
		return "", fmt.Errorf("the Google Cloud metadata server: %w", err)
	}
	return strings.TrimSpace(tok), nil
}
