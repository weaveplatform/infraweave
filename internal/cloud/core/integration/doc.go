// Package integration is the cloud domain's model and rules for AWS, Azure and
// Google Cloud integrations. An AWS integration in a space names a role in a customer's
// AWS account, the region whose STS endpoint assumes it, the session
// duration (900 to 3600 seconds when the server assumes the role, up to
// 43200 when a private worker does) and, for a worker's integration
// alone, a custom external ID. Service creates, changes and deletes
// integrations, and attaches them to the stacks within reach for read,
// write or both: a stack in a space reaches the integrations of that
// space and of each ancestor it climbs to while every space on the way
// inherits, and keeps at most one read and one write attachment. An
// integration with auto-attachment enabled and labelled
// autoattach:<label>, autoattach_read:<label> or autoattach_write:<label>
// serves every stack in reach that carries the label, on the sides the
// label names; such an attachment is computed when it is read, never
// stored, and a stored attachment outranks it. Attached computes the
// attachments of a whole set of stacks from one read of their stored
// attachments and one of the integrations that may attach to them, and
// AwsAttachments and AzureAttachments answer the stack view those of each
// stack whose integration lives in a space its caller may read, with
// AttachmentExternalID the external ID each AWS one shows. LegacyAws
// answers it each stack's legacy AWS role, with the trust policy statement
// and the console link that create one. Attaching an integration
// the server assumes first assumes its role through Roles with the
// external ID of each side, and a role that refuses answers TrustDetail.
// ExternalID, LegacyExternalID and SessionName are the fixed formats role
// assumption passes, and PolicyStatement the trust policy statement a
// customer writes. ForPhase answers a run's phase the credentials of the
// attachment that serves its side: it assumes an integration the server
// assumes once, with PhaseAssumption's external ID, session name,
// duration, region and session tags, and answers the four computed AWS
// variables, each a secret and kept nowhere; it answers a worker's
// integration as the assumption the worker makes; and a refusal or failure
// of STS is a *kernel.Invalid naming the integration and STS's code.
// CredentialVariables names those variables for each stack an attachment
// serves. A stack's legacy AWS role is a legacy integration bound
// to that stack. SpaceGuard and StackGuard refuse a space delete or move,
// and a stack move, that would leave a stored attachment out of reach,
// and delete a deleted stack's attachments and legacy integration. Every
// write records an AWS_INTEGRATION audit entry in its transaction.
//
// An Azure integration in a space names a customer's Entra tenant, fixed
// at creation, and the multi-tenant Entra application CreateAzure creates
// for it through Applications, named by DisplayName, whose admin consent
// AdminConsentURL asks for. Graph is called outside the transaction that
// stores the integration, and an application whose row is not written is
// deleted again; DeleteAzure deletes the application before the row, so a
// Graph failure keeps the integration. Each call on an application just
// created is retried while Entra may not have replicated it or its owner. Without Applications the
// installation has no cloud.azure, and a create or delete answers
// ErrAzureUnsupported. SetConsent records an admin's statement that
// consent was granted, or no longer is, with its actor and time, never
// asking Entra. Azure attachments follow the AWS rules, with one read and
// one write per stack and an optional subscription each; auto-attachment
// needs a default subscription, which automatic attachments use. The
// guards and PurgeAzure cover Azure integrations too, and every Azure
// write records an AZURE_INTEGRATION audit entry.
//
// An Azure integration's application authenticates runs by its
// CredentialType. A CredentialClientSecret integration gets a password
// when it is created, sealed with its row, and ForPhase hands runs
// ARM_CLIENT_ID, ARM_TENANT_ID, ARM_SUBSCRIPTION_ID from the attachment or
// the default, and the secret in ARM_CLIENT_SECRET, reading the service
// principal in the customer's tenant at the first handover. A
// CredentialFederated integration's application has no password; it holds
// one federated identity credential per attached stack, run type and
// scope, trusting the subject accessapi.FederationTrusts renders, which
// every write of its attachments brings in line in its transaction, and
// runs get ARM_USE_OIDC and ARM_OIDC_TOKEN_FILE_PATH instead of a secret.
// A CredentialWorkerIdentity integration's application has no password
// either; it holds one federated identity credential for
// TokenExchangeAudience per identity the pools of its attached stacks
// declare, read through workersapi.PoolIdentities, at most
// MaxFederatedCredentials of them, and ForPhase hands runs ARM_USE_OIDC
// with the Phase's AzureExchange, the exchange the run's worker makes
// with its own identity; a stack on the public pool or on a pool that
// declares none fails the phase, naming the pool and the integration.
// An update switches the type, removing the passwords or the federated
// credentials of the one it leaves. MaintainAzure is the hourly pass that
// rotates each password once it is RotateAfter old, removes the one it
// replaced PreviousLifetime later, repairs federated credentials,
// following the identities pools declare, and
// answers the integrations whose maintenance has failed for
// RotationAlarm.
//
// A stack's Google Cloud integration is a service account the
// installation creates for that stack alone in cloud.gcp's project,
// through ServiceAccounts, with GCPAccountID, GCPDisplayName and
// DisplayName, and the OAuth scopes each phase's token carries. SetGCP
// creates it, or keeps its account and replaces its scopes, calling
// Google Cloud outside the transaction that stores it; DeleteGCP deletes
// the account and then the row, so a failure keeps the integration for a
// retry; and both record a STACK audit entry. ForPhase mints the
// account's one-hour token for each phase, on either side, as
// GOOGLE_OAUTH_ACCESS_TOKEN, a secret kept nowhere, retrying a fresh
// account that IAM does not yet know; Google Cloud refusing it is a
// *kernel.Invalid naming the integration, Google's HTTP status and
// error.status. Without ServiceAccounts every write of a server-minted
// integration answers ErrGCPUnsupported. An integration that generates
// its credentials in the worker names the customer's workload identity
// provider and service account, and an audience for an Azure pool's
// identity, and creates no account: ForPhase answers its GCPExchange,
// refusing a stack on the public pool, on a pool that declares no
// identity, or on an Azure pool with no audience as *kernel.Invalid.
// Switching an integration between the modes is a *kernel.Invalid that
// says to delete it first, since the switch would orphan the account. StackGuard deletes a deleted stack's integration with
// it and its account after the commit, and PurgeGCP a deleted account's.
// Contents reads everything an account holds in every space for the
// operator, and DeleteIntegration deletes one of its integrations by
// kind as the account API's delete of that kind does.
//
// # Input and output
//
// None: the stores, the spaces, the accounts, the stacks, the worker
// pools' identities, the authorizer, the federation trusts, the server's
// AWS identity, the Graph client and the installation's Google Cloud
// service accounts are interfaces its callers pass. A Secret prints as [redacted].
//
// # Dependencies
//
// It imports the access, cloud, stacks and workers api packages, internal/kernel,
// platform/internalerror and platform/tx. The cloud domain's root constructs it over the postgres
// stores, the STS client, the Graph client and the Google Cloud client.
package integration
