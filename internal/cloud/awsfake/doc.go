// Package awsfake is AWS STS, and Systems Manager's GetParameter, for tests: Fake holds the callers it knows by
// access key ID and the roles they assume, each with the accounts and
// principals its trust policy names, an sts:ExternalId condition matched
// as StringLike matches, and a maximum session duration, and the IAM OIDC
// providers and web identity trust policies a run's OIDC federation token
// assumes a role through. It answers AssumeRole, AssumeRoleWithWebIdentity
// and GetCallerIdentity over the awsQuery protocol as STS does,
// so the SDK's own STS client is what calls it, and records every call
// with its parameters, the region of its signature and its answer, with
// the credentials an AssumeRole issued, which a test compares with what a
// run received. AssumeRoleWithWebIdentity verifies the token as STS
// does: an OIDC provider of the role's account whose URL is the token's
// iss, the signature, alg, exp and nbf against the provider's discovery
// document and JWKS, an aud among the provider's client IDs, and a trust
// policy statement that names the provider and whose StringEquals and
// StringLike conditions on <host>:sub and <host>:aud hold, a * of
// StringLike matching any run of characters, colons among them. A token
// whose https://aws.amazon.com/tags claim sets session tags needs a
// statement that allows sts:TagSession too, and its aws:RequestTag/<key>
// conditions match the tags' values. A token of the issuer
// SetGCPIssuer names is Google's, which STS trusts without an OIDC
// provider: a statement names accounts.google.com, and its conditions on
// accounts.google.com:sub, :aud, the token's azp when it has one, and
// :oaud, its aud, alone decide it. A role's trust that names a role
// admits that role's sessions, and a session of a role that assumes
// another, chaining them, is held to an hour. The call records the token's
// claims, whether they verified, and its principal and transitive tags.
// An IAM OIDC provider of an Entra tenant's v2.0 issuer takes a managed
// identity's tokens as any other provider's: its client IDs decide the
// token's azp, the identity's own client ID, and a trust's oaud condition
// the application the token is for. GetWebIdentityToken is AWS's outbound identity federation:
// once EnableOutboundFederation turns it on for an account, a signed
// caller of that account gets a JWT under the account's issuer, whose
// sub is the ARN of its role, or its own ARN when it is no role's
// session, with the audiences, algorithm, RS256 or ES384, and lifetime
// it asks for, and the call records the audiences and the token.
// AddParameter registers a Systems Manager SecureString parameter that
// only sessions of one role read, and GetParameter answers its value to a
// session of that role signing with the session token STS issued it, as
// an identity policy allowing ssm:GetParameter on that parameter alone
// grants it.
// AddSession registers a host's role session, as an instance profile,
// task role or Pod Identity association holds one, and hands its
// credentials out as the container credentials endpoint does.
// FailNext and FailRole make it answer with a server error, throttling, a
// body that is not XML or no answer at all, so the client's handling of
// each is tested without the real service.
//
// # Input and output
//
// It answers POST / with a form body, or GET / with the same parameters
// in the query. The caller is the access key ID in the SigV4
// Authorization header's credential scope; the signature is not checked,
// and an unknown or missing key answers 403 InvalidClientTokenId. A role
// that does not exist, does not trust the caller or whose external ID
// condition fails answers 403 AccessDenied; a session name or duration
// outside STS's constraints answers 400 ValidationError. A web identity
// needs no signature: a token that is no JWT, of an issuer with no
// provider, that fails verification, whose audience the provider does
// not list or whose session tags break STS's rules (one value each, keys
// to 128 and values to 256 characters, at most 50, transitive keys among
// them) answers 400 InvalidIdentityToken, an expired one 400
// ExpiredTokenException, an issuer it cannot discover 400
// IDPCommunicationError, and a trust policy that admits none of it 403
// AccessDenied; no answer holds the token. GetWebIdentityToken needs a
// known caller, answers 400 ValidationError to no audience or more than
// ten, another algorithm or a lifetime outside a minute to an hour, and
// 403 OutboundWebIdentityFederationDisabledException for an account
// whose federation is off; GET /outbound/<account>/.well-known/openid-configuration
// and /outbound/<account>/jwks serve an enabled account's issuer, and
// 404 any other. A POST to / whose X-Amz-Target is AmazonSSM.GetParameter
// is Systems Manager's JSON protocol, answering every refusal 400 as it
// does: UnrecognizedClientException for an unknown key or a session
// token other than the one issued, AccessDeniedException for another
// principal and ParameterNotFound for an unknown name. GET
// /container-credentials/<access key ID> answers a
// registered session's credentials as JSON, and 404 any other key.
// Issuers are discovered through
// SetIssuerClient's client, and SetClock moves the time tokens expire
// against. Credentials it issues start ASIA and are callers in turn, as
// the assumed role.
//
// # Dependencies
//
// It imports chi, and the cloud domain's federationtest for the token's
// verification. The aws client's tests and the acceptance suite
// construct it.
package awsfake
