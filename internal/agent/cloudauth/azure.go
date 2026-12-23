package cloudauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"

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
}

// NewExchanger returns an Exchanger over identities that calls Entra ID
// through client, the azcore default when nil, at AZURE_AUTHORITY_HOST,
// as azidentity reads it, else the public cloud's authority.
func NewExchanger(identities workeridentity.Sources, client *http.Client) *Exchanger {
	e := &Exchanger{identities: identities}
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
// the azurerm provider does. A failure is an *AzureFailed: the identity
// answered no token, or Entra refused it with an AADSTS code, or gave no
// answer.
//
// ref: decision 0006 § "Azure integration credentials"
func (e *Exchanger) Exchange(ctx context.Context, x wire.RunSpecAzureExchange) (map[string]string, error) {
	provider := workeridentity.Provider(x.IdentityProvider)
	tok, err := e.identities.Token(ctx, provider, TokenExchangeAudience)
	if err != nil {
		return nil, &AzureFailed{
			Integration: x.Integration, Err: err,
			Reason: fmt.Sprintf("the worker's %s identity answered no token.", provider),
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
	if _, err := cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{armScope}}); err != nil {
		return nil, refused(x, err)
	}
	return map[string]string{OIDCToken: tok}, nil
}

// ErrRefused is what an *AzureFailed of an exchange Entra refused or did
// not answer unwraps to, in place of azidentity's error, whose text
// quotes the whole response.
var ErrRefused = errors.New("entra refused the exchange")

// aadsts is an AADSTS code at the start of an error description.
var aadsts = regexp.MustCompile(`AADSTS\d+`)

// refused is err, Entra's answer to an exchange of x, as an *AzureFailed
// naming the AADSTS code Entra answered, from its error_codes or the
// start of its error_description, and Entra's description.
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
	} else if rerr == nil && json.Valid(body) {
		f.Reason = "Entra ID refused it with " + kernel.Refusal(strconv.Itoa(ae.RawResponse.StatusCode), answer.Description) + "."
	}
	return f
}
