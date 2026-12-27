// Package assembly constructs the cloud domain, the AWS and Azure
// integrations that stacks attach and each stack's Google Cloud
// integration, after state. API is its partial of the API's strict
// server, aliased CloudAPI, and OperatorAPI its partial of the operator
// API's, aliased CloudOperatorAPI, which lists an organization's stacks
// and cloud integrations and deletes them through the stacks domain's
// delete and its own; Stream is its migration stream, which
// internal/app registers after policies' and before runs', whose
// handovers import its api/; Held are its columns for the
// orphan count; SpaceGuard and StackGuard are its say in space and stack
// deletes and moves; SpaceOf and AttachmentSpaceOf, and AzureSpaceOf and
// AzureAttachmentSpaceOf, find the space the access domain decides an
// integration's and an attachment's operations on; Count sets the account's
// aws and azure integrationsCount; Purge deletes a deleted account's
// integrations and attachments PurgeBatch rows at a time, the Azure ones
// with their Entra applications and the Google Cloud ones with their
// service accounts, which internal/app runs for each
// accessapi.Deleted; StackAttachments is the
// stacksapi.StackCloudAttachments internal/app binds into stacks, whose view
// lists each stack's attachments, and StackCredentials the
// stacksapi.StackCredentials it binds there too, whose view lists the
// computed credential variables and the Google Cloud integration; Credentials is the cloudapi.Credentials
// it binds into runs, whose handovers hand each phase its credentials.
// SealedColumns are its sealed columns, which internal/app joins into the
// reseal registry, and Cron is Rotate, the hourly
// cloud.azure.secrets.rotate task that rotates Azure integrations' client
// secrets and keeps federated ones' credentials in step with their
// attachments, logging and counting on FailingMetric each integration
// whose maintenance has failed for 48 hours. Principals is the
// cloudapi.Principals infraweave uninstall builds from the same settings:
// the Entra applications the operator application owns and the iw-
// service accounts of cloud.gcp.project, listed and deleted with the
// clients the integrations' deletions use. Settings.AzureSignsInAsPlatform
// reports cloud.azure.identity platform, whose sweep only a process
// inside the cluster can sign in for.
// Settings are cloud.aws, where the server reaches
// AWS STS with the credentials of the SDK's default chain, and cloud.azure,
// the operator's Entra application, whose credential azidentity's default
// chain finds, that creates Azure integrations' applications. Each one's
// identity signs the server in with its host's identity instead, from
// hostidentity, so a server on another cloud holds no AWS or Azure
// secret: cloud.aws.identity gcp or azure assumes the installation's
// role with its Google service account's or Azure managed identity's
// token, and cloud.azure.identity gcp, aws, azure or platform presents
// its Google service account's token, its AWS role's outbound federation
// token from STS at cloud.aws.sts_endpoint, its Azure managed identity's
// token, or the platform assertion Deps.Assertions signs, each signing it
// in as the operator's application, which owns every integration
// application whichever cloud hosts it. STS refusing that identity answers as an
// upstream failure that names the installation's own identity, never a
// token. cloud.gcp names the installation's Google Cloud project, where
// the gcp package's client creates each stack's service account as the
// host's own service account, or, with identity aws or azure, as the
// service account its host's identity token impersonates; with the
// default identity New asks the metadata server for a token and fails,
// naming the setting, when none comes.
//
// ref: decision 0020 § "Hosting across AWS and Azure"
//
// # Input and output
//
// None.
//
// # Dependencies
//
// It imports the domain's aws, azure, core, gcp, hostidentity, http and
// pg packages, the
// access, cloud, features, stacks and workers api packages, internal/kernel,
// platform/cron, platform/crypt, platform/gen/api, platform/internalerror,
// platform/queue, the
// AWS SDK's STS client, OpenTelemetry's metric API and platform/sql's
// integrity and migrate packages. Only
// internal/app and cmd/ import it, as the constructors rule enforces.
package assembly
