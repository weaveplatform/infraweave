// Package cloud holds the acceptance steps of features/cloud: AWS and
// Azure integrations, the attachments a stack lists, the AWS STS their
// trust checks and runs' handovers assume roles through, and the Entra ID
// and Microsoft Graph that create and delete Azure integrations'
// applications, which fakes serve, and the credentials STS issues runs.
// An Azure integration's runs reach the same Entra ID over plain HTTP on
// the host's loopback, with the client secret or the federation token the
// server hands them; steps consent for a customer's tenant, check the
// passwords and federated credentials Graph holds and the tokens Entra
// issued, and search the scenario for any password's value.
// It also serves the token services a run exchanges its OIDC federation
// token at, AWS STS, Google's Security Token Service and IAM Credentials,
// and Entra ID, each configured from the relying-party fixtures of
// test/fixtures/federation and verifying the token against the
// scenario's served discovery document and JWKS.
// Servers or launchers hosted on Google Cloud reach a metadata server
// that issues their service account's ID tokens, which AWS STS takes as
// Google's and the operator's Entra application trusts through a
// federated credential, and steps check that every call they signed
// came from a session their service account opened. Those hosted on
// Azure hold only a managed identity, whose v2.0 tokens for an Entra
// application an IAM OIDC provider of the fake STS trusts; those hosted
// on AWS hold only a role's session from the fake's container
// credentials endpoint, and sign in to Entra ID with the role's outbound
// web identity tokens, or, for the servers, with their own federation
// issuer's assertions. A stack's Google Cloud integration's service
// account is created in a fake Google Cloud project served over TLS,
// which the servers reach as their Google Cloud host's service account,
// or as the installation's service account their AWS role's or managed
// identity's token impersonates; steps check the accounts the project
// holds and the tokens it issued, whose digests the runs' hooks print.
// A stack's Google Cloud integration that generates its credentials in
// the worker reaches the same fake as the customer's Security Token
// Service and IAM Credentials, which only the launchers call: steps add
// the provider that trusts the launchers' AWS role, Azure managed
// identity or Google service account, and the service account it may
// impersonate, and check that every exchange took a verified token of
// that identity.
// A cluster's projected service account token is a file in the scenario's
// directory that the launchers' AZURE_FEDERATED_TOKEN_FILE names.
// On a deployed target the grant steps act as a customer's administrator
// against the clouds' own endpoints: on Azure as the grant principal the
// manifest names, signed in with the federated token the lab keeps in
// AZURE_FEDERATED_TOKEN_FILE, they consent to every integration's
// application through Microsoft Graph and assign a granted one Storage
// Blob Data Reader on the relying party's container through Azure Resource
// Manager; on Google Cloud as the run's application default credentials
// they add roles/storage.objectViewer to the relying party's bucket
// policy. None signs in as the operator application.
//
// For features/deploy, steps run infraweave uninstall against the
// scenario's servers with the operator key, and start a second
// installation on a database of its own against the same fakes, with an
// operator application and an integration project of its own; they check
// the uninstall's output and exit code, and the applications each
// operator application owns and the iw- accounts each project holds.
//
// # Input and output
//
// It serves the fake AWS STS on a local listener and the fake Entra ID and
// Graph over TLS on another, writing its certificate to the scenario's
// directory, and the fake Google Cloud over TLS, writing its certificate
// there too; sets the scenario's servers' cloud.aws, cloud.azure and
// cloud.gcp settings and their AWS and AZURE_* environment; reads the answers the
// scenario's requests recorded, the fakes' calls and applications and the
// servers' logs; and searches the scenario's bucket for the credentials
// the fake STS issued. The federation token services listen on the host's
// loopback, which World.HostPorts adds to what the scenario's run
// containers reach, and discover the issuer through a replica's API
// listener; a step creates the context that mounts a cloud's client
// configuration from the fixtures, and the checks attribute each
// exchange to its run by the token's runId claim.
// The Google Cloud and Azure hosts serve their metadata and managed identity
// endpoints on the host's loopback too, and the steps set the servers'
// GCE_METADATA_HOST, IDENTITY_ENDPOINT, AWS_CONTAINER_CREDENTIALS_FULL_URI
// and cloud identity settings and the launchers'
// INFRAWEAVE_LAUNCHER_CLOUD_AWS_* and INFRAWEAVE_LAUNCHER_CLOUD_GCP_*
// environment, the latter with the fake's certificate in the CA file the
// launchers trust.
// On a deployed target the grant steps read the file
// AZURE_FEDERATED_TOKEN_FILE names and call Entra ID, Microsoft Graph,
// Azure Resource Manager and Cloud Storage over HTTPS.
//
// The uninstall runs the infraweave binary with a configuration file in
// the scenario's directory, the operator key's secret on its standard
// input and the scenario's environment, and the second installation is
// one more infraweave all on a database from .
//
// # Dependencies
//
// It builds on harness.World, test/deps' object store,
// internal/cloud/adapters/aws/awsfake, internal/cloud/adapters/azure/entrafake,
// internal/cloud/adapters/hostidentity/identityfake and internal/cloud/adapters/gcp/gcpfake, and on
// azidentity and golang.org/x/oauth2/google for the deployed grants.
package cloud
