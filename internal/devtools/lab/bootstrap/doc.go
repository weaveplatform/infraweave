// Package bootstrap applies the one-time cloud roots under
// test/terraform/cloud, whose state lives in infraweave-lab's state bucket, and
// writes the GitHub environment or repository secrets their outputs feed.
// NewCommand serves it as infraweave-lab bootstrap <root>/<cloud>.
//
// The mapping, test/terraform/cloud/bootstrap.yaml, decoded strictly,
// names the default state bucket, the AWS profile every backend signs in
// with and the operator user that profile must be, the repository-level
// secrets a maintainer writes by hand, and each root's state key,
// prerequisite roots, environment or the repository, the secrets written
// from its outputs and the secrets a maintainer writes by hand. A
// bootstrap refuses to run in CI, then runs preflight, naming the check
// that fails: the root's terraform.tfvars sets every variable without a
// default, the profile signs in as the operator, the bucket and each
// prerequisite's state exist, and the root's environment does. It
// initializes, plans and prints the plan's redacted summary through the
// terraform package's Stage, applies only after the maintainer types the
// root's name, and writes each mapped output to its secret. The backend
// blocks name no bucket: init takes it as -backend-config=bucket=, from
// the state-bucket setting or else the mapping, so a fork's test
// infrastructure with its own bucket bootstraps from the same checkout.
// check lists the repository secrets, manual and written, that the
// repository lacks, the mapped secrets each environment lacks and the
// environment secrets that shadow a repository secret of the same name,
// then reports per root whether its state is in the state bucket, which
// needs the state profile.
//
// # Input and output
//
// It reads its settings (directory, repo, terraform and state-bucket),
// the mapping and the root's .tf files and terraform.tfvars
// (variable names only) from the repository, the confirmation from
// standard input, and prints the summary, the prompt and the secrets'
// names. Terraform runs in a private directory, by default a new
// temporary one, that holds its provider data, its log, scrubbed of
// every output value once the outputs are read, the saved plan, deleted
// when the bootstrap ends, and bootstrap.json, the redacted record of the
// plan and the secrets written by name. Preflight calls AWS STS and S3 as
// the backend profile. The GitHub token comes from gh auth token and the
// secrets' values from terraform output -json, both captured in memory;
// the values reach only the GitHub API, sealed to the environment's or
// the repository's public key, and every error is scrubbed of them and
// of the token.
//
// # Dependencies
//
// cobra for the command, yaml.v3 for the mapping, hcl/v2 for the
// variable names, aws-sdk-go-v2's STS and S3 for preflight, go-github and
// x/crypto's nacl/box for the secrets, and internal/devtools/lab's
// command, terraform and evidence to run Terraform and gh within bounds
// and redact what they print.
package bootstrap
