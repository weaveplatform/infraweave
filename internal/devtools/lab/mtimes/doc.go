// Package mtimes sets each tracked file's modification time to the
// committer time of the last commit that changed it, and every directory
// holding one, the root and every directory in it to one fixed time, so
// Go's test cache, which keys a file a test opens by its size and
// modification time and a directory a test lists by its own stat and its
// entries', hits in every checkout of a commit. A directory's fixed time
// keys a listing on the entries it holds alone: a change below it reaches
// only the tests that read the changed file. The root's directories
// include .git, whose time git moves whenever it takes its index lock,
// and build outputs such as cover, whose times move as a run writes below
// them.
//
// Parse reads one git log over HEAD's history, newest commit first, into
// each path's time, the first commit that lists it winning; merges list
// no paths. Set refuses a shallow repository, whose boundary commit would
// stamp every file alike, sets each regular tracked file present in the
// working tree and equal to HEAD's to its time, then each directory
// holding one, and through StampRoot the root and every directory in it,
// to DirTime. StampRoot alone restamps the root's directories for a run
// whose own git commands or outputs moved them after Set. NewCommand is
// infraweave-lab mtimes, which CI runs after a full-history checkout and
// before make test.
//
// # Input and output
//
// It runs git rev-parse --is-shallow-repository, git ls-files -z, git diff
// --no-renames --name-only -z HEAD and git log --no-renames --name-only -z
// --format=%x00%ct HEAD through the Git it is given, and changes the
// access and modification times of files and directories below the
// repository root, never their content.
// A symbolic link, a missing path, a file that differs from HEAD and one
// no commit changed keep their times.
// It touches no network.
//
// # Dependencies
//
// cobra for the command; git through the caller's Git.
package mtimes
