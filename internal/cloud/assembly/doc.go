// Package assembly constructs the cloud domain, the AWS and Azure
// integrations that stacks attach, after state. API is its partial of the API's strict
// server, aliased CloudAPI; Stream is its migration stream, which
// internal/app registers after policies' and before runs', whose
// handovers import its api/; Held are its columns for the
// orphan count; SpaceGuard and StackGuard are its say in space and stack
// deletes and moves; SpaceOf and AttachmentSpaceOf, and AzureSpaceOf and
// AzureAttachmentSpaceOf, find the space the access domain decides an
// integration's and an attachment's operations on; Count sets the account's
// aws and azure integrationsCount; Purge deletes a deleted account's
// integrations and attachments PurgeBatch rows at a time, the Azure ones
// with their Entra applications, which internal/app runs for each
// accessapi.Deleted; StackAwsAttachments is the
// stacksapi.StackAwsAttachments internal/app binds into stacks, whose view
// lists each stack's attachments, and StackCredentials the
// stacksapi.StackCredentials it binds there too, whose view lists the
// computed credential variables; Credentials is the cloudapi.Credentials
// it binds into runs, whose handovers hand each phase its credentials.
// SealedColumns are its sealed columns, which internal/app joins into the
// reseal registry, and Cron is Rotate, the hourly
// cloud.azure.secrets.rotate task that rotates Azure integrations' client
// secrets and keeps federated ones' credentials in step with their
// attachments, logging and counting on FailingMetric each integration
// whose maintenance has failed for 48 hours.
// Settings are cloud.aws, where the server reaches
// AWS STS with the credentials of the SDK's default chain, and cloud.azure,
// the operator's Entra application, whose credential azidentity's default
// chain finds, that creates Azure integrations' applications; each one's
// identity gcp signs the server in with its Google Cloud host's service
// account instead, so a server on Google Cloud holds no AWS or Azure
// secret. STS refusing that identity answers as an upstream failure
// that names the installation's own identity, never a token.
//
// # Input and output
//
// None.
//
// # Dependencies
//
// It imports the domain's aws, azure, core, http and pg packages, the
// access, cloud, features, stacks and workers api packages, internal/kernel,
// platform/cron, platform/crypt, platform/gen/api, platform/queue, the
// AWS SDK's STS client, OpenTelemetry's metric API and platform/sql's
// integrity and migrate packages. Only
// internal/app and cmd/ import it, as the constructors rule enforces.
package assembly
