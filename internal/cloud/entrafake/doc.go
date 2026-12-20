// Package entrafake is Microsoft Entra ID, the Microsoft Graph
// application routes and Azure Storage's Get Blob for tests. An application created through Graph
// gains passwords through addPassword and removePassword, and federated
// identity credentials, which Graph's names identify; Consent makes it
// known in a customer's tenant with a service principal, after which the
// token endpoint accepts it there with a current password that has not
// reached its endDateTime on the fake's clock, or with an assertion its
// federated credentials match, and the servicePrincipals listing answers
// that service principal to a token of that tenant. The owned-objects
// listing of the service principal an appId names answers the
// applications that client created, or AddOwned gave it, OwnedPage at a
// time with an @odata.nextLink, as Graph pages them. Fake holds the tenants' registered clients,
// each with a client secret or a federated assertion it accepts, or the
// federated identity credentials a run's OIDC federation token matches,
// and the applications created through Graph. It answers a tenant's OpenID
// discovery document and its token endpoint's client credentials grant as
// Entra does, so azidentity's own credentials are what call it, and
// POST, GET and DELETE of /v1.0/applications as Graph does, and the
// listing a displayName eq filter selects, for a bearer token it issued.
// A client assertion of a client with federated credentials is matched
// as Entra does: a credential whose issuer is the assertion's iss
// exactly, a signature, alg, exp and nbf that verify against that
// issuer's discovery document and JWKS, a credential whose subject is
// its sub exactly, and the credential's one audience in its aud, so a
// run needs one credential per subject its template renders. It records
// every call with the client, the grant and the answer's status, and an
// assertion's claims, whether they verified, and the credential it
// matched or the refusal it met. FailNext makes the next Graph requests answer 500, or 503 or 429
// with Retry-After, or create the application and then answer 500, as a
// Graph that fails after its write does, and DelayReplication makes each application
// created afterwards answer 404 to its first reads and deletes, as Graph's
// replication delay does, so a client's retries are tested without the
// real service. FailTokens fails token requests with a server error,
// 503 or 429 with Retry-After, a body that is not JSON or no answer at
// all, and FailNext takes the last two for Graph requests too.
// AddBlob registers an Azure Storage blob that only the storage tokens
// of the clients holding Storage Blob Data Reader on its container read,
// so a run proves which client its token was issued to by the content it
// read. GrantBlob gives a client that role on a registered blob's
// container, standing in for an administrator's grant at run time.
//
// # Input and output
//
// It serves GET /{tenant}/v2.0/.well-known/openid-configuration, POST
// /{tenant}/oauth2/v2.0/token with a form body, and POST and GET
// /v1.0/applications, GET and DELETE /v1.0/applications/{id}, POST
// /v1.0/applications/{id}/addPassword and removePassword, GET and POST
// /v1.0/applications/{id}/federatedIdentityCredentials, DELETE
// /v1.0/applications/{id}/federatedIdentityCredentials/{name} and GET
// /v1.0/servicePrincipals and GET
// /v1.0/servicePrincipals(appId='<id>')/ownedObjects/microsoft.graph.application
// with a JSON body, and GET
// /blob/{container}/{name}, Get Blob; the GET of
// /v1.0/applications takes $filter=displayName eq '<name>' alone, and
// answers 400 Request_UnsupportedQuery to any other filter, as the
// servicePrincipals listing does for any filter but appId eq '<id>'. A
// password refused answers AADSTS7000215, or AADSTS7000222 once it has
// expired; removing a password the application lacks answers 400
// Request_BadRequest, and a federated credential whose name, or whose
// issuer and subject, another holds answers 409
// Request_MultipleObjectsWithSameKeyValue, one past an application's
// twentieth 400 Request_BadRequest.
// An unknown client or a wrong secret or assertion answers 401
// invalid_client, a federated assertion with the AADSTS code of the
// check it fails and never the assertion itself; a Graph request without one of its tokens answers 401
// InvalidAuthenticationToken; an application without a display name or
// with another sign-in audience than Graph's answers 400 Request_BadRequest;
// an unknown application answers 404 Request_ResourceNotFound. Get Blob
// answers Azure Storage's XML errors: 400 MissingRequiredHeader without
// x-ms-version, 401 NoAuthenticationInformation without a bearer token
// and InvalidAuthenticationInfo for one not issued for
// https://storage.azure.com/.default, 404 BlobNotFound and 403
// AuthorizationPermissionMismatch for a client that reads no container
// of it. Start
// serves it over TLS on a loopback port, since azidentity reaches an
// authority over https alone, and answers the certificate to trust.
//
// # Dependencies
//
// It imports chi, github.com/google/uuid, and the cloud domain's federationtest for
// an assertion's verification; SetIssuerClient is the client it discovers
// issuers through, and SetClock the time it checks their tokens at. The azure client's tests and the
// acceptance suite construct it.
package entrafake
