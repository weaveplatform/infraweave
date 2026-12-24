// Package cloudauth assumes, on the worker, the AWS roles a run's
// specification names in its cloudAssumptions, so the server never holds
// the credentials and a session may last up to 12 hours, and makes the
// Entra exchange its azureExchange names with the worker's own identity,
// and the Google Cloud exchange its gcpExchange names the same way.
//
// Assumer.Assume takes each assumption in order. One that assumes with
// WORKER_CREDENTIALS calls sts:AssumeRole as the launcher's own AWS
// identity, from the AWS SDK's default chain (the environment, shared
// files, EKS Pod Identity, IRSA or the instance role), or, from
// NewHosted, a session of the launcher's own role that its host's
// identity opens with a token from workeridentity: the Google Cloud service
// account's ID token for sts.amazonaws.com, or the Azure managed
// identity's token for the Entra application launcher.cloud.aws.audience
// names; the integration's role is then chained to it and so held to an
// hour; with the role ARN,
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
// launcher identity with no credentials, the launcher's host identity
// refused its own role, *HostRefused naming it and STS's code, or a RUN_TOKEN
// assumption for a phase without a federation token. A code comes with STS's own message.
// It never holds a credential or a token; Presented keeps the issuer,
// audience, authorized party and version of a refused token for the log of the worker that asked.
//
// Exchanger.Exchange obtains a token of the worker's own identity for
// api://AzureADTokenExchange from the workeridentity source of the
// provider the worker's pool declares, an AWS host's role's among them,
// and presents it with azidentity's
// client assertion credential as the Azure integration's application in
// the customer's tenant, at AZURE_AUTHORITY_HOST, as azidentity reads it,
// with no instance discovery when that names one. Entra accepting it
// proves a federated credential of the application trusts the identity;
// the run receives the identity's token itself in ARM_OIDC_TOKEN, to
// present as the azurerm provider does, and the token Entra issued is
// dropped. A refusal Entra also answers while it replicates a federated
// credential or service principal just created is retried for 30 seconds,
// or until the context ends. A failure is an *AzureFailed naming the integration and
// Entra's AADSTS code, from its error_codes or its error_description,
// with Entra's description, and never the token; AADSTS700231, its refusal
// of a managed identity's token from AKS, also names
// KUBERNETES_SERVICE_ACCOUNT, the identity such a pool declares.
//
// GCPExchanger.Exchange obtains a token of the worker's own identity from
// the workeridentity source of the provider the pool declares: for an AWS
// role or a Google service account with the audience https: and the
// workload identity provider's audience, for an Azure managed identity
// with the integration's tokenAudience, since Entra ID issues a token
// only for a registered application, and for a Kubernetes service account
// with the audience its token is projected for. It exchanges that token at the
// Security Token Service's /v1/token for a federated token with the
// cloud-platform scope, uses it once to call IAM Credentials'
// generateAccessToken on the customer's service account with the
// integration's scopes and lifetime, and drops it. A failure is a
// *GCPFailed naming the integration, the stage, exchange or impersonate,
// the service account when impersonating, and Google's OAuth error or
// error.status, never Google's description or a token.
//
// ref: decision 0006 § "AWS external ID and session name"
// ref: decision 0006 § "Azure integration credentials"
// ref: decision 0006 § "Google Cloud integration credentials"
// ref: decision 0008 § "The launcher and the runner"
// ref: decision 0020 § "Hosting on Google Cloud"
// ref: decision 0020 § "Hosting across AWS and Azure"
// ref: report 12 § "2.4 Assume role on worker"
//
// # Input and output
//
// It takes the specification's assumptions and the phase's federation
// token, calls AWS STS over HTTPS, and answers AWS_ACCESS_KEY_ID,
// AWS_SECRET_ACCESS_KEY, AWS_SECURITY_TOKEN and AWS_SESSION_TOKEN of the
// last assumption, by name. It reads the AWS SDK's environment and shared
// configuration files, and the credentials its default chain reaches.
// Exchange takes the specification's azureExchange, calls the worker's
// identity source and Entra ID's token endpoint over HTTPS, and answers
// ARM_OIDC_TOKEN by name.
// GCPExchanger.Exchange takes the specification's gcpExchange, calls the
// worker's identity source, the Security Token Service and IAM
// Credentials, at Google's endpoints or launcher.cloud.gcp's, over HTTPS,
// and answers GOOGLE_OAUTH_ACCESS_TOKEN by name.
//
// # Dependencies
//
// It imports the AWS SDK for Go v2's config, stscreds and STS client, smithy-go
// for STS's error codes, azidentity and azcore for Entra ID,
// internal/agent/wire for the assumptions and exchanges, and
// internal/agent/workeridentity for the worker's identity; no server
// package. internal/agent/launcher calls it while it prepares a
// run, in the standalone launcher and in each worker controller slot.
package cloudauth
