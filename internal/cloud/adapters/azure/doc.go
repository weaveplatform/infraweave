// Package azure is the server's Microsoft Graph client for Azure
// integrations: Client creates a dedicated multi-tenant Entra application
// for an integration, which asks Graph's delegated User.Read so a
// customer's admin has a permission to consent to, and deletes it again.
// It authenticates as the operator's registered application, cloud.azure
// in Settings, through azidentity's default credential chain, or through
// its client assertion credential with a token for
// api://AzureADTokenExchange from hostidentity, which a federated
// identity credential of the application trusts: with
// cloud.azure.identity gcp a Google ID token of the host's service
// account, with aws a JWT of the host's IAM role from
// sts:GetWebIdentityToken, at Options.AWS's STS, with azure a token of
// the host's managed identity or AKS workload identity, Options.Azure,
// whose AZURE_CLIENT_ID then names that identity rather than the
// application, and with platform the server's own assertion,
// Options.Platform, which the access domain signs with the federation
// key. However the server is hosted it signs in as the operator's
// application, which therefore owns every application it creates. Entra refusing that
// sign-in is a *GraphError that wraps ErrSignIn with Entra's status and
// AADSTS code, and Graph is not called. Graph's
// throttling, its server errors and the 404s of an object it has not yet
// replicated are retried with backoff, honouring Retry-After, within the
// call's deadline; what is left is a *GraphError. A create that fails in
// a way Graph may have answered after writing the application looks the
// application up by its display name before it posts again, adopting
// one, failing on more than one and deleting what it finds when it fails,
// so a retry leaves no application behind. AddPassword and
// RemovePassword add and remove an application's passwords, Passwords
// lists them, and FederatedCredentials, AddFederatedCredential and
// DeleteFederatedCredential keep its federated identity credentials; a
// removal of one gone, or an add Graph refuses because a retry made it
// already, is checked against the listing and taken as done.
// ServicePrincipal signs in to a customer's tenant as an integration's
// application with its secret and reads its service principal there.
// Applications is the client as the service's integration.Applications, its
// failures as *integration.GraphFailure.
//
// ref: report 12 § "3.1 Behaviour"
// ref: decision 0021 "Vendor-bound operations"
// ref: decision 0020 § "Hosting across AWS and Azure"
//
// # Input and output
//
// Each call is HTTPS requests to Graph, or Settings.GraphEndpoint, with a
// token from Entra's authority, or Settings.AuthorityHost, which the
// default chain obtains from the AZURE_* environment, a workload
// identity's federated token file or a managed identity, or that the
// host's or the platform's assertion signs in for. Settings.CAFile
// adds roots both are trusted with. Errors name the operation, Graph's
// status and error code, never a credential, and nothing is logged.
//
// # Dependencies
//
// It imports azcore, azidentity and the domain's core and hostidentity
// packages. The cloud domain constructs it; its tests call the entrafake
// Entra and Graph, the identityfake metadata server and the awsfake STS.
package azure
