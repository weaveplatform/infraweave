package cloudauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workeridentity"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// OIDCToken is the variable a run receives its worker's identity token
// in, which the azurerm provider and the Azure CLI present to Entra ID as
// the client assertion when ARM_USE_OIDC is true.
const OIDCToken = "ARM_OIDC_TOKEN" //nolint:gosec // an environment variable's name, not a credential

// TokenExchangeAudience is the audience of the token a worker presents as
// an application's client assertion, the one Entra ID's federated
// identity credentials for a worker's identity name.
const TokenExchangeAudience = "api://AzureADTokenExchange" //nolint:gosec // an audience, not a credential

// authorityHost is the variable that names the Entra authority the
// exchange calls, as azidentity reads it. An authority it names is used
// as it is, with no instance discovery, which would ask the public
// cloud's authority about it.
const authorityHost = "AZURE_AUTHORITY_HOST"

// armScope is the scope the exchange asks a token for, Azure Resource
// Manager's, which every Entra application may request once its tenant
// has consented.
const armScope = "https://management.azure.com/.default"

// AzureFailed is an exchange that failed: Integration names the Azure
// integration and Reason what failed, never holding a token. Code is
// Entra's AADSTS code when it answered one.
type AzureFailed struct {
	Integration string
	Code        string
	Reason      string
	Err         error
}

func (f *AzureFailed) Error() string {
	return fmt.Sprintf("Azure integration %s could not exchange the worker's identity: %s", f.Integration, f.Reason)
}

func (f *AzureFailed) Unwrap() error { return f.Err }

// Exchanger exchanges a worker's own identity for an Azure integration's
// Entra token. Its zero value is not usable; NewExchanger returns one.
type Exchanger struct {
	identities workeridentity.Sources
	opts       azcore.ClientOptions
	// wait waits d, or answers an error once ctx ends.
	wait func(ctx context.Context, d time.Duration) error
}

// NewExchanger returns an Exchanger over identities that calls Entra ID
// through client, the azcore default when nil, at AZURE_AUTHORITY_HOST,
// as azidentity reads it, else the public cloud's authority.
func NewExchanger(identities workeridentity.Sources, client *http.Client) *Exchanger {
	e := &Exchanger{identities: identities, wait: pause}
	if client != nil {
		e.opts.Transport = client
	}
	return e
}

// Exchange obtains a token of the worker's identity from the provider x
// names, for TokenExchangeAudience, and presents it to Entra ID as the
// client assertion of x's application in x's tenant, which Entra accepts
// when a federated identity credential of the application trusts the
// identity. The token Entra issues is dropped: the run receives the
// worker's identity token itself, by the name OIDCToken, to present as
// the azurerm provider does. A refusal that replication may explain is retried after
// azureRetryWaits. A failure is an *AzureFailed: the identity answered no
// token, or Entra refused it with an AADSTS code, or gave no answer.
//
// ref: decision 0006 § "Azure integration credentials"
func (e *Exchanger) Exchange(ctx context.Context, x wire.RunSpecAzureExchange) (map[string]string, error) {
	provider := workeridentity.Provider(x.IdentityProvider)
	tok, err := e.identities.Token(ctx, provider, TokenExchangeAudience)
	if err != nil {
		return nil, &AzureFailed{
			Integration: x.Integration, Err: err,
			Reason: noToken(provider, err),
		}
	}
	cred, err := azidentity.NewClientAssertionCredential(x.TenantId, x.ClientId,
		func(context.Context) (string, error) { return tok, nil },
		&azidentity.ClientAssertionCredentialOptions{
			ClientOptions: e.opts, DisableInstanceDiscovery: os.Getenv(authorityHost) != "",
		})
	if err != nil {
		return nil, &AzureFailed{
			Integration: x.Integration, Err: err,
			Reason: "the tenant or application ID cannot be used with Entra ID.",
		}
	}
	if refusal := e.signIn(ctx, x, cred); refusal != nil {
		return nil, refusal
	}
	return map[string]string{OIDCToken: tok}, nil
}

// azureRetryWaits are the waits before each retry of a sign-in Entra ID
// refuses as it refuses one whose federated credential or service
// principal it has yet to replicate: 30 seconds in all, which is how much
// later a refusal that is no replication delay fails its run. Microsoft
// puts the delay at a few seconds, or minutes where a cache holds the old
// data, and asks for retries. The waits double, since Entra answers
// AADSTS50196 to a client that repeats a request in a loop.
//
// ref: https://learn.microsoft.com/en-us/entra/workload-id/workload-identity-federation-considerations § "Time for federated credential changes to propagate"
// ref: https://learn.microsoft.com/en-us/azure/aks/workload-identity-deploy-cluster § "Create the federated identity credential"
var azureRetryWaits = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}

