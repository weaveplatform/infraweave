// Package localk3scluster is the local-k3s-cluster infrastructure: the localdockerservices
// platform with a privileged k3s cluster at the ImageK3s digest beside
// its services, on the same owned network, publishing its API to a
// random loopback port. Its capability profiles run TestE2EFeatures against the
// services and the cluster.
//
// New returns the local-docker-services infrastructure with a Cluster. Preflight is
// the services' own, since nothing more on this platform is optional. Up
// applies the services root with the cluster enabled and, once the
// services are ready, waits for the cluster: its container's owner
// labels, then the kubeconfig it exports reaching a ready API with one
// Ready node and the namespace annotated with the owner. A cluster that
// does not become ready fails Up naming the check that last failed. The
// manifest Attach returns carries the cluster and names localk3scluster as
// the platform that deployed it. Diagnostics adds the cluster's state,
// read with kubectl through the run's kubeconfig. Down and Verify are the
// services', and Verify adds the cluster control.
//
// Controls ports the owned failure controls: two owners' deployments,
// a foreign manifest and a foreign cleanup journal refused, a paused
// cluster failing verify and recovering without replacement, and repeated
// cleanup of one owner preserving the other, with both owners destroyed
// on every exit path.
//
// # Input and output
//
// Terraform, the Docker CLI and kubectl run through the platform's
// command.Runner; the cluster's API is probed over HTTPS with the
// identity it exports. Below the run directory the package writes the
// cluster's exported CA and client identity and the kubeconfig in the pki
// directory, and after a failure evidence/local-k3s-cluster-kubernetes-failure.log.
// Controls writes controls.json in its directory and each owner's
// deployment, manifest and foreign-manifest.json below it.
//
// # Dependencies
//
// internal/devtools/lab's localdockerservices for the services and their
// lifecycle, kube for the cluster's readiness and diagnostics, testinfrastructure,
// journal, evidence, acceptancerun and terraform for the run's records and
// refusals; test/deps for the manifest, its namespace and the attachment
// check the acceptance harness shares; test/lab/capabilityprofile for the
// capability profile.
package localk3scluster
