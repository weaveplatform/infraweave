// Package cloudhttp is the cloud domain's partial of the API's strict server:
// the AWS and Azure integration operations of the Cloud Integrations tag,
// with the Azure consent statements, the attachable integrations of a
// space and of a stack, the installation's AWS account, and a stack's
// legacy AWS role and Google Cloud integration. Server answers each
// integration with its attachments, stored and computed, and maps the
// service's refusals to the problem register: a hidden or missing entity
// is not-found, a second read or write attachment invalid-state, a server
// without AWS credentials, cloud.azure, or cloud.gcp.project for a
// server-minted Google Cloud integration installation-unsupported, an
// STS outage or a Google Cloud refusal upstream-error and a Microsoft
// Graph failure service-unavailable. An Azure integration's view carries
// its admin consent URL, and a Google Cloud integration's its mode and,
// when its worker generates the token, the customer's provider. A list's
// cursor is the last name of the page before. An AWS integration counts its
// open notifications through what BindNotificationCounts binds. OperatorServer is the
// domain's partial of the operator API's strict server: an
// organization's accounts, each with its stacks and its AWS, Azure and
// Google Cloud integrations, a page of accounts at a time, and the
// deletion of each through the stacks domain's delete and the service's
// own, acting as the operator in the account that holds it.
//
// # Input and output
//
// None beyond the requests the generated server decodes and the
// responses it encodes.
//
// # Dependencies
//
// It imports the domain's core package, the access and stacks api
// packages, internal/kernel, platform/gen/api and platform/gen/operator,
// and platform/httpkit's page, problem and strict packages.
package cloudhttp
