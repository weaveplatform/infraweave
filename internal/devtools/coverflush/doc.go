// Package coverflush is infraweave-coverflush: the tool that moves a
// -cover infraweave's coverage out of a container that has no shell. Only
// the -cover server and worker images hold it, at
// /usr/local/bin/infraweave-coverflush.
//
// Upload is a server task's sidecar: it waits for the SIGTERM the
// runtime sends as the task stops, then up to its wait for a counters
// file, which the server writes as it exits cleanly, and uploads every
// meta and counters file to <prefix>/<host name>/<file name> in the
// deployment's bucket. It never deletes. Hold waits for SIGTERM, keeping
// a worker controller Pod's coverage volume for Archive, which a lab run
// starts in that sidecar through kubectl exec: it signals every process
// of the named command, which the kubelet then restarts, waits for a
// counters file that was not there when it started, and writes a tar of
// the meta files and those new counters files. Extract unpacks such a tar
// on the lab's side, refusing any entry that is not a top-level coverage
// file. Go writes each file under a "tmp." name and renames it whole, so
// only names that begin covmeta. or covcounters. are matched.
//
// NewCommand is the cobra command tree; its settings are flags,
// INFRAWEAVE_COVERFLUSH_* variables or the --config YAML file, decoded
// strictly.
//
// # Input and output
//
// Upload reads the coverage directory and writes to the bucket through
// the object store driver its settings name, with the process's ambient
// cloud identity. Archive reads /proc/<pid>/comm, signals processes,
// reads the coverage directory and writes the tar to standard output;
// Extract writes files below the directory it is given. Progress and
// warnings go to standard error.
//
// # Dependencies
//
// internal/platform/objectstore and its s3, gcs and azureblob drivers for
// the upload; cobra, pflag and viper for the command line.
package coverflush
