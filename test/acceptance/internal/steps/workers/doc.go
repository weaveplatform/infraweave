// Package workers holds the acceptance steps of features/workers: worker
// pools, their queue, user and usage projections, and the worker
// protocol, from registration and run assignment to
// the run specification a worker reads and the launchers that run it in
// Docker, one of which may keep sensitive outputs' values.
//
// # Input and output
//
// It sends requests to the scenario's servers through pkg/sdk as a worker
// signing with its key, seeds and reads their database through SQL, runs
// launcher containers through the Docker daemon, and installs, upgrades
// and uninstalls the infraweave-workers chart in the lab cluster through
// Helm's SDK. On a cloud run it reads each attached pool's WorkerPool and
// watches its Worker resources through the workers entry's kubeconfig,
// and appends each placement it reads to placements.json in the suite's
// evidence directory. It stops and starts a cloud's worker controller with
// kubectl, which PATH finds, through the same kubeconfig, scaling every
// Deployment of the workers namespace, and an After hook starts any it
// left stopped. It reads the chart's files, the CRDs and the CA
// bundles through internal/platform/testkit/repofiles under the features' test.
//
// # Dependencies
//
// It builds on harness.World, harness.Launchers, test/deps and
// internal/platform/testkit/repofiles, on Helm's action and chart loader packages, and on
// client-go's dynamic client and clientcmd for the attached pools. go-jose
// signs as a worker and agent/wire is the worker API's client;
// agent/executor/docker labels the containers a launcher starts, and
// platform/seal opens the secrets a run's specification seals to its
// worker.
package workers
