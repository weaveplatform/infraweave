// Package deployment is the deployment manifest a suite run hands the
// acceptance suite, the file EnvManifest names: its owner and suite, and
// the services, kubernetes, workers, platform, vcs, chat and sources sections
// the platform deployedOn names deploys, by default the suite's. Only a
// managed cloud run has a sources section: the private GitHub repository
// SourcesRepository names for its owner, at the HTTPS clone URL SourcesURL
// names, which Sources.Validate holds it to. A managed cloud run that
// proves credential federation adds relyingParties, each credential
// federation relying party it applied with its cloud, credential issuing
// path, worker pool cloud, expectation, grant, principal and value hash,
// and federation, the identifiers of the clouds it deploys into that a
// grant step names, with azure's grant principal, as which the step signs
// in, beside the operator application, as which none does; no other run
// carries either. Each version control
// provider's phases of a managed cloud run of vcs-provider-integration
// read the run's manifest with a vcs section, checked as a deployed
// target's, whose webhooks go to the deployment's public URL.
// A chat run's manifest names the relay its scenarios reach the chat service
// through, never the service's credentials, which the relay alone holds.
//
// Decode validates a manifest strictly, refusing an unknown key, another
// schema, an owner outside iw-lab-*, a suite the catalog lacks, or a
// section missing from or added to what the platform deploys, with an
// error naming the section and echoing no value. A workers entry may carry
// the identity its pools declare, which Decode refuses unless it names a
// WorkerPool identity provider, an HTTPS issuer, a subject and an AWS
// principal ARN. Relying parties are refused unless each names a cloud
// and a credential issuing path, a name, a stack and a principal, expects
// granted or refused, grants direct, granted-at-run-time or never and is
// never refused yet granted at run time, and names a value locator and a
// 64-hex SHA-256; beside them every cloud workers entry declares its
// launchers' identity, and federation appears only beside them, each
// cloud's identifiers complete. KubernetesNamespace is the namespace a cluster run's
// owner owns. Verify proves, provisioning nothing, that the services the
// manifest names are the ones its owner runs: each container running,
// labelled with the owner, the suite, the service and Terraform, and
// publishing its endpoint's port on loopback, and a cluster Ready with
// its namespace annotated with the owner.
// Borrowed is what test/deps borrows of a manifest, and Borrow reads,
// verifies and lends one to a Dependencies. WorkerHosting,
// DeployedPlatform, DeployedVCS, DeployedRelyingParties and
// DeployedFederation return copies of their sections and
// fail when the run deployed none. TestBinaryFIPS is the record the
// suite's test binary keeps of its own FIPS 140-3 mode and module, in
// TestBinaryFIPSFile.
//
// ref: decision 0016
//
// # Input and output
//
// Read reads a manifest from a regular file only its owner may read or
// write, of at most 64 KiB, and Write writes a new one so, never replacing
// a file. Verify runs docker inspect through the DockerCommand it is given,
// and for a cluster reads the kubeconfig the manifest names and calls the
// cluster's API. Nothing here calls a cloud API.
//
// # Dependencies
//
// test/lab/capabilityprofile for the capability profile whose sections a
// manifest must carry,
// test/deps for the services it lends and the cluster client, and the moby
// API types to read docker inspect.
package deployment
