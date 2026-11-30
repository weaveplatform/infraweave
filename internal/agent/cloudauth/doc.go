// Package cloudauth assumes, on the worker, the AWS roles a run's
// specification names in its cloudAssumptions, so the server never holds
// the credentials and a session may last up to 12 hours.
//
// Assumer.Assume takes each assumption in order. One that assumes with
// WORKER_CREDENTIALS calls sts:AssumeRole as the launcher's own AWS
// identity, from the AWS SDK's default chain (the environment, shared
// files, EKS Pod Identity, IRSA or the instance role), with the role ARN,
// the external ID, the RoleSessionName, DurationSeconds and, when the
// integration tags its sessions, the session tags. One that assumes with
// RUN_TOKEN calls sts:AssumeRoleWithWebIdentity, unsigned, with the
// phase's OIDC federation token in place of an identity, and passes
// neither the external ID nor tags, which that call does not take. The
// assumption's region picks the regional STS endpoint, else the SDK's
// region, else us-east-1; AWS_ENDPOINT_URL_STS, as the SDK reads it,
// points every call elsewhere. The SDK's configuration is loaded on first
// use and kept once it loads.
//
// A failure names the integration, its role and what failed: STS's
// AccessDenied with the trust text the server's own assumption gives,
// another STS error code, STS giving no answer before the context ends, a
// launcher identity with no credentials, or a RUN_TOKEN assumption for a
// phase without a federation token. It never holds a credential, and
// leaves out STS's message, which names principals.
//
// ref: decision 0006 § "AWS external ID and session name"
// ref: decision 0008 § "The launcher and the runner"
// ref: report 12 § "2.4 Assume role on worker"
//
// # Input and output
//
// It takes the specification's assumptions and the phase's federation
// token, calls AWS STS over HTTPS, and answers AWS_ACCESS_KEY_ID,
// AWS_SECRET_ACCESS_KEY, AWS_SECURITY_TOKEN and AWS_SESSION_TOKEN of the
// last assumption, by name. It reads the AWS SDK's environment and shared
// configuration files, and the credentials its default chain reaches.
//
// # Dependencies
//
// It imports the AWS SDK for Go v2's config and STS client, smithy-go
// for STS's error codes, and internal/agent/wire for the assumptions; no
// server package. internal/agent/launcher calls it while it prepares a
// run, in the standalone launcher and in each worker controller slot.
package cloudauth
