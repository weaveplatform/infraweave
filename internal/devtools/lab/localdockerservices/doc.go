// Package localdockerservices is the local-docker-services infrastructure: a
// capability profile run's PostgreSQL, RustFS object store and TLS Gitea run as Terraform-owned
// containers on the runner's Docker, on a network and volumes of their
// own, each labelled with the run's owner and published to a random
// loopback port. Its capability profiles run TestE2EFeatures against them.
//
// Preflight requires a reachable Docker daemon, the Terraform release
// test/deps pins and the services root, and refuses a capability profile that
// declares an optional provider, since nothing on this platform is optional. Up
// writes the run's journal before anything exists, issues the Gitea TLS
// fixture, applies the services root with the image pins of test/deps,
// waits for each service, creates Gitea's administrator and records the
// owned resources in readiness.json. Attach returns the services section
// of the deployment manifest. Diagnostics copies the Terraform log to the
// evidence with the Gitea key and every private key block redacted. Down
// destroys the root once its state and variables name the journal's
// owner, then reads back an empty state and no container, volume or
// network carrying the owner label, and deletes the private inputs only
// after that; cleanup.json records what it found, and a second Down
// verifies absence again. Verify checks a deployment's controls without
// provisioning or destroying anything: its manifest is the journal's,
// every service passes readiness, the Terraform state holds resources the
// journal's owner owns, Docker lists the owner-labelled resources and, for
// a deployment with a cluster, test/deps attaches it as the acceptance
// harness does. It stops at the first control that fails and records them
// in verify.json.
//
// A Cluster makes local-k3s-cluster: Up applies the root with the
// k3s cluster enabled and waits for it through the Cluster once the
// services are ready, Attach's manifest carries the cluster and names the
// platform that deployed it, and Diagnostics adds the cluster's. A VCS
// makes the hosted-vcs-providers: Preflight reads its section and admits a capability
// profile's optional providers, since the section names the one provider the run
// reaches, and Attach's manifest carries the section and names hosted-vcs-providers.
//
// A Deployed deploys the server a capability profile of target deployed
// runs against,
// on local-docker-services alone. Up issues Dex's and the server front's
// certificates beside Gitea's, has Deployed prepare the server's inputs,
// applies the root with Dex and a server container that the root creates
// stopped, and once the services are ready has Deployed start and onboard
// the server; Attach's manifest carries Dex, Gitea's address on the
// services' network and the platform section onboarding returned. Finish,
// which the run calls once the gherkin feature scenarios have passed, and Down, before
// the destroy, have Deployed offboard the server and copy its coverage
// out; Down has it remove its image and private inputs once the root's
// absence is read back, and Diagnostics adds the server's and Dex's logs.
//
// An IdentityProvider, on a provisioner without a Deployed, applies Dex
// alone for a deployment that is not on the runner: Up issues Dex's
// certificate beside Gitea's, has the IdentityProvider set the dex
// variable, records Dex's issuer in the journal before the apply, and
// refuses an output without Dex or with a server.
//
// # Input and output
//
// Terraform and the Docker CLI run through a command.Runner within their
// bounds; the readiness probes reach the services' loopback endpoints over
// HTTP and HTTPS. Below the run directory the package writes
// deployment.json, the pki directory, the Terraform stage's files,
// bootstrap.log, readiness.json, cleanup.json, verify.json and, after a
// failure, evidence/terraform.log, each readable by its owner alone;
// Verify reads the deployment manifest acceptance.json.
//
// # Dependencies
//
// internal/devtools/lab's testinfrastructure for the interface it implements,
// terraform for the owned stage, command for bounded commands, journal for
// the run's records, evidence for redaction and private files, and pki for
// the TLS fixture; test/deps for the image and Terraform pins and the
// manifest's types.
package localdockerservices
