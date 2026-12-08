// Package hostidentity answers tokens of the server's own identity, for
// an audience a foreign cloud names, so the server reaches AWS and Entra
// ID from any host with no stored foreign secret. Source is the seam
// every host fills: Metadata, the Google service account of a Google Cloud
// Cloud host, whose ID tokens' iss is https://accounts.google.com and
// whose sub and azp are the account's unique ID; Azure, the managed
// identity of an Azure host, or AKS workload identity's, whose tokens'
// iss is https://login.microsoftonline.com/{tenant}/v2.0 and whose sub
// is the identity's object ID; AWS, the IAM role of an AWS host, whose
// tokens AWS's outbound identity federation issues, with the account's
// issuer and the role's ARN as sub; and Func, which the cloud domain
// fills with the access domain's platform assertion, signed with the
// federation key under the platform's issuer. Retriever is a source's
// token for stscreds' web identity role provider, which assumes the
// installation's own AWS role with it, and Assertion one for azidentity's
// client assertion credential, which signs in as the operator's Entra
// application with it. Each source reads its host's own endpoint, never
// a key file, so the identity is always the host's. A token is never
// logged, and an error never holds one.
//
// ref: decision 0006 § "The server's identity across clouds"
// ref: decision 0020 § "Hosting on Google Cloud"
// ref: decision 0020 § "Hosting across AWS and Azure"
//
// # Input and output
//
// Metadata GETs the metadata server's
// instance/service-accounts/default/identity with the audience and the
// full format, at GCE_METADATA_HOST when that names one. Azure asks
// azidentity's managed identity credential, or its workload identity
// credential when AZURE_FEDERATED_TOKEN_FILE is set, for the scope
// audience/.default. AWS signs sts:GetWebIdentityToken with the AWS
// SDK's default chain, at a regional STS endpoint or the one it is
// given, for the audience, RS256 and five minutes; STS refusing it is an
// *AWSRefused with STS's code. Each answers the compact JWT; an empty
// one is ErrEmpty.
//
// # Dependencies
//
// It imports the compute metadata client, azcore and azidentity, and the
// AWS SDK's config and STS client with smithy-go for STS's codes. The
// domain's aws and azure packages call it when cloud.aws.identity or
// cloud.azure.identity names a host; its tests call the identityfake
// endpoints and the awsfake STS.
package hostidentity
