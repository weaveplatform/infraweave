// Package scimserver is the access domain's SCIM v2 service provider: it
// serves an identity provider's provisioning of an organization's members
// and groups at accessapi.SCIMBaseURL through github.com/elimity-com/scim,
// over the scim core's Provisioner. New serves /Users and /Groups, each
// with GET, POST, PUT, PATCH, DELETE and POST /.search, the root's GET
// and POST /.search across both, and /Schemas, /ServiceProviderConfig and
// /ResourceTypes. Its ServiceProviderConfig serves PATCH and filtering, at
// most MaxResults resources a page by startIndex and count, and no bulk,
// sort or ETags; its one authentication scheme is the OAuth bearer token
// the token endpoint's client credentials grant issues, and it carries no
// documentationUri the library would write as "". The discovery endpoints
// answer GET alone and refuse any other method with 405. A User is the core
// schema with the enterprise extension, whose attributes are accepted and
// not kept. Every answer's resources are narrowed to the attributes a
// request's attributes or excludedAttributes name, in the query or a
// search's body, always keeping id and schemas.
//
// Before the library reads a request, New resolves the principal's SCIM
// client to its scope, checks a body is application/scim+json or
// application/json, and reads Entra ID's shapes through scim.Normalise. A
// filter is read as the core's: attr eq "value" on userName, externalId,
// displayName and id, and on groups members[value eq "value"]; any other
// is 400 invalidFilter, as is a PATCH path's filter other than eq. Every
// refusal is a SCIM error of RFC 7644 § 3.12 in application/scim+json: 401
// with a bearer challenge for a missing or refused token, 403 for an
// organization whose tier lacks SCIM, 404 for an unknown resource, 409
// uniqueness for a userName, subject or displayName in use, 409 for a
// resource that kept changing, 400 invalidValue, mutability or
// invalidSyntax for a body the core or the library refuses, including the
// removal of a required attribute (mutability) and both attributes and
// excludedAttributes on one request (invalidSyntax), 413 for a
// body past the server's bound, 415 for other media, and 500, logged, for
// anything else. Authenticator admits a SCIM client's token alone, and
// answers 503 when the sessions cannot be read.
//
// ref: RFC 7643; RFC 7644
// ref: decision 0006 § "Human login"
//
// # Input and output
//
// HTTP requests below accessapi.SCIMBaseURL, whose bodies it reads whole
// within the server's body bound, and their SCIM answers. It logs the
// errors it answers 500 for through the logger New is given.
//
// # Dependencies
//
// It imports github.com/elimity-com/scim and
// github.com/scim2/filter-parser/v2, accessapi, internal/kernel,
// platform/httpkit/middleware/ratelimit for the client's address, and the
// access domain's authn, port, scim and token packages. Only the access
// domain's assembly imports it.
package scimserver
