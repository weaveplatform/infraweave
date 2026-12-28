// Package repo is the git side of the sel: it resolves the base and head
// revisions, finds the merge-base, lists the paths a change touches, both
// sides of a rename included, and those directly at the root it adds or
// deletes, reads a file as a commit holds it, and lists a commit's first-parent
// ancestors, whose maps the test selection may fall back to, and every
// ancestor of the checked-out commit.
//
// # Input and output
//
// Every call runs git in the repository's working tree and reads its
// output; untracked files count unless git ignores them. Nothing is
// written.
//
// # Dependencies
//
// The standard library and git on PATH.
package repo
