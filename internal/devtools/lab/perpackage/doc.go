// Package perpackage runs go test once per package on Go's test cache and
// merges the packages' coverage profiles, for the unit tests and the
// native acceptance suite.
//
// Go's test cache replays a package's result and its -coverprofile when
// its test binary, the files its tests opened and the variables they read
// are unchanged. Each package runs with the module-wide -coverpkg, so its
// tests count toward every package they reach, in an invocation of its
// own: one invocation over many packages with a module-wide -coverpkg
// keys every package's cache entry on every package's coverage metadata,
// and a change to one package would rerun all of them. Run lists the
// packages with go list, runs them a CPU count at a time, prints each
// package's output whole as it finishes, and merges the profiles; a
// package that no test links, run on its own, contributes its blocks at
// zero, so the merged profile counts every module package. Profile merges
// profiles: a block's counts sum, or under mode set any set wins.
//
// # Input and output
//
// Run starts go list and go test through a command.Runner in the module
// root, writes each package's profile to a temporary directory it
// removes, and writes the merged profile to the file it is given and each
// package's output to its writer. Profile reads and writes profiles.
//
// # Dependencies
//
// internal/devtools/lab/command starts the go commands, and
// internal/devtools/lab/evidence takes their heartbeat lines; the rest is
// the standard library.
package perpackage
