// Package fake is a cloud that lives in a directory, so the managed cloud
// platform can be provisioned, verified and torn down without a cloud.
// Cloud keeps one JSON file per resource at <Directory>/<kind>/<FileName(id)>
// holding its kind, ID, scope, labels and, for a cluster, its state.
// Provider is the provider.Provider, provider.Reaper and
// provider.Unlabelled over a Cloud, with programmable faults: Unavailable
// (the next call of a method refuses), Lag (an owner search that still
// lists a removed resource), VCPUs (quota headroom and running vCPUs) and
// Hide (a kind no owner search returns, which only Present reads back and
// UnlabelledKinds names), Audit (the audit records AuditRecords answers)
// and NoAuditSource (a cloud that keeps none), and SignIn for whom its
// credentials resolve to. Its ServerPrincipal and WorkerPrincipal are
// provider.ServerPrincipalOf and provider.WorkerPrincipalOf, and its
// RelyingPartyVariables names its own ID as RelyingPartyVariable, the
// cloud whose directory the credential federation fixture root writes.
// Terraform is a command.Runner that answers what terraform.Stage issues
// for the fixture roots, writing and removing each root's resource in the
// Cloud and keeping a state file that names its owner, with the faults
// FailApply, BlockApply and LeaveBehind.
//
// Cloud also keeps an object store, one file per object below
// <Directory>/.objects/<owner>/, which List never reads. FlushCoverage of
// a deployment whose platform the Cloud holds puts the files of
// CoverageFixture, a meta and a counters file a -cover build wrote, at
// coverage/CoverageHost/ in the owner's store, and FetchCoverage moves
// every object below coverage/ into a directory. ServerLog answers the
// object ServerLogKey of the owner's store, empty when the deployment's
// servers logged nothing.
//
// The fixture roots, under roots/ (hosting, run-sources, cluster,
// pool-deployment and credential-federation), are the same five roots for
// real Terraform: they take a hosting, a run-sources, a cluster, a pool
// deployment and a credential federation stage's variables, print outputs of the real roots' shapes, and create and
// remove the same resource files with terraform_data and local-exec
// provisioners, which need a POSIX shell. Provider.Environment hands them
// the Cloud's directory under its ID in TF_VAR_fake_cloud_directories, and
// each root writes the directory of its stage's cloud: a worker root's
// cloud.provider, the hosting root's provider_name, the run-sources root's
// ownership.hosting_environment, the credential federation root's
// target_cloud. The pool deployment root prints
// launcher_identity as the real deployment roots do for the launcher
// variable it is given, of whichever worker pool cloud's shape, and null
// without one. The credential federation root keeps one
// KindRelyingParties record and prints, as relying_parties, the eight
// relying parties RelyingParties lists, of the three credential issuing
// paths and the real roots' shape, each value hashed by ValueSHA256.
// without one. The run-sources root's repository record,
// a KindGitHubRepository named <TF_VAR_organization>/<the owner's
// repository>, carries no labels, so no owner search or reap of the Cloud
// lists it. Environment turns a hosting environment's environment.yaml
// into one whose hosting-deployment, run-sources, worker-cluster,
// worker-pool-deployment and credential-federation roots are these, keeping the real runner-services
// root.
//
// # Input and output
//
// Cloud, Provider and Terraform read and write files below the Cloud's
// directory, and FetchCoverage writes into the directory it is given; Terraform also writes the stage directory's state, backend
// record and saved plan. Provider.Refresh asks the job's token endpoint
// for a token when one is set. Nothing else touches the network.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface,
// internal/devtools/lab/ciidentity for the token endpoint,
// internal/devtools/lab/command for the runner, internal/devtools/lab/kube
// for the cluster credential, internal/devtools/lab/journal for the owner
// label, test/lab/capabilityprofile for the environment.yaml it swaps
// roots in and test/lab/deployment for the worker installations whose
// principals it names.
package fake
