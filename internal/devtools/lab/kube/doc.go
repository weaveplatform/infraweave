// Package kube reads, diagnoses and cleans a run's Kubernetes cluster.
//
// WriteKubeconfig writes a private kubeconfig from a cluster stage's
// output, trusting only the stage's CA and authenticating through the
// credential plugin the cloud's provider names. Kubectl runs kubectl
// against that kubeconfig within a bound; Apply hands it a document on
// standard input, so no Secret value reaches a command line, and withholds
// the output of a refusal. A kubectl that is not installed or does not
// answer is an *UnavailableError, never an empty answer.
//
// Diagnose reads a cluster after a failed provision or cleanup: the full
// file goes to the run's evidence, redacted, and a summary group of the
// workloads, the WorkerPools and their conditions, the latest events and
// each controller Pod's last 40 log lines goes to the job log. Secrets are
// listed by name and label, never read. DeleteNamespace deletes a
// namespace and waits for it within a bound, printing what still holds it
// once a minute, and fails at the bound naming its blockers. ReleasePools
// deletes a namespace's WorkerPools and waits for their controller within
// a bound, printing each one's Terminating condition once a minute, and
// answers those that remain; RemoveCleanupFinalizer removes one pool's
// cleanup finalizer under a JSON patch test of the finalizers it read;
// HelmReleases names the releases whose storage Secrets a namespace holds.
// WaitForReadyNode
// lists the nodes a label selector matches until one is Ready, printing
// what it last saw once a minute, and fails at its bound with
// ErrNoReadyNode.
//
// Readiness waits for the local k3s cluster of kubernetes-worker-execution: it
// refuses a container without the run's owner labels, validates the
// kubeconfig the cluster exports through Credentials before writing any
// of it, and probes the API with the exported identity, following no
// redirect; a cluster not ready within the bound fails naming the check
// that last failed.
//
// # Input and output
//
// kubectl and docker run through a command.Runner; the cluster's API is
// probed over HTTPS. The package writes the kubeconfig, the exported CA
// and client identity readable by their owner alone, and the diagnostics
// file below the run's evidence directory. Progress lines and groups go to
// the evidence.Progress it is given.
//
// # Dependencies
//
// internal/devtools/lab/command to run kubectl and docker within their
// bounds, internal/devtools/lab/evidence for the redacted evidence, the
// progress lines and private files, and internal/devtools/lab/journal for
// the owner label and the JSON layout.
package kube
