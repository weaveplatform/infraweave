// Package workeridentity obtains tokens of a worker's own platform
// identity, the identity of the host its launcher runs on, for an
// audience a token exchange names. Sources answers the Source of each
// provider a worker pool may declare: Azure, the managed identity of an
// Azure host, through azidentity's workload identity credential when
// AZURE_FEDERATED_TOKEN_FILE is set, as on AKS, and its managed identity
// credential otherwise, a user-assigned one when AZURE_CLIENT_ID names
// it; and Google, an ID token of a Google Cloud host's service account,
// from the metadata server, which GCE_METADATA_HOST may point elsewhere.
// Google reads the metadata server alone, never a credentials file, so
// the identity a token names is always the host's, the one its pool
// declares. A token is never logged, and an error never holds one.
//
// ref: decision 0006 § "Azure integration credentials"
//
// # Input and output
//
// Source.Token takes an audience and answers a compact JWT whose aud it
// is: Azure asks its credential for the scope audience/.default, and
// Google GETs the metadata server's
// instance/service-accounts/default/identity with that audience in the
// full format. Each reads the environment its platform sets.
//
// # Dependencies
//
// It imports azidentity and azcore for Azure and the compute metadata
// client for Google. internal/agent/cloudauth calls it before a phase,
// for an Azure integration that trusts the worker's identity; a later
// caller that needs the worker's Google identity calls Google as well.
package workeridentity
