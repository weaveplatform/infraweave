// Package bitbucketdatacenter is Bitbucket Data Center as a provider of the vcs
// platform, in a container the run starts on the runner with the licence its
// environment holds. It is the one provider without a hosted service, and
// vcs-provider-integration lists it as optional: without the licence its run is skipped,
// never passed.
//
// Start issues the run's certificate as the PKCS #12 keystore Bitbucket
// serves, starts the container on the loopback with a system
// administrator whose password the run makes, and waits for /status to
// answer RUNNING. Its hooks reach the run over the Docker bridge.
// Remaining reads back the run's repositories in the root's project; Stop
// removes the container and reads back that it is gone.
//
// # Input and output
//
// It reads LAB_BITBUCKET_DATA_CENTER_LICENSE. It runs the Docker CLI, passing the
// licence and passwords in the environment rather than the arguments,
// reaches the container over HTTPS through the run's CA, and keeps the
// certificate, keystore and password in the provider's private directory.
//
// # Dependencies
//
// internal/devtools/lab/hostedvcsproviders for the provider contract,
// internal/devtools/lab/pki for the certificate, go-pkcs12 for the
// keystore, internal/devtools/lab/journal for the password's file and
// test/deps for the image's pin.
package bitbucketdatacenter
