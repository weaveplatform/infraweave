package ciidentity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Identity is one cloud principal of a capability profile file, each of
// whose fields names the variable that holds its identifier.
type Identity = capabilityprofile.Identity

// The audiences each cloud's token exchange accepts a GitHub token for.
// GCP's is its workload identity provider's resource name behind
// GCPAudiencePrefix.
const (
	AWSAudience       = "sts.amazonaws.com"
	AzureAudience     = "api://AzureADTokenExchange"
	GCPAudiencePrefix = "https://iam.googleapis.com/"
)

// The files SignIn writes into its directory.
const (
	AWSTokenFile       = "aws.jwt"
	AzureTokenFile     = "azure.jwt"
	GCPTokenFile       = "gcp.jwt"
	GCPCredentialsFile = "gcp-credentials.json"
)

// AzureCredential is the one credential of azidentity's default chain a
// signed-in Azure run selects through AZURE_TOKEN_CREDENTIALS: the chain's
// managed identity probe would otherwise wait for an endpoint the runner
// does not have.
const AzureCredential = "WorkloadIdentityCredential"

// SessionPrefix starts the AWS session name of each sign-in, which the
// role's CloudTrail records name.
const SessionPrefix = "infraweave-lab-"

// ErrSignIn is returned for an identity SignIn cannot sign in as.
var ErrSignIn = errors.New("sign in")

// ambient are the variables through which a cloud SDK finds credentials
// or a sign-in on its own, which Clean removes.
var ambient = []string{
	"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE",
	"AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "AZURE_TENANT_ID", "AZURE_FEDERATED_TOKEN_FILE",
	"GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE",
}

// Clean returns environ without the variables that carry a cloud
// credential or point a cloud SDK at one, so one identity's sign-in never
// reaches the next identity's tests and no credential of the job's own
// reaches any.
func Clean(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(ambient, k)
	})
}

// SignIn signs in as id for a cloud SDK in a child process: it asks the
// token endpoint for a token of id's cloud's audience, writes it into dir,
// created readable by its owner alone, and returns the variables, as
// KEY=value, that point the SDK at it. lookup returns the value of each
// variable id names.
func (s Source) SignIn(ctx context.Context, dir string, id Identity, lookup func(string) string) ([]string, error) {
	cloud := id.Cloud()
	if cloud == "" {
		return nil, fmt.Errorf("%w as %s: the identity names no single cloud", ErrSignIn, id.Name)
	}
	values := map[string]string{}
	for _, name := range id.Variables() {
		if values[name] = lookup(name); values[name] == "" {
			return nil, fmt.Errorf("%w as %s: %s is not set", ErrSignIn, id.Name, name)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("%w as %s: %w", ErrSignIn, id.Name, err)
	}
	write := func(audience, file string) (string, error) {
		token, err := s.Token(ctx, audience)
		if err != nil {
			return "", fmt.Errorf("%w as %s: %w", ErrSignIn, id.Name, err)
		}
		path := filepath.Join(dir, file)
		if err := WriteFile(path, token); err != nil {
			return "", fmt.Errorf("%w as %s: %w", ErrSignIn, id.Name, err)
		}
		return path, nil
	}
	switch cloud {
	case "aws":
		file, err := write(AWSAudience, AWSTokenFile)
		if err != nil {
			return nil, err
		}
		return []string{
			"AWS_WEB_IDENTITY_TOKEN_FILE=" + file, "AWS_ROLE_ARN=" + values[id.AWS.Role], "AWS_REGION=" + values[id.AWS.Region],
			"AWS_ROLE_SESSION_NAME=" + SessionPrefix + id.Name,
		}, nil
	case "azure":
		file, err := write(AzureAudience, AzureTokenFile)
		if err != nil {
			return nil, err
		}
		return []string{
			"AZURE_FEDERATED_TOKEN_FILE=" + file, "AZURE_CLIENT_ID=" + values[id.Azure.ClientID], "AZURE_TENANT_ID=" + values[id.Azure.TenantID],
			"AZURE_SUBSCRIPTION_ID=" + values[id.Azure.SubscriptionID], "AZURE_TOKEN_CREDENTIALS=" + AzureCredential,
		}, nil
	default:
		return signInGCP(dir, id, values, write)
	}
}

// signInGCP writes the external account credentials file through which
// the GCP client libraries exchange the token file's token at the workload
// identity provider and impersonate the service account.
func signInGCP(dir string, id Identity, values map[string]string, write func(string, string) (string, error)) ([]string, error) {
	provider := values[id.GCP.WorkloadIdentityProvider]
	file, err := write(GCPAudiencePrefix+provider, GCPTokenFile)
	if err != nil {
		return nil, err
	}
	// The file holds endpoints and the token file's path, never a credential.
	raw, err := json.MarshalIndent(ExternalAccount{ //nolint:gosec // G101 reads the token URL as a credential
		Type:             "external_account",
		Audience:         "//iam.googleapis.com/" + provider,
		SubjectTokenType: "urn:ietf:params:oauth:token-type:jwt",
		TokenURL:         "https://sts.googleapis.com/v1/token",
		ServiceAccountImpersonationURL: "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" +
			values[id.GCP.ServiceAccount] + ":generateAccessToken",
		CredentialSource: CredentialSource{File: file, Format: CredentialFormat{Type: "text"}},
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("%w as %s: %w", ErrSignIn, id.Name, err)
	}
	credentials := filepath.Join(dir, GCPCredentialsFile)
	if err := WriteFile(credentials, string(raw)+"\n"); err != nil {
		return nil, fmt.Errorf("%w as %s: %w", ErrSignIn, id.Name, err)
	}
	return []string{"GOOGLE_APPLICATION_CREDENTIALS=" + credentials}, nil
}

// ExternalAccount is a GCP external account credentials file whose
// subject token is a file's text.
type ExternalAccount struct {
	Type                           string           `json:"type"`
	Audience                       string           `json:"audience"`
	SubjectTokenType               string           `json:"subject_token_type"`                //nolint:tagliatelle // the external account file's spelling
	TokenURL                       string           `json:"token_url"`                         //nolint:tagliatelle // the external account file's spelling
	ServiceAccountImpersonationURL string           `json:"service_account_impersonation_url"` //nolint:tagliatelle // the external account file's spelling
	CredentialSource               CredentialSource `json:"credential_source"`                 //nolint:tagliatelle // the external account file's spelling
}

// CredentialSource is where an external account reads its subject token.
type CredentialSource struct {
	File   string           `json:"file"`
	Format CredentialFormat `json:"format"`
}

// CredentialFormat is how the subject token's file holds it.
type CredentialFormat struct {
	Type string `json:"type"`
}
