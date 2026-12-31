package lab

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

// newTeamsAppPackage returns teams-app-package, which writes the app package a
// maintainer publishes to their organisation's app list. It takes no settings:
// it is run once, before any run can start.
func newTeamsAppPackage() *cobra.Command {
	return &cobra.Command{
		Use:   "teams-app-package APP FILE",
		Short: "Write the Teams app package the live chat runs post with",
		Long: "teams-app-package writes the ZIP file FILE, the app package of the test's Microsoft\n" +
			"Teams bot, whose application ID in Entra is APP: infraweave's own package with leave\n" +
			"to read the messages and to read, make and delete the channels of the team the app\n" +
			"is in. An administrator publishes it to the organisation's app list once, and\n" +
			"chat-service-integration adds that app to its team. An existing FILE is replaced.",
		Example: "  infraweave-lab teams-app-package 22222222-2222-4222-8222-222222222222 infraweave-teams-lab.zip",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			packed, err := chatlive.TeamsAppPackage(args[0])
			if err != nil {
				return err //nolint:wrapcheck // names the argument
			}
			if err := evidence.WritePrivate(args[1], packed); err != nil {
				return fmt.Errorf("write the package: %w", err)
			}
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), args[1])
			return nil
		},
	}
}
