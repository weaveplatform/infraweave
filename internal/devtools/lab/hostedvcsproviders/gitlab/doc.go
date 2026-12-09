// Package gitlab is GitLab Community Edition as a provider of the vcs
// platform, in a container the run starts on the runner: GitLab.com
// grants group and project access tokens on paid tiers alone, and a
// self-managed instance on every tier.
//
// Start issues the run's certificate, starts the container on the
// loopback with it, waits for the sign-in page and makes the
// administrator's token, which the root and the push of the fixed
// history use. Its hooks reach the run over the Docker bridge: Start
// allows local requests in the application settings, then restarts Puma
// and Sidekiq, whose in-memory copies of the settings would otherwise
// refuse those hooks until they expire. Remaining reads back the run's
// projects and removes for good any it finds, marking it for deletion
// first, as GitLab requires; Stop removes the container and reads back
// that it is gone.
//
// # Input and output
//
// It needs no prerequisite. It runs the Docker CLI, reaches the container
// over HTTPS through the run's CA, and keeps the certificate, the CA
// bundle and the token in the provider's private directory.
//
// # Dependencies
//
// internal/devtools/lab/hostedvcsproviders for the provider contract,
// internal/devtools/lab/pki for the certificate, internal/devtools/lab/
// journal for the token's file and test/deps for the image's pin.
package gitlab
