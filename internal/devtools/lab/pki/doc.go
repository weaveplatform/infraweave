// Package pki issues the TLS fixture of a local deployment: a CA, Gitea's
// server certificate it signs for localhost, gitea, 127.0.0.1 and ::1,
// and, for a deployment that runs them, the same CA's certificates for
// Dex at its network alias and for a deployed server's TLS front, with
// ECDSA P-256 keys, which fips140=only accepts. NewCommand serves Issue as
// infraweave-lab's tls issue.
//
// # Input and output
//
// Issue creates a new directory readable by its owner alone and writes
// gitea-ca.pem, gitea-cert.pem and gitea-key.pem in it, and
// <service>-cert.pem and <service>-key.pem for each other service it is
// given, each readable by its owner alone. Nothing is printed and nothing
// touches the network.
//
// # Dependencies
//
// cobra for the command, and test/deps, which makes the same fixture for
// the harness's own Gitea.
package pki
