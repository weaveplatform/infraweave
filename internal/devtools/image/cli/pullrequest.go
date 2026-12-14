package cli

import (
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// newPullRequest returns pull-request, which opens or updates the
// automated pull request of a branch on what tools returns.
func newPullRequest(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "pull-request BRANCH TITLE BODY_FILE PATH...",
		Short: "Open or update the one automated pull request of a branch with the changes to PATHs",
		Long: "pull-request commits the working tree's changes to the PATHs as\n" +
			"weaveplatform-release-please[bot] with TITLE, pushes them to BRANCH with a lease\n" +
			"on the commit it read, and opens a pull request against main with BODY_FILE as\n" +
			"its body unless one is open. It makes no commit and no push when there is no\n" +
			"change or BRANCH already holds exactly these changes, so the pull request's CI\n" +
			"does not restart, and opens a missing pull request for such a branch. git pushes\n" +
			"with the credentials the checkout has; gh reads GH_TOKEN.",
		Example: "  infraweave-image pull-request deps/runner-image-inputs \\\n" +
			"    'chore(images): refresh runner environment inputs' body.md deploy/images",
		Args: cobra.MinimumNArgs(4), //nolint:mnd // a branch, a title, a body file and at least one path
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := tools(cmd)
			if err != nil {
				return err
			}
			return image.PullRequest(cmd.Context(), t, image.PullRequestSettings{ //nolint:wrapcheck // image names the failure
				Branch: args[0], Title: args[1], BodyFile: args[2], Paths: args[3:],
			})
		},
	}
}
