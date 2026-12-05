package mtimes

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
)

// Tools are what mtimes reads beyond its arguments.
type Tools struct {
	// Git runs git in the repository.
	Git Git
	// Root returns the repository's root.
	Root func() (string, error)
}

// NewCommand returns mtimes; check refuses a --config file that does not
// load, as every infraweave-lab command does, though mtimes has no
// setting of its own.
func NewCommand(check func(*cobra.Command) error, t Tools) *cobra.Command {
	return &cobra.Command{
		Use:   "mtimes",
		Short: "Set each tracked file's modification time to its last commit's time",
		Long: "mtimes sets every file tracked in the repository holding the working directory\n" +
			"to the committer time of the newest commit reachable from HEAD that changed it,\n" +
			"and every directory holding one, the root and every directory in it to one fixed\n" +
			"time, 2000-01-01. Go's test cache keys a file a test opens by its size and\n" +
			"modification time, and a directory a test lists by its own stat and its\n" +
			"entries'; a checkout stamps every file with the time it was written, so without\n" +
			"this a test that opens a file runs again in every checkout. A directory's fixed\n" +
			"time keys a listing on what it holds, so a change below it reaches only the\n" +
			"tests that read the changed file. It reads the history with one git\n" +
			"log, refuses a shallow repository, whose boundary commit would stamp every file\n" +
			"alike, and leaves a missing path, a symbolic link, a file that differs from HEAD\n" +
			"and one no commit changed as they are. It changes times alone, never content.",
		Example: "  # CI, after a checkout with fetch-depth: 0 and before make test\n" +
			"  infraweave-lab mtimes",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := check(cmd); err != nil {
				return err
			}
			root, err := t.Root()
			if err != nil {
				return err
			}
			r, err := Set(cmd.Context(), t.Git, root)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "mtimes: set %d files to their last commit's time and %d directories to %s\n",
				r.Files, r.Dirs, DirTime.Format(time.DateOnly))
			return err //nolint:wrapcheck // a write to standard output
		},
	}
}
