// Package pki issues the TLS fixture of a lab deployment's Gitea: a CA and
// the server certificate it signs for localhost, 127.0.0.1 and ::1, with
// ECDSA P-256 keys, which fips140=only accepts. NewCommand serves Issue as
// infraweave-lab's tls issue.
//
// # Input and output
//
// Issue creates a new directory readable by its owner alone and writes
// gitea-ca.pem, gitea-cert.pem and gitea-key.pem in it, each readable by
// its owner alone. Nothing is printed and nothing touches the network.
//
// # Dependencies
//
// cobra for the command, and test/deps, which makes the same fixture for
// the harness's own Gitea.
package pki
