// Package mtimes sets each tracked file's modification time to a time
// derived from its content, and every directory holding one, the root and
// every directory in it to one fixed time, so Go's test cache, which keys
// a file a test opens by its size and modification time and a directory a
// test lists by its own stat and its entries', hits in every checkout
// that holds the same content: a pull request's run and the squash merge
// of it give a file the same time, where a commit's time would differ and
// rerun every test that opens a file the merge changed. A directory's
// fixed time keys a listing on the entries it holds alone: a change below
// it reaches only the tests that read the changed file. The root's
// directories include .git, whose time git moves whenever it takes its
// index lock, and build outputs such as cover, whose times move as a run
// writes below them.
//
// ParseTree reads one git ls-tree of HEAD into each file's object ID, and
// ContentTime maps an object ID to a time between Epoch and DirTime. Set
// stamps each regular file of HEAD's tree present in the working tree and
// equal to HEAD's with its content's time, then each directory holding
// one, and through StampRoot the root and every directory in it, with
// DirTime. StampRoot alone restamps the root's directories for a run
// whose own git commands or outputs moved them after Set. NewCommand is
// infraweave-lab mtimes, which CI runs after the checkout and before
// make test.
//
// # Input and output
//
// It runs git ls-tree -r -z --full-tree HEAD and git diff --no-renames
// --name-only -z HEAD through the Git it is given, and changes the access
// and modification times of files and directories below the repository
// root, never their content.
// A symbolic link, a missing path, a file that differs from HEAD and one
// HEAD does not hold keep their times.
// It touches no network.
//
// # Dependencies
//
// cobra for the command; git through the caller's Git.
package mtimes
