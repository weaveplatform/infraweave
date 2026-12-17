// Package deployedserver deploys the server a deployed-server-journeys run
// tests against on the local-docker-services infrastructure, as that platform's Deployed:
// the pull request's own server image with coverage, on the run's Docker
// services, onboarded through Dex as a customer would.
//
// Prepare builds the server binary with -cover over every package of the
// module, its main package included, as internal/devtools/image builds a
// release, and the image around it from the bake file's server-cover
// target, labelled with the run's owner. It starts the front, an HTTPS listener on loopback under
// the certificate the run's CA signs for the server, whose origin is the
// server's public URL, and writes the root's private inputs: the server's
// configuration and KEK, and Dex's client secret and user hash. Start
// creates the server's bucket, starts the container the root created,
// points the front at its published API port, waits for the server's and
// Dex's discovery documents, and onboards the server through
// internal/devtools/lab/onboard. Onboarding on the host reaches Dex at its
// loopback port under the issuer the server resolves on the run's
// Docker network, so TLS verifies one issuer name on both. Finish offboards,
// stops the server, which writes its coverage as it exits, and copies the
// coverage out. Remove deletes the image and the private inputs once Down
// has verified the root's absence.
//
// # Input and output
//
// Prepare writes server/ in the run directory, readable by its owner
// alone, and evidence/server-image.json, the image's ID. Start writes the
// tenants' key files to keys/, mode 0600, the onboarding journal to
// server/onboarding.json and evidence/onboarding.json, and returns the
// manifest's platform section, whose caFile is the run's CA. Finish writes
// evidence/offboarding.json and the server's covmeta and covcounters files
// to coverage/server. Diagnostics writes evidence/server.log and
// evidence/dex.log with the run's secrets redacted. No secret reaches an
// argument, a log line or evidence.
//
// # Dependencies
//
// internal/devtools/image for the binary and the image, the go and docker
// executables through internal/devtools/lab/command,
// internal/devtools/lab/onboard for onboarding, internal/devtools/lab/pki
// for the front's certificate, test/deps for Dex's image pin and the
// object store's bucket, and github.com/oklog/ulid/v2 for the operator
// key's ID.
package deployedserver
