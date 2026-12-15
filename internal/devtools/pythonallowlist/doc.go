// Package pythonallowlist holds the repository to its Python allowlist:
// Python runs only where a runner image needs it, and every such place is
// named with its reason. Its test walks the tracked tree and fails the gate
// on a Python source file, a pip requirements file or a line that starts
// Python or pip outside the allowlist, and on an allowlist entry that no
// longer allows anything, so the change that removes the last use of an
// entry removes the entry too.
//
// # Input and output
//
// Scan takes the files to check, each a slash-separated path from the
// repository root with its content, and an Allowlist; it returns the
// violations and the entries that allow nothing. Default is the
// repository's allowlist. Neither reads or writes anything; the test reads
// the tree through test/repofiles and lists the tracked files with git.
//
// # Dependencies
//
// The standard library alone; the test also imports test/repofiles and
// runs git.
package pythonallowlist
