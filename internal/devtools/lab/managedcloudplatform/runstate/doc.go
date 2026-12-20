// Package runstate keeps a managed cloud platform run's state outside the
// process that provisions it, so a fresh process that has only the
// run's owner and the store can rebuild a run directory it can destroy
// from.
//
// A Store holds, below runs/<owner>/, the run's journal.json, mirrored at
// every write of the journal, and each stage's variables.tfvars.json and,
// for a stage on the local backend, its terraform.tfstate, below the
// stage's StagePath. Open opens s3://<bucket>, the S3 store, or
// file:///<directory>, the Directory store; no bucket has a default. The
// S3 store hands each stage an S3 backend configuration, so Terraform
// keeps and locks the state in the bucket itself, and refuses every key
// outside runs/<owner>/; Resume asks it for no backend for a version
// control provider's stage, whose state stays local. Resume rebuilds a run directory from a store
// alone, refusing a stage the journal records as started whose files the
// store lacks. Store.Probe writes, reads back and deletes
// runs/<owner>/preflight.
//
// # Input and output
//
// The S3 store calls S3's PutObject, GetObject, ListObjectsV2,
// DeleteObject and DeleteObjects in one bucket, with the credentials of
// the environment it is given, through STS's AssumeRole when a role is
// set, and writes backend.s3.tfbackend in each stage's directory. The
// Directory store reads and writes files below its directory. Resume
// writes the run directory it is given. Every file is readable by its
// owner alone.
//
// # Dependencies
//
// The AWS SDK's S3, STS and credentials packages; internal/devtools/lab's
// journal for the journal and the owner's form, terraform for the stage's
// file names and evidence for private files; test/lab's capabilityprofile
// for the stage roles.
package runstate
