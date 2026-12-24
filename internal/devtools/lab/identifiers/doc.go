// Package identifiers keeps the identifiers of a job's cloud accounts out of
// what the job makes public: its log and its artifacts. A public
// repository's log prints what tools and later steps say, which the
// runner's own redactor never sees, and an artifact holds files from many
// writers.
//
// NewCommand is infraweave-lab identifiers. mask reads the job's cloud
// configuration, registers every account, tenant, subscription and project
// it names as a GitHub log mask, and keeps them in a private file. check
// searches the files a job is about to upload for each of them, whole or
// truncated, and fails with ErrFound when a file holds one, naming the file
// and the identifier's kind and never its value.
//
// A project whose ID is part of the repository's public name is no secret as
// a word, and masking it would blank the repository's name wherever the log
// prints it, so mask registers and check searches for the forms that say it
// is a project: its resource path and its service accounts' domain.
//
// # Input and output
//
// mask reads CLOUD_IDENTIFIERS and GITHUB_REPOSITORY from the environment
// it is given, prints one ::add-mask:: workflow command per form, which the
// runner consumes instead of printing, and writes the file, mode 0600.
// check reads that file and every file of its arguments. Nothing touches
// the network.
//
// # Dependencies
//
// cobra for the command, and internal/devtools/lab/evidence for the
// identifiers' shapes and the owner-only file.
package identifiers