// unreplicated are the codes Entra ID answers while the replica it asks
// does not hold an object the sign-in needs: no matching federated
// credential, in general, for the issuer and for the subject; no
// federated credential at all, as before an application's first; and no
// service principal in the tenant, as just after its consent. Each also
// means that the object was never created. AADSTS700212 is not one: a
// credential for the issuer and the subject is there, with another
// audience.
//
// ref: https://learn.microsoft.com/en-us/entra/workload-id/workload-identity-federation-considerations § "Time for federated credential changes to propagate"
// ref: https://learn.microsoft.com/en-us/entra/architecture/architecture § "Data consistency"
// ref: https://login.microsoftonline.com/error
var unreplicated = []string{"AADSTS70021", "AADSTS700211", "AADSTS700213", "AADSTS70025", "AADSTS7000229"}

// replicating reports whether f may be Entra ID not having replicated what
// the sign-in needs yet.
func replicating(f *AzureFailed) bool { return slices.Contains(unreplicated, f.Code) }

// signIn has cred obtain x's application a token, retrying a refusal
// replication may explain after each of azureRetryWaits. It answers the
// last refusal, and the one before when ctx ends the retry.
func (e *Exchanger) signIn(ctx context.Context, x wire.RunSpecAzureExchange, cred azcore.TokenCredential) error {
	var last *AzureFailed
	for n := 0; ; n++ {
		_, err := cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{armScope}})
		if err == nil {
			return nil
		}
		if last != nil && ctx.Err() != nil {
			return last
		}
		last = refused(x, err)
		if !replicating(last) || n == len(azureRetryWaits) || e.wait(ctx, azureRetryWaits[n]) != nil {
			return last
		}
	}
}

// pause waits d, or until ctx ends.
func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx) //nolint:wrapcheck // the caller answers the refusal it waited out
	case <-t.C:
		return nil
	}
}

// noToken is the reason of an exchange whose identity of provider p
// answered no token but err. A Kubernetes source's error is about the
// Pod's own file and says what its deployment lacks; another's may quote a
// platform's whole response, so the reason leaves it out.
func noToken(p workeridentity.Provider, err error) string {
	reason := fmt.Sprintf("the worker's %s identity answered no token", p)
	if p == workeridentity.KubernetesServiceAccount {
		reason += ": " + err.Error()
	}
	return reason + "."
}

// ErrRefused is what an *AzureFailed of an exchange Entra refused or did
// not answer unwraps to, in place of azidentity's error, whose text
// quotes the whole response.
var ErrRefused = errors.New("entra refused the exchange")

// aadsts is an AADSTS code at the start of an error description.
var aadsts = regexp.MustCompile(`AADSTS\d+`)

// federatedAssertion is Entra's refusal of a token that was itself
// obtained with a federated identity credential, as a managed identity's
// is on AKS.
const federatedAssertion = "AADSTS700231"

// useServiceAccount tells the owner of a pool on AKS which identity Entra
// accepts from it.
const useServiceAccount = " The workers of a pool on AKS hold no managed identity Entra ID accepts here: " +
	"declare the pool's identity as KUBERNETES_SERVICE_ACCOUNT, with the cluster's OIDC issuer and the service account's subject."

// refused is err, Entra's answer to an exchange of x, as an *AzureFailed
// naming the AADSTS code Entra answered, from its error_codes or the
// start of its error_description, and Entra's description, and pointing a
// managed identity on AKS at the identity to declare instead.
func refused(x wire.RunSpecAzureExchange, err error) *AzureFailed {
	f := &AzureFailed{
		Integration: x.Integration, Err: ErrRefused,
		Reason: "Entra ID gave no answer.",
	}
	var ae *azidentity.AuthenticationFailedError
	if !errors.As(err, &ae) || ae.RawResponse == nil {
		return f
	}
	body, rerr := runtime.Payload(ae.RawResponse)
	var answer struct {
		Codes       []int  `json:"error_codes"`       //nolint:tagliatelle // Entra's spelling
		Description string `json:"error_description"` //nolint:tagliatelle // as above
	}
	switch {
	case rerr != nil || json.Unmarshal(body, &answer) != nil:
		f.Reason = "Entra ID answered " + strconv.Itoa(ae.RawResponse.StatusCode) + " without an error."
	case len(answer.Codes) > 0:
		f.Code = "AADSTS" + strconv.Itoa(answer.Codes[0])
	default:
		f.Code = aadsts.FindString(answer.Description)
	}
	if f.Code != "" {
		f.Reason = "Entra ID refused it: " + kernel.Refusal(f.Code, answer.Description) + "."
		if f.Code == federatedAssertion && workeridentity.Provider(x.IdentityProvider) == workeridentity.AzureManaged {
			f.Reason += useServiceAccount
		}
	} else if rerr == nil && json.Valid(body) {
		f.Reason = "Entra ID refused it with " + kernel.Refusal(strconv.Itoa(ae.RawResponse.StatusCode), answer.Description) + "."
	}
	return f
}
