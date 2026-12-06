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
		Short: "Set each tracked file's modification time to a time derived from its content",
		Long: "mtimes sets every file of HEAD's tree in the repository holding the working\n" +
			"directory to a time derived from its content's object ID, between 1980 and\n" +
			"2000, and every directory holding one, the root and every directory in it to\n" +
			"one fixed time, 2000-01-01. Go's test cache keys a file a test opens by its\n" +
			"size and modification time, and a directory a test lists by its own stat and\n" +
			"its entries'; a checkout stamps every file with the time it was written, so\n" +
			"without this a test that opens a file runs again in every checkout. A time\n" +
			"from content is the same wherever that content is checked out, before and\n" +
			"after a squash merge alike. A directory's fixed time keys a listing on what it\n" +
			"holds, so a change below it reaches only the tests that read the changed file.\n" +
			"It reads HEAD's tree with one git ls-tree, so a shallow checkout is enough,\n" +
			"and leaves a missing path, a symbolic link, a file that differs from HEAD and\n" +
			"one HEAD does not hold as they are. It changes times alone, never content.",
		Example: "  # CI, after the checkout and before make test\n" +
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
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "mtimes: set %d files to their content's time and %d directories to %s\n",
				r.Files, r.Dirs, DirTime.Format(time.DateOnly))
			return err //nolint:wrapcheck // a write to standard output
		},
	}
}
